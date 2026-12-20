package main

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/handler"
	inngestfn "github.com/enjoydarts/sifto/api/internal/inngest"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type appDeps struct {
	db             *pgxpool.Pool
	worker         *service.WorkerClient
	openAI         *service.OpenAIClient
	resend         *service.ResendClient
	oneSignal      *service.OneSignalClient
	secretCipher   *service.SecretCipher
	clerkVerifier  *service.ClerkTokenVerifier
	githubApp      *service.GitHubAppClient
	cache          service.JSONCache
	search         *service.MeilisearchService
	eventPublisher *service.EventPublisher
	keyProvider    *service.UserKeyProvider

	userSettingsRepo *repository.UserSettingsRepo
	itemRepo         *repository.ItemRepo
	sourceRepo       *repository.SourceRepo
	userRepo         *repository.UserRepo
	llmUsageRepo     *repository.LLMUsageLogRepo
}

type appModule struct {
	registerPublic func(r chi.Router)
	registerAPI    func(r chi.Router)
}

func initDeps(ctx context.Context) (*appDeps, service.JSONCache, error) {
	db, err := repository.NewPool(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("db: %w", err)
	}

	worker := service.NewWorkerClient()
	openAI := service.NewOpenAIClient()
	resend := service.NewResendClient()
	oneSignal := service.NewOneSignalClient()
	secretCipher := service.NewSecretCipher()
	clerkVerifier := service.NewClerkTokenVerifierFromEnv()
	githubApp := service.NewGitHubAppClientFromEnv()
	cache, err := service.NewJSONCacheFromEnv()
	if err != nil {
		return nil, nil, fmt.Errorf("json cache: %w", err)
	}
	search, err := service.NewMeilisearchServiceFromEnv()
	if err != nil {
		return nil, nil, fmt.Errorf("meilisearch: %w", err)
	}
	eventPublisher, err := service.NewEventPublisher()
	if err != nil {
		return nil, nil, fmt.Errorf("event publisher: %w", err)
	}

	userSettingsRepo := repository.NewUserSettingsRepo(db)
	worker.SetAlibabaWorkspaceResolver(userSettingsRepo.GetAlibabaWorkspaceID)
	itemRepo := repository.NewItemRepo(db)
	sourceRepo := repository.NewSourceRepo(db)
	userRepo := repository.NewUserRepo(db)
	llmUsageRepo := repository.NewLLMUsageLogRepo(db)
	keyProvider := service.NewUserKeyProvider(userSettingsRepo, secretCipher)

	return &appDeps{
		db:               db,
		worker:           worker,
		openAI:           openAI,
		resend:           resend,
		oneSignal:        oneSignal,
		secretCipher:     secretCipher,
		clerkVerifier:    clerkVerifier,
		githubApp:        githubApp,
		cache:            cache,
		search:           search,
		eventPublisher:   eventPublisher,
		keyProvider:      keyProvider,
		userSettingsRepo: userSettingsRepo,
		itemRepo:         itemRepo,
		sourceRepo:       sourceRepo,
		userRepo:         userRepo,
		llmUsageRepo:     llmUsageRepo,
	}, cache, nil
}

func buildItemsModule(d *appDeps) appModule {
	db := d.db
	itemRepo := d.itemRepo
	sourceRepo := d.sourceRepo
	readingGoalRepo := repository.NewReadingGoalRepo(db)
	streakRepo := repository.NewReadingStreakRepo(db)
	snapshotRepo := repository.NewBriefingSnapshotRepo(db)
	prefProfileRepo := repository.NewPreferenceProfileRepo(db)
	reviewQueueRepo := repository.NewReviewQueueRepo(db)
	userSettingsRepo := d.userSettingsRepo
	llmUsageRepo := d.llmUsageRepo

	itemH := handler.NewItemHandler(itemRepo, sourceRepo, readingGoalRepo, streakRepo, snapshotRepo, prefProfileRepo, reviewQueueRepo, userSettingsRepo, llmUsageRepo, d.eventPublisher, d.secretCipher, d.worker, d.cache, d.search, d.keyProvider)
	notesH := handler.NewItemNotesHandler(itemRepo, reviewQueueRepo, d.eventPublisher)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Route("/items", func(r chi.Router) {
				r.Get("/", itemH.List)
				r.Get("/search-suggestions", itemH.SearchSuggestions)
				r.Get("/favorites/export-markdown", itemH.ExportFavoritesMarkdown)
				r.Get("/stats", itemH.Stats)
				r.Get("/ux-metrics", itemH.UXMetrics)
				r.Get("/topic-trends", itemH.TopicTrends)
				r.Post("/retry-failed", itemH.RetryFailed)
				r.Post("/bulk-jobs", itemH.CreateBulkJob)
				r.Post("/retry-bulk", itemH.RetryBulk)
				r.Post("/delete-bulk", itemH.DeleteBulk)
				r.Post("/retry-from-facts-bulk", itemH.RetryFromFactsBulk)
				r.Get("/reading-plan", itemH.ReadingPlan)
				r.Get("/focus-queue", itemH.FocusQueue)
				r.Get("/triage-queue", itemH.TriageQueue)
				r.Get("/today-queue", itemH.TodayQueue)
				r.Get("/triage-all", itemH.TriageAll)
				r.Get("/{id}/related", itemH.Related)
				r.Get("/{id}/navigator", itemH.Navigator)
				r.Put("/{id}/note", func(w http.ResponseWriter, r *http.Request) {
					notesH.UpsertNote(w, r, chi.URLParam(r, "id"))
				})
				r.Get("/{id}/highlights", func(w http.ResponseWriter, r *http.Request) {
					notesH.ListHighlights(w, r, chi.URLParam(r, "id"))
				})
				r.Post("/{id}/highlights", func(w http.ResponseWriter, r *http.Request) {
					notesH.CreateHighlight(w, r, chi.URLParam(r, "id"))
				})
				r.Delete("/{id}/highlights/{highlightId}", func(w http.ResponseWriter, r *http.Request) {
					notesH.DeleteHighlight(w, r, chi.URLParam(r, "id"), chi.URLParam(r, "highlightId"))
				})
				r.Delete("/{id}", itemH.Delete)
				r.Post("/{id}/restore", itemH.Restore)
				r.Get("/{id}", itemH.GetDetail)
				r.Patch("/{id}/genre", itemH.UpdateGenre)
				r.Patch("/{id}/feedback", itemH.SetFeedback)
				r.Post("/{id}/read", itemH.MarkRead)
				r.Post("/mark-read-bulk", itemH.MarkReadBulk)
				r.Post("/mark-later-bulk", itemH.MarkLaterBulk)
				r.Delete("/{id}/read", itemH.MarkUnread)
				r.Post("/{id}/later", itemH.MarkLater)
				r.Delete("/{id}/later", itemH.UnmarkLater)
				r.Post("/{id}/retry", itemH.Retry)
				r.Post("/{id}/retry-from-facts", itemH.RetryFromFacts)
			})
			r.Route("/topics", func(r chi.Router) {
				r.Get("/pulse", itemH.TopicPulse)
			})
		},
	}
}

func buildSourcesModule(d *appDeps) appModule {
	db := d.db
	sourceRepo := d.sourceRepo
	itemRepo := d.itemRepo
	sourceOptimizationRepo := repository.NewSourceOptimizationRepo(db)
	userSettingsRepo := d.userSettingsRepo
	llmUsageRepo := d.llmUsageRepo

	sourceH := handler.NewSourceHandler(sourceRepo, itemRepo, sourceOptimizationRepo, userSettingsRepo, llmUsageRepo, d.worker, d.secretCipher, d.eventPublisher, d.cache, d.keyProvider)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Route("/sources", func(r chi.Router) {
				r.Get("/", sourceH.List)
				r.Get("/opml", sourceH.ExportOPML)
				r.Post("/opml/import", sourceH.ImportOPML)
				r.Post("/inoreader/import", sourceH.ImportInoreader)
				r.Get("/stats", sourceH.ItemStats)
				r.Get("/daily-stats", sourceH.DailyStats)
				r.Get("/health", sourceH.Health)
				r.Get("/optimization", sourceH.Optimization)
				r.Get("/navigator", sourceH.Navigator)
				r.Get("/recommended", sourceH.Recommended)
				r.Post("/", sourceH.Create)
				r.Post("/discover", sourceH.Discover)
				r.Get("/suggestions", sourceH.Suggest)
				r.Patch("/{id}", sourceH.Update)
				r.Delete("/{id}", sourceH.Delete)
			})
		},
	}
}

func buildSettingsModule(d *appDeps) appModule {
	db := d.db
	userRepo := d.userRepo
	userSettingsRepo := d.userSettingsRepo
	audioBriefingRepo := repository.NewAudioBriefingRepo(db)
	summaryAudioRepo := repository.NewSummaryAudioVoiceSettingsRepo(db)
	aivisModelRepo := repository.NewAivisModelRepo(db)
	obsidianExportRepo := repository.NewObsidianExportRepo(db)
	notificationPriorityRepo := repository.NewNotificationPriorityRepo(db)
	prefProfileRepo := repository.NewPreferenceProfileRepo(db)
	llmUsageRepo := d.llmUsageRepo
	openRouterModelOverrideRepo := repository.NewOpenRouterModelOverrideRepo(db)
	readingGoalRepo := repository.NewReadingGoalRepo(db)
	promptTemplateRepo := repository.NewPromptTemplateRepo(db)
	promptAdminAuth := service.NewPromptAdminAuthServiceFromEnv()

	obsidianExportSvc := service.NewObsidianExportService(d.itemRepo, repository.NewItemExportRepo(db), obsidianExportRepo, d.githubApp)

	settingsH := handler.NewSettingsHandler(userSettingsRepo, userRepo, audioBriefingRepo, summaryAudioRepo, aivisModelRepo, obsidianExportRepo, notificationPriorityRepo, prefProfileRepo, llmUsageRepo, openRouterModelOverrideRepo, d.secretCipher, d.githubApp, obsidianExportSvc, d.worker, d.cache)
	otariModelsSvc := service.NewOtariModelSyncService(userSettingsRepo, repository.NewOtariModelRepo(db), userRepo, d.secretCipher, d.oneSignal, d.resend)
	settingsH.SetOtariModelSyncService(otariModelsSvc)
	otariModelsH := handler.NewOtariModelsHandler(otariModelsSvc)
	readingGoalsH := handler.NewReadingGoalsHandler(readingGoalRepo)
	promptAdminH := handler.NewPromptAdminHandler(promptTemplateRepo, promptAdminAuth, userRepo)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Get("/otari/models", otariModelsH.List)
			r.Post("/otari/models/sync", otariModelsH.Sync)
			r.Route("/settings", func(r chi.Router) {
				r.Get("/", settingsH.Get)
				r.Get("/navigator-personas", settingsH.GetNavigatorPersonas)
				r.Get("/preference-profile", settingsH.GetPreferenceProfile)
				r.Get("/preference-profile/summary", settingsH.GetPreferenceProfileSummary)
				r.Delete("/preference-profile", settingsH.ResetPreferenceProfile)
				r.Get("/reading-goals", readingGoalsH.List)
				r.Post("/reading-goals", readingGoalsH.Create)
				r.Patch("/reading-goals/{id}", readingGoalsH.Update)
				r.Post("/reading-goals/{id}/archive", readingGoalsH.Archive)
				r.Post("/reading-goals/{id}/restore", readingGoalsH.Restore)
				r.Delete("/reading-goals/{id}", readingGoalsH.Delete)
				r.Get("/llm-catalog", settingsH.GetLLMCatalog)
				r.Get("/ui-font-catalog", settingsH.GetUIFontCatalog)
				r.Patch("/", settingsH.UpdateBudget)
				r.Patch("/ui-fonts", settingsH.UpdateUIFontSettings)
				r.Patch("/audio-briefing", settingsH.UpdateAudioBriefing)
				r.Get("/summary-audio", settingsH.GetSummaryAudioVoiceSettings)
				r.Put("/summary-audio", settingsH.UpdateSummaryAudioVoiceSettings)
				r.Patch("/podcast", settingsH.UpdatePodcast)
				r.Post("/podcast-artwork", settingsH.UploadPodcastArtwork)
				r.Patch("/audio-briefing/persona-voices", settingsH.UpdateAudioBriefingPersonaVoices)
				r.Patch("/reading-plan", settingsH.UpdateReadingPlan)
				r.Patch("/notification-priority", settingsH.UpdateNotificationPriority)
				r.Patch("/llm-models", settingsH.UpdateLLMModels)
				r.Patch("/obsidian-export", settingsH.UpdateObsidianExport)
				r.Post("/obsidian-export/run", settingsH.RunObsidianExport)
				r.Get("/inoreader/connect", settingsH.InoreaderConnect)
				r.Get("/inoreader/callback", settingsH.InoreaderCallback)
				r.Delete("/inoreader-oauth", settingsH.DeleteInoreaderOAuth)
				r.Post("/anthropic-key", settingsH.SetAnthropicAPIKey)
				r.Delete("/anthropic-key", settingsH.DeleteAnthropicAPIKey)
				r.Post("/openai-key", settingsH.SetOpenAIAPIKey)
				r.Delete("/openai-key", settingsH.DeleteOpenAIAPIKey)
				r.Post("/cerebras-key", settingsH.SetCerebrasAPIKey)
				r.Delete("/cerebras-key", settingsH.DeleteCerebrasAPIKey)
				r.Post("/google-key", settingsH.SetGoogleAPIKey)
				r.Delete("/google-key", settingsH.DeleteGoogleAPIKey)
				r.Post("/groq-key", settingsH.SetGroqAPIKey)
				r.Delete("/groq-key", settingsH.DeleteGroqAPIKey)
				r.Post("/deepseek-key", settingsH.SetDeepSeekAPIKey)
				r.Delete("/deepseek-key", settingsH.DeleteDeepSeekAPIKey)
				r.Post("/alibaba-key", settingsH.SetAlibabaAPIKey)
				r.Delete("/alibaba-key", settingsH.DeleteAlibabaAPIKey)
				r.Post("/mistral-key", settingsH.SetMistralAPIKey)
				r.Delete("/mistral-key", settingsH.DeleteMistralAPIKey)
				r.Post("/minimax-key", settingsH.SetMiniMaxAPIKey)
				r.Delete("/minimax-key", settingsH.DeleteMiniMaxAPIKey)
				r.Post("/plamo-key", settingsH.SetPLaMoAPIKey)
				r.Delete("/plamo-key", settingsH.DeletePLaMoAPIKey)
				r.Post("/xiaomi-mimo-key", settingsH.SetXiaomiMiMoAPIKey)
				r.Delete("/xiaomi-mimo-key", settingsH.DeleteXiaomiMiMoAPIKey)
				r.Post("/deepinfra-key", settingsH.SetDeepInfraAPIKey)
				r.Delete("/deepinfra-key", settingsH.DeleteDeepInfraAPIKey)
				r.Post("/featherless-key", settingsH.SetFeatherlessAPIKey)
				r.Delete("/featherless-key", settingsH.DeleteFeatherlessAPIKey)
				r.Post("/deepinfra-key", settingsH.SetDeepInfraAPIKey)
				r.Delete("/deepinfra-key", settingsH.DeleteDeepInfraAPIKey)
				r.Post("/moonshot-key", settingsH.SetMoonshotAPIKey)
				r.Delete("/moonshot-key", settingsH.DeleteMoonshotAPIKey)
				r.Post("/xai-key", settingsH.SetXAIAPIKey)
				r.Delete("/xai-key", settingsH.DeleteXAIAPIKey)
				r.Post("/zai-key", settingsH.SetZAIAPIKey)
				r.Delete("/zai-key", settingsH.DeleteZAIAPIKey)
				r.Post("/fireworks-key", settingsH.SetFireworksAPIKey)
				r.Delete("/fireworks-key", settingsH.DeleteFireworksAPIKey)
				r.Post("/together-key", settingsH.SetTogetherAPIKey)
				r.Delete("/together-key", settingsH.DeleteTogetherAPIKey)
				r.Post("/poe-key", settingsH.SetPoeAPIKey)
				r.Delete("/poe-key", settingsH.DeletePoeAPIKey)
				r.Post("/siliconflow-key", settingsH.SetSiliconFlowAPIKey)
				r.Delete("/siliconflow-key", settingsH.DeleteSiliconFlowAPIKey)
				r.Post("/azure-speech-config", settingsH.SetAzureSpeechConfig)
				r.Delete("/azure-speech-config", settingsH.DeleteAzureSpeechConfig)
				r.Post("/openrouter-key", settingsH.SetOpenRouterAPIKey)
				r.Delete("/openrouter-key", settingsH.DeleteOpenRouterAPIKey)
				r.Post("/otari-key", settingsH.SetOtariAPIKey)
				r.Delete("/otari-key", settingsH.DeleteOtariAPIKey)
				r.Post("/aivis-key", settingsH.SetAivisAPIKey)
				r.Delete("/aivis-key", settingsH.DeleteAivisAPIKey)
				r.Post("/fish-key", settingsH.SetFishAudioAPIKey)
				r.Delete("/fish-key", settingsH.DeleteFishAudioAPIKey)
				r.Post("/elevenlabs-key", settingsH.SetElevenLabsAPIKey)
				r.Delete("/elevenlabs-key", settingsH.DeleteElevenLabsAPIKey)
				r.Post("/cartesia-key", settingsH.SetCartesiaAPIKey)
				r.Delete("/cartesia-key", settingsH.DeleteCartesiaAPIKey)
				r.Post("/jev-key", settingsH.SetJevAPIKey)
				r.Delete("/jev-key", settingsH.DeleteJevAPIKey)
				r.Post("/d1-key", settingsH.SetD1APIKey)
				r.Delete("/d1-key", settingsH.DeleteD1APIKey)
				r.Get("/aivis-user-dictionaries", settingsH.GetAivisUserDictionaries)
				r.Post("/aivis-user-dictionary", settingsH.SetAivisUserDictionary)
				r.Delete("/aivis-user-dictionary", settingsH.DeleteAivisUserDictionary)
				r.Get("/prompt-admin/capabilities", promptAdminH.GetCapabilities)
				r.Get("/prompt-admin/templates", promptAdminH.ListTemplates)
				r.Get("/prompt-admin/templates/{id}", promptAdminH.GetTemplateDetail)
				r.Post("/prompt-admin/templates/{id}/versions", promptAdminH.CreateVersion)
				r.Post("/prompt-admin/templates/{id}/activate", promptAdminH.ActivateTemplateVersion)
				r.Post("/prompt-admin/experiments", promptAdminH.CreateExperiment)
				r.Patch("/prompt-admin/experiments/{id}", promptAdminH.UpdateExperiment)
			})
		},
	}
}

func buildAudioBriefingModule(d *appDeps) appModule {
	db := d.db
	userRepo := d.userRepo
	userSettingsRepo := d.userSettingsRepo
	audioBriefingRepo := repository.NewAudioBriefingRepo(db)
	audioBriefingPresetRepo := repository.NewAudioBriefingPresetRepo(db)
	summaryAudioRepo := repository.NewSummaryAudioVoiceSettingsRepo(db)
	aivisModelRepo := repository.NewAivisModelRepo(db)
	obsidianExportRepo := repository.NewObsidianExportRepo(db)
	llmUsageRepo := d.llmUsageRepo
	openRouterModelOverrideRepo := repository.NewOpenRouterModelOverrideRepo(db)
	playbackSessionRepo := repository.NewPlaybackSessionRepo(db)
	aiNavigatorBriefRepo := repository.NewAINavigatorBriefRepo(db)
	itemRepo := d.itemRepo
	pushNotificationLogRepo := repository.NewPushNotificationLogRepo(db)

	audioConcatRunner := service.NewAudioConcatRunnerFromEnv()
	ttsMarkupPreprocessSvc := service.NewTTSMarkupPreprocessService(userSettingsRepo, d.secretCipher, d.worker, llmUsageRepo, d.cache)
	audioBriefingVoiceRunner := service.NewAudioBriefingVoiceRunner(audioBriefingRepo, userRepo, userSettingsRepo, d.secretCipher, d.worker, ttsMarkupPreprocessSvc)
	audioBriefingConcatStarter := service.NewAudioBriefingConcatStarter(audioBriefingRepo, audioConcatRunner)
	promptResolver := service.NewPromptResolver(repository.NewPromptTemplateRepo(db))
	audioBriefingOrchestrator := service.NewAudioBriefingOrchestrator(audioBriefingRepo, userSettingsRepo, llmUsageRepo, promptResolver, d.secretCipher, d.worker, d.cache, audioBriefingVoiceRunner, audioBriefingConcatStarter)
	audioBriefingDeleteSvc := service.NewAudioBriefingDeleteService(audioBriefingRepo, d.worker)
	audioBriefingPublishedNotifier := service.NewAudioBriefingPublishedNotifier(userRepo, repository.NewNotificationPriorityRepo(db), pushNotificationLogRepo, d.oneSignal, nil)
	podcastPublicationSvc := service.NewPodcastPublicationService(audioBriefingRepo, d.worker)

	audioBriefingsH := handler.NewAudioBriefingsHandler(audioBriefingRepo, audioBriefingOrchestrator, audioBriefingVoiceRunner, audioBriefingConcatStarter, audioBriefingDeleteSvc, d.eventPublisher, d.worker)
	summaryAudioPlayerSvc := service.NewSummaryAudioPlayerService(itemRepo, summaryAudioRepo, userRepo, userSettingsRepo, d.secretCipher, d.worker, ttsMarkupPreprocessSvc)
	summaryAudioPlayerH := handler.NewSummaryAudioPlayerHandler(summaryAudioPlayerSvc)
	playbackSessionsSvc := service.NewPlaybackSessionsService(playbackSessionRepo)
	playbackSessionsH := handler.NewPlaybackSessionsHandler(playbackSessionsSvc)
	aiNavigatorBriefSvc := service.NewAINavigatorBriefService(aiNavigatorBriefRepo, itemRepo, userSettingsRepo, userRepo, pushNotificationLogRepo, llmUsageRepo, d.worker, d.secretCipher, d.oneSignal, d.eventPublisher, d.cache, nil)
	aiNavigatorBriefH := handler.NewAINavigatorBriefHandler(aiNavigatorBriefSvc)
	internalAudioBriefingsH := handler.NewInternalAudioBriefingsHandler(audioBriefingRepo, audioBriefingPublishedNotifier, podcastPublicationSvc)
	podcastFeedSvc := service.NewPodcastFeedService(userSettingsRepo, audioBriefingRepo, d.worker)
	podcastsH := handler.NewPodcastsHandler(podcastFeedSvc, d.cache)

	audioBriefingPresetsSvc := service.NewSettingsService(userSettingsRepo, userRepo, audioBriefingRepo, summaryAudioRepo, aivisModelRepo, obsidianExportRepo, llmUsageRepo, openRouterModelOverrideRepo, d.secretCipher, d.githubApp)
	audioBriefingPresetsSvc.SetAudioBriefingPresetRepo(audioBriefingPresetRepo)
	audioBriefingPresetsH := handler.NewAudioBriefingPresetsHandler(audioBriefingPresetsSvc)

	briefingH := handler.NewBriefingHandler(itemRepo, repository.NewBriefingSnapshotRepo(db), repository.NewReadingStreakRepo(db), userSettingsRepo, llmUsageRepo, d.secretCipher, d.worker, d.cache, d.keyProvider)

	return appModule{
		registerPublic: func(r chi.Router) {
			r.Get("/podcasts/{slug}/feed.xml", podcastsH.Feed)
			r.Head("/podcasts/{slug}/feed.xml", podcastsH.Feed)
			r.Post("/api/internal/audio-briefings/{id}/concat-complete", internalAudioBriefingsH.ConcatComplete)
			r.Post("/api/internal/audio-briefings/chunks/{chunkID}/heartbeat", internalAudioBriefingsH.ChunkHeartbeat)
		},
		registerAPI: func(r chi.Router) {
			r.Get("/briefing/today", briefingH.Today)
			r.Get("/briefing/navigator", briefingH.Navigator)
			r.Route("/ai-navigator-briefs", func(r chi.Router) {
				r.Get("/", aiNavigatorBriefH.List)
				r.Post("/generate", aiNavigatorBriefH.Generate)
				r.Delete("/{id}", aiNavigatorBriefH.Delete)
				r.Get("/{id}", aiNavigatorBriefH.Get)
				r.Post("/{id}/summary-audio-queue", aiNavigatorBriefH.AppendToSummaryAudioQueue)
			})
			r.Route("/audio-briefings", func(r chi.Router) {
				r.Get("/", audioBriefingsH.List)
				r.Post("/generate", audioBriefingsH.Generate)
				r.Post("/{id}/resume", audioBriefingsH.Resume)
				r.Post("/{id}/archive", audioBriefingsH.Archive)
				r.Post("/{id}/unarchive", audioBriefingsH.Unarchive)
				r.Post("/{id}/start-voicing", audioBriefingsH.StartVoicing)
				r.Post("/{id}/start-concat", audioBriefingsH.StartConcat)
				r.Delete("/{id}", audioBriefingsH.Delete)
				r.Get("/{id}", audioBriefingsH.Get)
			})
			r.Route("/audio-briefing-presets", func(r chi.Router) {
				r.Get("/", audioBriefingPresetsH.List)
				r.Post("/", audioBriefingPresetsH.Create)
				r.Put("/{id}", audioBriefingPresetsH.Update)
				r.Delete("/{id}", audioBriefingPresetsH.Delete)
			})
			r.Post("/summary-audio/items/{id}/synthesize", summaryAudioPlayerH.Synthesize)
			r.Route("/playback-sessions", func(r chi.Router) {
				r.Get("/latest", playbackSessionsH.Latest)
				r.Get("/", playbackSessionsH.List)
				r.Post("/", playbackSessionsH.Create)
				r.Patch("/{id}", playbackSessionsH.Update)
				r.Post("/{id}/complete", playbackSessionsH.Complete)
				r.Post("/{id}/interrupt", playbackSessionsH.Interrupt)
			})
		},
	}
}

func buildLLMModelsModule(d *appDeps) appModule {
	db := d.db
	userSettingsRepo := d.userSettingsRepo
	openRouterModelRepo := repository.NewOpenRouterModelRepo(db)
	openRouterModelOverrideRepo := repository.NewOpenRouterModelOverrideRepo(db)
	providerModelUpdateRepo := repository.NewProviderModelUpdateRepo(db)
	poeModelRepo := repository.NewPoeModelRepo(db)
	featherlessModelRepo := repository.NewFeatherlessModelRepo(db)
	deepinfraModelRepo := repository.NewDeepInfraModelRepo(db)
	poeUsageRepo := repository.NewPoeUsageRepo(db)
	aivisModelRepo := repository.NewAivisModelRepo(db)
	xaiVoiceRepo := repository.NewXAIVoiceRepo(db)
	openAITTSVoiceRepo := repository.NewOpenAITTSVoiceRepo(db)

	providerModelSnapshotSyncSvc := service.NewProviderModelSnapshotSyncService(
		d.userRepo, userSettingsRepo, providerModelUpdateRepo,
		repository.NewPushNotificationLogRepo(db), d.oneSignal, d.secretCipher,
	)

	openRouterCatalogSvc := service.NewOpenRouterCatalogService()
	openRouterModelsH := handler.NewOpenRouterModelsHandler(openRouterModelRepo, openRouterModelOverrideRepo, providerModelUpdateRepo, openRouterCatalogSvc, d.cache)
	poeCatalogSvc := service.NewPoeCatalogService()
	poeUsageSvc := service.NewPoeUsageService(poeUsageRepo)
	poeModelsH := handler.NewPoeModelsHandler(poeModelRepo, userSettingsRepo, d.secretCipher, providerModelUpdateRepo, poeCatalogSvc, poeUsageSvc, d.userRepo)
	featherlessCatalogSvc := service.NewFeatherlessCatalogService()
	featherlessModelsH := handler.NewFeatherlessModelsHandler(featherlessModelRepo, userSettingsRepo, d.secretCipher, providerModelUpdateRepo, featherlessCatalogSvc)
	deepinfraCatalogSvc := service.NewDeepInfraCatalogService()
	deepinfraModelsH := handler.NewDeepInfraModelsHandler(deepinfraModelRepo, userSettingsRepo, d.secretCipher, providerModelUpdateRepo, deepinfraCatalogSvc)
	aivisCatalogSvc := service.NewAivisCatalogService()
	aivisModelsH := handler.NewAivisModelsHandler(aivisModelRepo, providerModelUpdateRepo, aivisCatalogSvc)
	fishAudioCatalogSvc := service.NewFishAudioCatalogService()
	fishAudioModelsH := handler.NewFishAudioModelsHandler(fishAudioCatalogSvc)
	xaiVoiceCatalogSvc := service.NewXAIVoiceCatalogService()
	xaiVoicesH := handler.NewXAIVoicesHandler(xaiVoiceRepo, userSettingsRepo, providerModelUpdateRepo, d.secretCipher, xaiVoiceCatalogSvc)
	elevenLabsVoiceCatalogSvc := service.NewElevenLabsVoiceCatalogService()
	elevenLabsVoicesH := handler.NewElevenLabsVoicesHandler(userSettingsRepo, d.secretCipher, elevenLabsVoiceCatalogSvc)
	cartesiaTTSCatalogSvc := service.NewCartesiaTTSCatalogService()
	cartesiaTTSCatalogH := handler.NewCartesiaTTSCatalogHandler(userSettingsRepo, d.secretCipher, cartesiaTTSCatalogSvc)
	azureSpeechVoiceCatalogSvc := service.NewAzureSpeechVoiceCatalogService()
	azureSpeechVoicesH := handler.NewAzureSpeechVoicesHandler(userSettingsRepo, d.secretCipher, azureSpeechVoiceCatalogSvc)
	openAITTSVoiceCatalogSvc := service.NewOpenAITTSVoiceCatalogService()
	openAITTSVoicesH := handler.NewOpenAITTSVoicesHandler(openAITTSVoiceRepo, providerModelUpdateRepo, openAITTSVoiceCatalogSvc)
	geminiTTSVoiceCatalogSvc := service.NewGeminiTTSVoiceCatalogService()
	geminiTTSVoicesH := handler.NewGeminiTTSVoicesHandler(geminiTTSVoiceCatalogSvc)
	providerModelUpdateH := handler.NewProviderModelUpdateHandler(providerModelUpdateRepo, providerModelSnapshotSyncSvc, d.userRepo)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Route("/provider-model-updates", func(r chi.Router) {
				r.Get("/", providerModelUpdateH.ListRecent)
			})
			r.Route("/provider-model-snapshots", func(r chi.Router) {
				r.Get("/", providerModelUpdateH.ListSnapshots)
				r.Post("/sync", providerModelUpdateH.SyncSnapshots)
			})
			r.Route("/openrouter-models", func(r chi.Router) {
				r.Get("/", openRouterModelsH.List)
				r.Get("/status", openRouterModelsH.Status)
				r.Post("/sync", openRouterModelsH.Sync)
				r.Put("/overrides/structured-output", openRouterModelsH.UpdateStructuredOutputOverride)
			})
			r.Route("/poe-models", func(r chi.Router) {
				r.Get("/", poeModelsH.List)
				r.Get("/usage", poeModelsH.Usage)
				r.Post("/usage/sync", poeModelsH.SyncUsage)
				r.Get("/status", poeModelsH.Status)
				r.Post("/sync", poeModelsH.Sync)
			})
			r.Route("/featherless-models", func(r chi.Router) {
				r.Get("/", featherlessModelsH.List)
				r.Get("/status", featherlessModelsH.Status)
				r.Post("/sync", featherlessModelsH.Sync)
			})
			r.Route("/deepinfra-models", func(r chi.Router) {
				r.Get("/", deepinfraModelsH.List)
				r.Get("/status", deepinfraModelsH.Status)
				r.Post("/sync", deepinfraModelsH.Sync)
			})
			r.Route("/aivis-models", func(r chi.Router) {
				r.Get("/", aivisModelsH.List)
				r.Get("/status", aivisModelsH.Status)
				r.Post("/sync", aivisModelsH.Sync)
			})
			r.Route("/fish-models", func(r chi.Router) {
				r.Get("/browse", fishAudioModelsH.Browse)
			})
			r.Route("/xai-voices", func(r chi.Router) {
				r.Get("/", xaiVoicesH.List)
				r.Get("/status", xaiVoicesH.Status)
				r.Post("/sync", xaiVoicesH.Sync)
			})
			r.Route("/elevenlabs-voices", func(r chi.Router) {
				r.Get("/", elevenLabsVoicesH.List)
			})
			r.Route("/cartesia-tts-catalog", func(r chi.Router) {
				r.Get("/", cartesiaTTSCatalogH.List)
				r.Get("/voices/{voiceID}/preview", cartesiaTTSCatalogH.Preview)
			})
			r.Route("/azure-speech-voices", func(r chi.Router) {
				r.Get("/", azureSpeechVoicesH.List)
			})
			r.Route("/openai-tts-voices", func(r chi.Router) {
				r.Get("/", openAITTSVoicesH.List)
				r.Get("/status", openAITTSVoicesH.Status)
				r.Post("/sync", openAITTSVoicesH.Sync)
			})
			r.Route("/gemini-tts-voices", func(r chi.Router) {
				r.Get("/", geminiTTSVoicesH.List)
			})
		},
	}
}

func buildAskModule(d *appDeps) appModule {
	db := d.db
	itemRepo := d.itemRepo
	userSettingsRepo := d.userSettingsRepo
	llmUsageRepo := d.llmUsageRepo
	askInsightRepo := repository.NewAskInsightRepo(db)

	askH := handler.NewAskHandler(itemRepo, userSettingsRepo, llmUsageRepo, d.secretCipher, d.worker, d.openAI, d.cache, d.keyProvider)
	askInsightsH := handler.NewAskInsightsHandler(askInsightRepo)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Post("/ask", askH.Ask)
			r.Post("/ask/navigator", askH.Navigator)
			r.Get("/ask/insights", askInsightsH.ListRecent)
			r.Post("/ask/insights", askInsightsH.Save)
			r.Delete("/ask/insights/{id}", func(w http.ResponseWriter, r *http.Request) {
				askInsightsH.Delete(w, r, chi.URLParam(r, "id"))
			})
		},
	}
}

func buildDigestModule(d *appDeps) appModule {
	db := d.db
	digestRepo := repository.NewDigestRepo(db)
	digestH := handler.NewDigestHandler(digestRepo)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Route("/digests", func(r chi.Router) {
				r.Get("/", digestH.List)
				r.Get("/latest", digestH.GetLatest)
				r.Get("/{id}", digestH.GetDetail)
			})
		},
	}
}

func buildLLMUsageModule(d *appDeps) appModule {
	db := d.db
	llmUsageRepo := d.llmUsageRepo
	llmExecutionRepo := repository.NewLLMExecutionEventRepo(db)
	llmValueMetricsRepo := repository.NewLLMValueMetricsRepo(db)
	llmUsageH := handler.NewLLMUsageHandlerWithValueMetrics(llmUsageRepo, llmExecutionRepo, llmValueMetricsRepo, d.cache)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Route("/llm-usage", func(r chi.Router) {
				r.Get("/", llmUsageH.List)
				r.Get("/summary", llmUsageH.DailySummary)
				r.Get("/by-model", llmUsageH.ModelSummary)
				r.Get("/analysis", llmUsageH.AnalysisSummary)
				r.Get("/current-month/by-provider", llmUsageH.ProviderSummaryCurrentMonth)
				r.Get("/current-month/by-purpose", llmUsageH.PurposeSummaryCurrentMonth)
				r.Get("/current-month/execution-summary", llmUsageH.ExecutionSummaryCurrentMonth)
				r.Get("/current-month/value-metrics", llmUsageH.ValueMetricsCurrentMonth)
			})
		},
	}
}

func buildPixovueIntegrationModule(d *appDeps) appModule {
	h := handler.NewPixovueIntegrationHandler(repository.NewPixovueIntegrationRepo(d.db), nil)
	news := handler.NewPixovueNewsTokenHandler(repository.NewPixovueNewsRepo(d.db))
	return appModule{registerAPI: func(r chi.Router) {
		r.Post("/integrations/pixovue/token", h.CreateToken)
		r.Get("/integrations/pixovue/token", h.TokenStatus)
		r.Delete("/integrations/pixovue/token", h.RevokeToken)
		r.Post("/integrations/pixovue/news/token", news.CreateToken)
		r.Get("/integrations/pixovue/news/token", news.TokenStatus)
		r.Delete("/integrations/pixovue/news/token", news.RevokeToken)
	}}
}

func buildDashboardModule(d *appDeps) appModule {
	db := d.db
	sourceRepo := d.sourceRepo
	itemRepo := d.itemRepo
	digestRepo := repository.NewDigestRepo(db)
	llmUsageRepo := d.llmUsageRepo
	dashboardH := handler.NewDashboardHandler(sourceRepo, itemRepo, digestRepo, llmUsageRepo, d.cache)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Get("/dashboard", dashboardH.Get)
		},
	}
}

func buildReviewsModule(d *appDeps) appModule {
	db := d.db
	reviewQueueRepo := repository.NewReviewQueueRepo(db)
	weeklyReviewRepo := repository.NewWeeklyReviewRepo(db)
	reviewsH := handler.NewReviewsHandler(reviewQueueRepo, weeklyReviewRepo)

	return appModule{
		registerAPI: func(r chi.Router) {
			r.Route("/reviews", func(r chi.Router) {
				r.Get("/due", reviewsH.Due)
				r.Post("/{id}/done", func(w http.ResponseWriter, r *http.Request) {
					reviewsH.MarkDone(w, r, chi.URLParam(r, "id"))
				})
				r.Post("/{id}/snooze", func(w http.ResponseWriter, r *http.Request) {
					reviewsH.Snooze(w, r, chi.URLParam(r, "id"))
				})
				r.Get("/weekly/latest", reviewsH.WeeklyLatest)
			})
		},
	}
}

func buildInternalModule(d *appDeps) appModule {
	db := d.db
	userRepo := d.userRepo
	userIdentityRepo := repository.NewUserIdentityRepo(db)
	obsidianExportRepo := repository.NewObsidianExportRepo(db)
	itemInngestRepo := repository.NewItemInngestRepo(db)
	digestInngestRepo := repository.NewDigestInngestRepo(db)
	userSettingsRepo := d.userSettingsRepo

	obsidianExportSvc := service.NewObsidianExportService(d.itemRepo, repository.NewItemExportRepo(db), obsidianExportRepo, d.githubApp)

	internalH := handler.NewInternalHandler(userRepo, userIdentityRepo, obsidianExportRepo, itemInngestRepo, digestInngestRepo, userSettingsRepo, d.secretCipher, d.eventPublisher, db, d.cache, d.worker, d.oneSignal, d.githubApp, d.search)

	inngestHandler := inngestfn.NewHandler(db, d.worker, d.resend, d.oneSignal, obsidianExportSvc, d.cache, d.search, d.keyProvider)

	return appModule{
		registerPublic: func(r chi.Router) {
			r.Mount("/api/inngest", ensureInngestPutNoContent(inngestHandler))
			r.Post("/api/internal/users/upsert", internalH.UpsertUser)
			r.Post("/api/internal/users/resolve-identity", internalH.ResolveIdentity)
			r.Post("/api/internal/settings/obsidian-github/installation", internalH.UpsertObsidianGitHubInstallation)
			r.Post("/api/internal/debug/digests/generate", internalH.DebugGenerateDigest)
			r.Post("/api/internal/debug/digests/send", internalH.DebugSendDigest)
			r.Post("/api/internal/debug/embeddings/backfill", internalH.DebugBackfillEmbeddings)
			r.Post("/api/internal/debug/titles/backfill", internalH.DebugBackfillTranslatedTitles)
			r.Post("/api/internal/debug/llm-usage/backfill-openrouter-costs", internalH.DebugBackfillOpenRouterCosts)
			r.Get("/api/internal/debug/search/backfill", internalH.DebugGetItemSearchBackfillRuns)
			r.Post("/api/internal/debug/search/backfill", internalH.DebugBackfillItemSearch)
			r.Delete("/api/internal/debug/search/backfill", internalH.DebugDeleteFinishedItemSearchBackfillRuns)
			r.Post("/api/internal/debug/push/test", internalH.DebugSendPushTest)
			r.Get("/api/internal/debug/system-status", internalH.DebugSystemStatus)
		},
	}
}

func preloadDynamicModels(ctx context.Context, d *appDeps) {
	db := d.db
	openRouterModelRepo := repository.NewOpenRouterModelRepo(db)
	poeModelRepo := repository.NewPoeModelRepo(db)
	featherlessModelRepo := repository.NewFeatherlessModelRepo(db)
	deepinfraModelRepo := repository.NewDeepInfraModelRepo(db)

	if latestModels, _, err := openRouterModelRepo.ListLatestSnapshots(ctx); err != nil {
		log.Printf("openrouter snapshot preload failed: %v", err)
	} else {
		service.SetDynamicChatModelsForProvider("openrouter", service.OpenRouterSnapshotsToCatalogModels(latestModels))
	}
	if latestModels, _, err := poeModelRepo.ListLatestSnapshots(ctx); err != nil {
		log.Printf("poe snapshot preload failed: %v", err)
	} else {
		service.SetDynamicChatModelsForProvider("poe", service.PoeSnapshotsToCatalogModels(latestModels))
	}
	if latestModels, _, err := featherlessModelRepo.ListLatestSnapshots(ctx); err != nil {
		log.Printf("featherless snapshot preload failed: %v", err)
	} else {
		service.SetDynamicChatModelsForProvider("featherless", service.FeatherlessSnapshotsToCatalogModels(latestModels))
	}
	if latestModels, _, err := deepinfraModelRepo.ListLatestSnapshots(ctx); err != nil {
		log.Printf("deepinfra snapshot preload failed: %v", err)
	} else {
		service.SetDynamicChatModelsForProvider("deepinfra", service.DeepInfraSnapshotsToCatalogModels(latestModels))
	}
}

func buildEvaluationLabModule(d *appDeps) appModule {
	return appModule{registerAPI: func(r chi.Router) {
		handler.RegisterEvalLabRoutes(r, evaluationlab.Store{DB: d.db}, repository.NewEvaluationLabProductionRepo(d.db),
			d.userRepo, service.NewPromptAdminAuthServiceFromEnv())
	}}
}
