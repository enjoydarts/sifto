package main

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/handler"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
)

func registerMCPRoutes(ctx context.Context, r chi.Router, deps *appDeps, rateLimiter *middleware.RateLimiter) func() {
	resource := strings.TrimSpace(os.Getenv("MCP_RESOURCE_URL"))
	if resource == "" {
		return nil
	}
	issuer := strings.TrimSpace(os.Getenv("MCP_AUTHORIZATION_SERVER_URL"))
	resourceURL, issuerURL := mcpHTTPSURL(resource), mcpHTTPSURL(issuer)
	if resourceURL == nil || resourceURL.EscapedPath() != "/mcp" || issuerURL == nil {
		log.Print("MCP endpoint disabled: configure a canonical HTTPS resource URL ending in /mcp and a Clerk OAuth issuer")
		return nil
	}
	config := deps.db.Config()
	config.MinConns, config.MinIdleConns = 0, 0
	config.MaxConns = min(config.MaxConns, 4)
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = map[string]string{}
	}
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	readPool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		log.Print("MCP endpoint disabled: could not initialize the read-only data pool")
		return nil
	}
	identityRepo := repository.NewUserIdentityRepo(readPool)
	verifier := service.NewClerkOAuthTokenVerifier(issuer)
	r.Get("/.well-known/oauth-protected-resource/mcp", middleware.MCPProtectedResourceMetadataHandler(resource, issuer))
	endpoint := handler.NewLLMSpendMCPHandler(repository.NewLLMUsageLogRepo(readPool), handler.EvalLabMCPDependencies{
		Store:      evaluationlab.Store{DB: readPool},
		Production: repository.NewEvaluationLabProductionRepo(readPool),
		Users:      repository.NewUserRepo(readPool),
		Auth:       service.NewPromptAdminAuthServiceFromEnv(),
		Health:     repository.NewEvalLabAuditHealthRepo(readPool),
		Delivery:   repository.NewEvalLabAlertDeliveryRepo(readPool),
		Jobs:       repository.NewEvalLabAuditJobRepo(readPool),
		JevShadow:  repository.NewJevShadowRepo(readPool),
	})
	r.With(middleware.MCPAuthMiddleware(identityRepo, verifier, resource), rateLimiter.Middleware, chimiddleware.Timeout(15*time.Second)).Handle("/mcp", http.MaxBytesHandler(endpoint, 64<<10))
	return readPool.Close
}

func mcpHTTPSURL(raw string) *url.URL {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil
	}
	return parsed
}
