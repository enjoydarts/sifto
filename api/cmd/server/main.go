package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/enjoydarts/sifto/api/internal/handler"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/getsentry/sentry-go"
	sentryhttp "github.com/getsentry/sentry-go/http"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx := context.Background()
	if dsn := os.Getenv("SENTRY_DSN"); dsn != "" {
		if err := sentry.Init(sentry.ClientOptions{
			Dsn:                   dsn,
			Environment:           os.Getenv("SENTRY_ENVIRONMENT"),
			Release:               os.Getenv("APP_COMMIT_SHA"),
			AttachStacktrace:      true,
			SendDefaultPII:        false,
			BeforeSend:            service.ScrubSentryEvent,
			BeforeSendTransaction: service.ScrubSentryEvent,
		}); err != nil {
			log.Printf("sentry init error: %v", err)
		} else {
			defer sentry.Flush(2 * time.Second)
		}
	}

	deps, _, err := initDeps(ctx)
	if err != nil {
		log.Fatalf("init deps: %v", err)
	}
	defer deps.db.Close()

	preloadDynamicModels(ctx, deps)

	redisClient, redisPrefix := service.RedisClientFromCache(deps.cache)
	rateLimiter := middleware.NewRateLimiter(redisClient, redisPrefix)

	modules := []appModule{
		buildInternalModule(deps),
		buildItemsModule(deps),
		buildSourcesModule(deps),
		buildSettingsModule(deps),
		buildAudioBriefingModule(deps),
		buildLLMModelsModule(deps),
		buildAskModule(deps),
		buildDigestModule(deps),
		buildLLMUsageModule(deps),
		buildDashboardModule(deps),
		buildReviewsModule(deps),
		buildEvaluationLabModule(deps),
		buildPixovueIntegrationModule(deps),
	}

	r := chi.NewRouter()
	useCommonMiddleware(r)

	registerHealthEndpoint(r, dependencyHealthChecks(deps))
	if closeMCP := registerMCPRoutes(ctx, r, deps, rateLimiter); closeMCP != nil {
		defer closeMCP()
	}
	pixovueReadPool, err := newPixovueReadPool(ctx, deps.db)
	if err != nil {
		log.Print("Pixovue integration summary disabled: read-only pool unavailable")
	} else {
		defer pixovueReadPool.Close()
		pixovueSummary := handler.NewPixovueIntegrationHandler(
			repository.NewPixovueIntegrationRepo(pixovueReadPool),
			repository.NewLLMUsageLogRepo(pixovueReadPool),
		)
		r.With(chimiddleware.Timeout(12*time.Second), middleware.PixovueIntegrationAuth(repository.NewPixovueIntegrationRepo(pixovueReadPool)), rateLimiter.Middleware).
			Get("/api/integrations/pixovue/summary", pixovueSummary.Summary)
		newsRepo := repository.NewPixovueNewsRepo(pixovueReadPool)
		pixovueNews := handler.NewPixovueNewsHandler(newsRepo)
		r.With(chimiddleware.Timeout(6*time.Second), middleware.PixovueNewsAuth(newsRepo), rateLimiter.Middleware).
			Get("/api/integrations/pixovue/news", pixovueNews.News)
	}

	for _, m := range modules {
		if m.registerPublic != nil {
			m.registerPublic(r)
		}
	}

	r.Route("/api", func(r chi.Router) {
		r.Use(middleware.Auth(repository.NewUserIdentityRepo(deps.db), deps.clerkVerifier))
		r.Use(rateLimiter.Middleware)
		r.Use(middleware.IgnoreClientCacheBust)

		for _, m := range modules {
			if m.registerAPI != nil {
				m.registerAPI(r)
			}
		}
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	commitSHA := os.Getenv("APP_COMMIT_SHA")
	if commitSHA == "" {
		commitSHA = "unknown"
	}

	log.Printf("api listening on :%s", port)
	log.Printf("api build commit=%s", commitSHA)
	sentryHandler := sentryhttp.New(sentryhttp.Options{})
	if err := http.ListenAndServe(":"+port, sentryHandler.Handle(r)); err != nil {
		log.Fatal(err)
	}
}

func newPixovueReadPool(ctx context.Context, db *pgxpool.Pool) (*pgxpool.Pool, error) {
	config := db.Config()
	config.MinConns, config.MinIdleConns = 0, 0
	config.MaxConns = min(config.MaxConns, 2)
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = map[string]string{}
	}
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	return pgxpool.NewWithConfig(ctx, config)
}

func useCommonMiddleware(r chi.Router) {
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(chimiddleware.Compress(5, "application/json", "application/rss+xml", "text/*"))
}
