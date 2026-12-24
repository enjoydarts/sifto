package inngest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/enjoydarts/sifto/api/internal/timeutil"
	"github.com/enjoydarts/sifto/api/internal/topiccatalog"
	"github.com/inngest/inngestgo/step"
)

type llmPrimaryFailure struct {
	Model   *string
	Message string
}

type processItemEventData struct {
	ItemID    string `json:"item_id"`
	SourceID  string `json:"source_id"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	TriggerID string `json:"trigger_id"`
	Reason    string `json:"reason"`
}

type processItemDeps struct {
	itemRepo           *repository.ItemInngestRepo
	itemViewRepo       *repository.ItemRepo
	llmUsageRepo       *repository.LLMUsageLogRepo
	llmExecutionRepo   *repository.LLMExecutionEventRepo
	sourceRepo         *repository.SourceRepo
	userSettingsRepo   *repository.UserSettingsRepo
	userRepo           *repository.UserRepo
	pushLogRepo        *repository.PushNotificationLogRepo
	notificationRepo   *repository.NotificationPriorityRepo
	readingGoalRepo    *repository.ReadingGoalRepo
	qualityRepo        *repository.ItemQualityEvaluationRepo
	productionEvalRepo *repository.EvaluationLabProductionRepo
	jevShadowRepo      *repository.JevShadowRepo
	worker             *service.WorkerClient
	jev                *service.JevClient
	jevCatalog         service.JevCatalog
	d1                 *service.JevClient
	d1Catalog          service.JevCatalog
	openAI             *service.OpenAIClient
	oneSignal          *service.OneSignalClient
	publisher          *service.EventPublisher
	keyProvider        *service.UserKeyProvider
	cache              service.JSONCache
	promptResolver     *service.PromptResolver
	pickScoreThreshold float64
	pickMaxPerDay      int
}

type processFactsAttemptResult struct {
	Facts           *service.ExtractFactsResponse
	Runtime         *llmRuntime
	PrimaryFailure  *llmPrimaryFailure
	WorkerElapsedMS *int
}

type processSummaryAttemptResult struct {
	Summary         *service.SummarizeResponse
	Runtime         *llmRuntime
	PrimaryFailure  *llmPrimaryFailure
	WorkerElapsedMS *int
}

type processFactsStageResult struct {
	Facts      *service.ExtractFactsResponse
	Check      *service.FactsCheckResponse
	RetryCount int
}

type processSummaryStageResult struct {
	Summary    *service.SummarizeResponse
	Check      *service.SummaryFaithfulnessResponse
	RetryCount int
}

type processExtractBodyAttemptResult struct {
	Extracted    *service.ExtractBodyResponse `json:"extracted,omitempty"`
	Partial      *service.ExtractBodyResponse `json:"partial,omitempty"`
	ErrorMessage string                       `json:"error_message,omitempty"`
}

func processItemStatusIsTerminal(status string) bool {
	return strings.TrimSpace(status) == "summarized"
}

func productionRoutingFingerprint(deps processItemDeps, kind string) string {
	if kind != "facts" && kind != "faithfulness" {
		return ""
	}
	// Hash the configured gate as a whole. Hashing only the evaluator that
	// accepted a case would split the denominator by the decision itself.
	type gateConfiguration struct {
		Provider      string
		Model         string
		RubricHash    string
		PromptHash    string
		FormatHash    string
		PolicyHash    string
		ExecutionHash string
	}
	var gates []gateConfiguration
	for _, gate := range []struct {
		provider string
		catalog  service.JevCatalog
		client   *service.JevClient
	}{
		{provider: "jev", catalog: deps.jevCatalog, client: deps.jev},
		{provider: "d1", catalog: deps.d1Catalog, client: deps.d1},
	} {
		if gate.client == nil {
			continue
		}
		if gate.provider == "d1" {
			gate.catalog.GatePolicy.Version = d1GatePolicyVersion
		}
		var m service.EvalLabManifest
		if kind == "faithfulness" {
			input := service.EvalLabFaithfulnessCase{CaseKey: "routing-configuration", Facts: []string{"Configuration snapshot."}, Summary: "Configuration snapshot."}
			target := service.EvalLabTarget{Provider: gate.provider, RequestedModel: gate.catalog.DefaultModel, UnknownCostCapUSD: 1}
			plan, err := service.PlanEvalLabFaithfulness(gate.catalog, target, []service.EvalLabFaithfulnessCase{input})
			if err != nil || len(plan.Cases) == 0 {
				return ""
			}
			m = plan.Cases[0]
		} else {
			manifest, err := service.ProductionFactsManifest(gate.catalog, gate.provider, gate.catalog.DefaultModel, "Configuration snapshot.", "Configuration snapshot.", []string{"Configuration snapshot."})
			if err != nil {
				return ""
			}
			m = manifest
		}
		gates = append(gates, gateConfiguration{Provider: gate.provider, Model: m.RequestedModel, RubricHash: m.RubricHash,
			PromptHash: m.PromptHash, FormatHash: m.FormatHash, PolicyHash: m.DecisionRulesHash, ExecutionHash: m.ExecutionConfigHash})
	}
	snapshot, err := json.Marshal(struct {
		RoutingVersion     string
		Kind               string
		Evaluators         []gateConfiguration
		SecondaryFor       []service.JevEscalationReason
		SecondaryTimeoutMS int64
	}{
		RoutingVersion: "jev-then-conditional-d1-v1", Kind: kind, Evaluators: gates, SecondaryTimeoutMS: d1GateTimeout.Milliseconds(),
		SecondaryFor: []service.JevEscalationReason{service.JevEscalationLowConfidence, service.JevEscalationLowDimensionScore},
	})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(snapshot)
	return hex.EncodeToString(digest[:])
}

func recordProductionRouteDecision(ctx context.Context, deps processItemDeps, itemID, triggerID, kind string, attempt int, acceptedProvider string) {
	if deps.productionEvalRepo == nil {
		return
	}
	decision, reason := "review_requested", "precheck_not_accepted"
	if acceptedProvider != "" {
		decision, reason = "continue", "precheck_accepted"
	}
	if err := deps.productionEvalRepo.RecordRoute(ctx, itemID, triggerID, kind, attempt, decision, reason, acceptedProvider, productionRoutingFingerprint(deps, kind), time.Now().UTC()); err != nil {
		log.Printf("record production evaluation route item_id=%s type=%s attempt=%d: %v", itemID, kind, attempt, err)
	}
}

func markProductionReviewDispatched(ctx context.Context, deps processItemDeps, itemID, triggerID, kind string, attempt int) {
	if deps.productionEvalRepo == nil {
		return
	}
	if err := deps.productionEvalRepo.MarkReviewDispatched(ctx, itemID, triggerID, kind, attempt, "", time.Now().UTC()); err != nil {
		log.Printf("record production review dispatch item_id=%s type=%s attempt=%d: %v", itemID, kind, attempt, err)
	}
}

func markProductionReviewCompleted(ctx context.Context, deps processItemDeps, itemID, triggerID, kind string, attempt int, status string) {
	if deps.productionEvalRepo == nil {
		return
	}
	if err := deps.productionEvalRepo.MarkReviewCompleted(ctx, itemID, triggerID, kind, attempt, status, time.Now().UTC()); err != nil {
		log.Printf("record production review completion item_id=%s type=%s attempt=%d: %v", itemID, kind, attempt, err)
	}
}

func shouldRetryExtractBody(attempt int, err error) bool {
	if err == nil {
		return false
	}
	if isPermanentExtractBodyFailure(err) {
		return false
	}
	return attempt < 2
}

func isPermanentExtractBodyFailure(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	permanentHints := []string{
		"youtube transcript unavailable",
		"status 422 detail=failed to extract body",
		"status 401",
		"status=401",
		"401 http forbidden",
		"status 403",
		"status=403",
		"403 forbidden",
		"status 404",
		"status=404",
		"404 not found",
		"status 410",
		"status=410",
		"410 gone",
	}
	for _, hint := range permanentHints {
		if strings.Contains(message, hint) {
			return true
		}
	}
	return false
}

func shouldDeleteOnExtractBodyFailure(err error) bool {
	return err != nil
}

var extractComparablePunctuation = regexp.MustCompile(`[[:punct:]\p{P}\p{S}]+`)

func invalidExtractReason(title *string, content string) string {
	if looksLikeInvalidExtractTitle(title) {
		return "invalid extracted title"
	}
	contentTrimmed := strings.TrimSpace(content)
	if contentTrimmed == "" {
		return "empty extracted content"
	}
	if looksLikeJavaScriptPlaceholder(contentTrimmed) {
		return "javascript placeholder content"
	}
	if looksLikeTitleOnlyExtract(title, contentTrimmed) {
		return "title-only extracted content"
	}
	return ""
}

func looksLikeInvalidExtractTitle(title *string) bool {
	if title == nil {
		return false
	}
	switch normalizeExtractComparable(*title) {
	case normalizeExtractComparable("JavaScriptが利用できません。"):
		return true
	case normalizeExtractComparable("JavaScriptは利用できません。"):
		return true
	default:
		return false
	}
}

func looksLikeJavaScriptPlaceholder(content string) bool {
	normalized := normalizeExtractComparable(content)
	if normalized == "" {
		return true
	}
	if utf8.RuneCountInString(normalized) > 200 {
		return false
	}
	placeholders := []string{
		"please enable javascript",
		"please enable javascript to view the comments powered by disqus",
		"javascript is disabled in your browser",
		"javascript is required to view this page",
		"javascriptを有効にしてください",
		"javascriptを有効にしてご覧ください",
	}
	for _, placeholder := range placeholders {
		if strings.Contains(normalized, normalizeExtractComparable(placeholder)) {
			return true
		}
	}
	return false
}

func looksLikeTitleOnlyExtract(title *string, content string) bool {
	if title == nil {
		return false
	}
	titleNormalized := normalizeExtractComparable(*title)
	contentNormalized := normalizeExtractComparable(content)
	if titleNormalized == "" || contentNormalized == "" {
		return false
	}
	if contentNormalized == titleNormalized {
		return true
	}
	contentLen := utf8.RuneCountInString(contentNormalized)
	titleLen := utf8.RuneCountInString(titleNormalized)
	if contentLen <= titleLen+16 && (strings.Contains(contentNormalized, titleNormalized) || strings.Contains(titleNormalized, contentNormalized)) {
		return true
	}
	return false
}

func normalizeExtractComparable(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = extractComparablePunctuation.ReplaceAllString(value, " ")
	return strings.Join(strings.Fields(value), " ")
}

func executionFailedModel(runtime *llmRuntime, resolvedModel *string) *string {
	if runtime != nil && runtime.Model != nil && strings.TrimSpace(*runtime.Model) != "" {
		return runtime.Model
	}
	if resolvedModel == nil {
		return nil
	}
	model := strings.TrimSpace(*resolvedModel)
	if model == "" {
		return nil
	}
	return &model
}

func isTransientLLMWorkerError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "parse failed: response_snippet=") {
		return true
	}
	transientHints := []string{
		"status=429",
		"status 429",
		"code\":429",
		"rate limit",
		"status=404",
		"status 404",
		"code\":404",
		"status=502",
		"status 502",
		"code\":502",
		"provider returned error",
		"empty choices",
		"context deadline exceeded",
		"timeout",
		"timed out",
		"overload",
		"temporarily unavailable",
	}
	for _, hint := range transientHints {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

func canUseLLMFallback(primaryResolvedModel, fallbackModel *string, err error) bool {
	return isRetryableLLMAttemptError(err) && hasDistinctLLMFallback(primaryResolvedModel, fallbackModel)
}

func isRetryableLLMAttemptError(err error) bool {
	if err == nil {
		return false
	}
	if isTransientLLMWorkerError(err) {
		return true
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	return strings.Contains(msg, "parse failed")
}

func hasDistinctLLMFallback(primaryResolvedModel, fallbackModel *string) bool {
	if fallbackModel == nil {
		return false
	}
	fallback := strings.TrimSpace(*fallbackModel)
	if fallback == "" {
		return false
	}
	if primaryResolvedModel != nil && strings.EqualFold(strings.TrimSpace(*primaryResolvedModel), fallback) {
		return false
	}
	return true
}

func shouldRetryFactsCheckSameModel(verdict string, sameModelRetried bool) bool {
	return !sameModelRetried && strings.EqualFold(strings.TrimSpace(verdict), "fail")
}

func fallbackFactsCheckWarning(err error) *service.FactsCheckResponse {
	comment := "事実抽出チェックの判定取得に失敗したため要確認です。"
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if msg != "" {
			comment = fmt.Sprintf("事実抽出チェックの判定取得に失敗したため要確認です: %s", msg)
		}
	}
	if len(comment) > 240 {
		comment = comment[:240]
	}
	return &service.FactsCheckResponse{
		Verdict:      "warn",
		ShortComment: comment,
	}
}

func fallbackFaithfulnessCheckWarning(err error) *service.SummaryFaithfulnessResponse {
	if err == nil {
		return nil
	}
	message := strings.ToLower(err.Error())
	if !strings.Contains(message, "parse failed") && !strings.Contains(message, "short_comment missing") {
		return nil
	}
	return &service.SummaryFaithfulnessResponse{Verdict: "warn", ShortComment: "要約の忠実性チェックの応答を読み取れなかったため要確認です。"}
}

func resolveProcessItemTitleForLLM(extractedTitle *string, fallbackTitle string) *string {
	titleForLLM := extractedTitle
	if titleForLLM == nil || strings.TrimSpace(*titleForLLM) == "" {
		eventTitle := strings.TrimSpace(fallbackTitle)
		if eventTitle != "" {
			titleForLLM = &eventTitle
		}
	}
	return titleForLLM
}

func ptrStringValue(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func itemDetailCacheVersionKey(itemID string) string {
	return service.ItemDetailCacheVersionKey(itemID)
}

func userItemsCacheVersionKey(userID string) string {
	return fmt.Sprintf("cache_version:user_items:%s", userID)
}

func bumpProcessItemDetailCacheVersion(ctx context.Context, cache service.JSONCache, itemID string) {
	if cache == nil || itemID == "" {
		return
	}
	if _, err := cache.BumpVersion(ctx, itemDetailCacheVersionKey(itemID)); err != nil {
		log.Printf("process-item cache bump failed item_id=%s err=%v", itemID, err)
	}
}

func bumpProcessUserItemsCacheVersion(ctx context.Context, cache service.JSONCache, userID string) {
	if cache == nil || userID == "" {
		return
	}
	if _, err := cache.BumpVersion(ctx, userItemsCacheVersionKey(userID)); err != nil {
		log.Printf("process-item user-items cache bump failed user_id=%s err=%v", userID, err)
	}
}

func persistPartialExtractMetadata(ctx context.Context, itemRepo *repository.ItemInngestRepo, cache service.JSONCache, itemID string, partial *service.ExtractBodyResponse) {
	if itemRepo == nil || partial == nil {
		return
	}
	if partial.Title == nil && partial.ImageURL == nil && partial.PublishedAt == nil {
		return
	}
	var publishedAt *time.Time
	if partial.PublishedAt != nil {
		if ts, err := time.Parse("2006-01-02", strings.TrimSpace(*partial.PublishedAt)); err == nil {
			publishedAt = &ts
		}
	}
	if err := itemRepo.UpdateExtractMetadata(ctx, itemID, partial.Title, partial.ImageURL, publishedAt); err != nil {
		log.Printf("process-item partial-extract metadata save failed item_id=%s err=%v", itemID, err)
		return
	}
	bumpProcessItemDetailCacheVersion(ctx, cache, itemID)
}

func markProcessItemFailed(ctx context.Context, itemRepo *repository.ItemInngestRepo, cache service.JSONCache, itemID, stage string, err error) error {
	msg := fmt.Sprintf("%s: %v", stage, err)
	_ = itemRepo.MarkFailed(ctx, itemID, &msg)
	bumpProcessItemDetailCacheVersion(ctx, cache, itemID)
	return fmt.Errorf("%s: %w", stage, err)
}

func markProcessItemDeleted(ctx context.Context, itemRepo *repository.ItemInngestRepo, cache service.JSONCache, itemID, reason string, err error) error {
	msg := fmt.Sprintf("%s: %v", reason, err)
	if markErr := itemRepo.MarkDeleted(ctx, itemID, &msg); markErr != nil {
		return fmt.Errorf("mark item deleted: %w", markErr)
	}
	bumpProcessItemDetailCacheVersion(ctx, cache, itemID)
	return nil
}

func extractAndPersistFacts(
	ctx context.Context,
	deps processItemDeps,
	data processItemEventData,
	itemID string,
	userIDPtr *string,
	userModelSettings *model.UserSettings,
	titleForLLM *string,
	content string,
) (*processFactsStageResult, error) {
	const maxFactsAttempts = 4

	var factsResp *service.ExtractFactsResponse
	var finalFactsCheck *service.FactsCheckResponse
	var factsRetryCount int
	var primaryModelOverride *string
	var fallbackModelOverride *string
	var factsPrimaryModel *string
	var factsSecondaryModel *string
	var factsSecondaryRatePercent int
	if userModelSettings != nil {
		factsPrimaryModel = ptrStringOrNil(userModelSettings.FactsModel)
		factsSecondaryModel = ptrStringOrNil(userModelSettings.FactsSecondaryModel)
		factsSecondaryRatePercent = userModelSettings.FactsSecondaryRatePercent
		selectedModel, err := step.Run(ctx, "select-facts-model", func(ctx context.Context) (*string, error) {
			return service.ChooseSplitPrimaryModelWithUsage(
				ctx,
				deps.cache,
				ptrStringValue(userIDPtr),
				"facts",
				factsPrimaryModel,
				factsSecondaryModel,
				factsSecondaryRatePercent,
			), nil
		})
		if err != nil {
			return nil, fmt.Errorf("select facts model: %w", err)
		}
		primaryModelOverride = selectedModel
		fallbackModelOverride = ptrStringOrNil(userModelSettings.FactsFallbackModel)
	}
	currentModelOverride := primaryModelOverride
	usingFallback := false
	sameModelRetried := false
	factsPromptResolution := service.ResolvePromptResolution(ctx, deps.promptResolver, service.PromptResolveInput{
		PromptKey:      "facts.default",
		AssignmentUnit: "item_id",
		AssignmentKey:  itemID,
	})
	factsPromptConfig := service.WorkerPromptConfigFromResolution(factsPromptResolution)

	for attempt := 0; attempt < maxFactsAttempts; attempt++ {
		stepLabel := "extract-facts"
		if attempt > 0 {
			stepLabel = fmt.Sprintf("extract-facts-%d", attempt+1)
		}
		var currentRuntime *llmRuntime
		factsAttempt, err := step.Run(ctx, stepLabel, func(ctx context.Context) (*processFactsAttemptResult, error) {
			log.Printf("process-item extract-facts start item_id=%s attempt=%d", itemID, attempt+1)
			runtime, err := resolveLLMRuntime(ctx, deps.keyProvider, userIDPtr, currentModelOverride, "facts")
			if err != nil {
				return nil, err
			}
			currentRuntime = runtime
			workerCtx := service.WithWorkerTraceMetadata(ctx, "facts", userIDPtr, &data.SourceID, &itemID, nil)
			started := time.Now()
			resp, err := deps.worker.ExtractFactsWithModel(
				workerCtx,
				titleForLLM,
				content,
				runtime.AnthropicKey,
				runtime.GoogleKey,
				runtime.GroqKey,
				runtime.DeepSeekKey,
				runtime.AlibabaKey,
				runtime.MistralKey,
				runtime.XAIKey,
				runtime.ZAIKey,
				runtime.FireworksKey,
				runtime.OpenAIKey,
				runtime.Model,
				factsPromptConfig,
			)
			if err != nil {
				if !canUseLLMFallback(runtime.Model, fallbackModelOverride, err) {
					return nil, err
				}
				primaryFailure := &llmPrimaryFailure{Model: runtime.Model, Message: err.Error()}
				log.Printf("process-item extract-facts fallback item_id=%s attempt=%d primary_model=%s fallback_model=%s", itemID, attempt+1, ptrStringValue(runtime.Model), ptrStringValue(fallbackModelOverride))
				fallbackRuntime, fallbackErr := resolveLLMRuntime(ctx, deps.keyProvider, userIDPtr, fallbackModelOverride, "facts")
				if fallbackErr != nil {
					return nil, fallbackErr
				}
				currentRuntime = fallbackRuntime
				started = time.Now()
				resp, fallbackErr = deps.worker.ExtractFactsWithModel(
					workerCtx,
					titleForLLM,
					content,
					fallbackRuntime.AnthropicKey,
					fallbackRuntime.GoogleKey,
					fallbackRuntime.GroqKey,
					fallbackRuntime.DeepSeekKey,
					fallbackRuntime.AlibabaKey,
					fallbackRuntime.MistralKey,
					fallbackRuntime.XAIKey,
					fallbackRuntime.ZAIKey,
					fallbackRuntime.FireworksKey,
					fallbackRuntime.OpenAIKey,
					fallbackRuntime.Model,
					factsPromptConfig,
				)
				if fallbackErr != nil {
					return nil, fallbackErr
				}
				return &processFactsAttemptResult{Facts: resp, Runtime: fallbackRuntime, PrimaryFailure: primaryFailure, WorkerElapsedMS: workerRoundTripMS(started)}, nil
			}
			return &processFactsAttemptResult{
				Facts:           resp,
				Runtime:         runtime,
				WorkerElapsedMS: workerRoundTripMS(started),
			}, nil
		})
		if err != nil {
			failedModel := executionFailedModel(currentRuntime, currentModelOverride)
			if factsAttempt != nil {
				failedModel = executionFailedModel(factsAttempt.Runtime, failedModel)
			}
			recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "facts", failedModel, attempt, userIDPtr, &data.SourceID, &itemID, nil, factsPromptResolution, err)
			return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "extract facts", err)
		}
		if factsAttempt.PrimaryFailure != nil {
			recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "facts", factsAttempt.PrimaryFailure.Model, attempt, userIDPtr, &data.SourceID, &itemID, nil, factsPromptResolution, fmt.Errorf("%s", factsAttempt.PrimaryFailure.Message))
			currentModelOverride = fallbackModelOverride
			usingFallback = true
			sameModelRetried = false
		}

		factsResp = factsAttempt.Facts
		recordLLMExecutionFailuresFromUsage(ctx, deps.llmExecutionRepo, "facts", factsResp.LLM, attempt, userIDPtr, &data.SourceID, &itemID, nil, factsPromptResolution)
		recordLLMUsage(ctx, deps.llmUsageRepo, "facts", factsResp.LLM, userIDPtr, &data.SourceID, &itemID, nil, factsPromptResolution)
		recordLLMExecutionFailuresFromUsage(ctx, deps.llmExecutionRepo, "facts_localization", factsResp.FactsLocalizationLLM, attempt, userIDPtr, &data.SourceID, &itemID, nil, nil)
		recordLLMUsage(ctx, deps.llmUsageRepo, "facts_localization", factsResp.FactsLocalizationLLM, userIDPtr, &data.SourceID, &itemID, nil, nil)
		if len(factsResp.Facts) == 0 {
			err := fmt.Errorf("empty facts returned from worker")
			recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "facts", factsAttempt.Runtime.Model, attempt, userIDPtr, &data.SourceID, &itemID, nil, factsPromptResolution, err)
			if canUseLLMFallback(factsAttempt.Runtime.Model, fallbackModelOverride, err) {
				log.Printf("process-item extract-facts fallback-empty item_id=%s attempt=%d primary_model=%s fallback_model=%s", itemID, attempt+1, ptrStringValue(factsAttempt.Runtime.Model), ptrStringValue(fallbackModelOverride))
				currentModelOverride = fallbackModelOverride
				usingFallback = true
				sameModelRetried = false
				continue
			}
			return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "extract facts", err)
		}
		observation := workerExecutionObservation(factsAttempt.WorkerElapsedMS, usingFallback, factsResp.LLM)
		if factsResp.FactsLocalizationLLM != nil {
			observation.WorkerElapsedMS = nil
		}
		recordLLMExecutionSuccess(ctx, deps.llmExecutionRepo, "facts", factsResp.LLM, attempt, userIDPtr, &data.SourceID, &itemID, nil, factsPromptResolution, observation)
		recordLLMExecutionSuccess(ctx, deps.llmExecutionRepo, "facts_localization", factsResp.FactsLocalizationLLM, attempt, userIDPtr, &data.SourceID, &itemID, nil, nil)
		service.RecordSplitPrimaryModelUsage(ctx, deps.cache, ptrStringValue(userIDPtr), "facts", factsPrimaryModel, factsSecondaryModel, factsSecondaryRatePercent, executionFailedModel(factsAttempt.Runtime, currentModelOverride))
		log.Printf("process-item extract-facts done item_id=%s facts=%d attempt=%d", itemID, len(factsResp.Facts), attempt+1)

		var factsCheckModel *string
		var factsCheckFallbackModel *string
		if userModelSettings != nil {
			factsCheckModel = ptrStringOrNil(userModelSettings.FactsCheckModel)
			factsCheckFallbackModel = ptrStringOrNil(userModelSettings.FactsCheckFallbackModel)
		}
		var factsCheck *service.FactsCheckResponse
		var shouldRetry bool
		provider := executeFactsQualityGate(ctx, deps, data, itemID, userIDPtr, attempt, titleForLLM, content, factsResp.Facts)
		recordProductionRouteDecision(ctx, deps, itemID, data.TriggerID, "facts", attempt, provider)
		if provider != "" {
			factsCheck = &service.FactsCheckResponse{Verdict: "pass", ShortComment: qualityGateComment(provider)}
		} else {
			markProductionReviewDispatched(ctx, deps, itemID, data.TriggerID, "facts", attempt)
			factsCheck, shouldRetry, err = executeLLMCheck(ctx, deps, llmCheckConfig[service.FactsCheckResponse]{
				baseStepName:   "check-facts",
				purpose:        "facts_check",
				resolvePurpose: "facts",
				attempt:        attempt,
				userID:         userIDPtr,
				sourceID:       &data.SourceID,
				itemID:         &itemID,
				modelOverride:  factsCheckModel,
				fallbackModel:  factsCheckFallbackModel,
				defaultRuntime: factsAttempt.Runtime,
				call: func(runtime *llmRuntime) (*service.FactsCheckResponse, error) {
					workerCtx := service.WithWorkerTraceMetadata(ctx, "facts_check", userIDPtr, &data.SourceID, &itemID, nil)
					return deps.worker.CheckFactsWithModel(
						workerCtx,
						titleForLLM,
						content,
						factsResp.Facts,
						runtime.AnthropicKey,
						runtime.GoogleKey,
						runtime.GroqKey,
						runtime.DeepSeekKey,
						runtime.AlibabaKey,
						runtime.MistralKey,
						runtime.XAIKey,
						runtime.ZAIKey,
						runtime.FireworksKey,
						runtime.OpenAIKey,
						runtime.Model,
					)
				},
				getLLM:     func(result *service.FactsCheckResponse) *service.LLMUsage { return result.LLM },
				getVerdict: func(result *service.FactsCheckResponse) string { return result.Verdict },
				onExecutionError: func(err error) *service.FactsCheckResponse {
					return fallbackFactsCheckWarning(err)
				},
			})
		}
		if err != nil {
			markProductionReviewCompleted(ctx, deps, itemID, data.TriggerID, "facts", attempt, "failed")
			return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "facts check", err)
		}
		if provider == "" {
			markProductionReviewCompleted(ctx, deps, itemID, data.TriggerID, "facts", attempt, "completed")
		}

		finalFactsCheck = factsCheck
		if !shouldRetry {
			factsRetryCount = attempt
			break
		}
		if shouldRetryFactsCheckSameModel(factsCheck.Verdict, sameModelRetried) {
			log.Printf("process-item facts_check retry-same-model item_id=%s attempt=%d verdict=%s comment=%s", itemID, attempt+1, factsCheck.Verdict, factsCheck.ShortComment)
			sameModelRetried = true
			continue
		}
		if !usingFallback && hasDistinctLLMFallback(factsAttempt.Runtime.Model, fallbackModelOverride) {
			log.Printf("process-item facts_check fallback-model item_id=%s attempt=%d primary_model=%s fallback_model=%s verdict=%s", itemID, attempt+1, ptrStringValue(factsAttempt.Runtime.Model), ptrStringValue(fallbackModelOverride), factsCheck.Verdict)
			currentModelOverride = fallbackModelOverride
			usingFallback = true
			sameModelRetried = false
			continue
		}
		factsRetryCount = attempt
		break
	}

	if factsResp == nil {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "extract facts", fmt.Errorf("facts extraction produced no result"))
	}
	if finalFactsCheck == nil {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "facts check", fmt.Errorf("facts check produced no result"))
	}
	if err := deps.itemRepo.InsertFacts(ctx, itemID, factsResp.Facts); err != nil {
		return nil, fmt.Errorf("insert facts: %w", err)
	}
	var factsCheckComment *string
	if comment := strings.TrimSpace(finalFactsCheck.ShortComment); comment != "" {
		factsCheckComment = &comment
	}
	if err := deps.itemRepo.UpsertFactsCheck(ctx, itemID, finalFactsCheck.Verdict, factsRetryCount, factsCheckComment); err != nil {
		return nil, fmt.Errorf("upsert facts check: %w", err)
	}
	if finalFactsCheck.Verdict == "fail" {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "facts check", fmt.Errorf("%s", finalFactsCheck.ShortComment))
	}
	bumpProcessItemDetailCacheVersion(ctx, deps.cache, itemID)
	log.Printf("process-item insert-facts done item_id=%s retries=%d facts_check=%s", itemID, factsRetryCount, finalFactsCheck.Verdict)

	return &processFactsStageResult{
		Facts:      factsResp,
		Check:      finalFactsCheck,
		RetryCount: factsRetryCount,
	}, nil
}

func summarizeAndPersistItem(
	ctx context.Context,
	deps processItemDeps,
	data processItemEventData,
	itemID string,
	userIDPtr *string,
	userModelSettings *model.UserSettings,
	titleForLLM *string,
	sourceContent string,
	facts []string,
) (*processSummaryStageResult, error) {
	const maxSummaryFaithfulnessRetries = 2

	var summary *service.SummarizeResponse
	var finalFaithfulness *service.SummaryFaithfulnessResponse
	var summaryRetryCount int
	summaryPromptResolution := service.ResolvePromptResolution(ctx, deps.promptResolver, service.PromptResolveInput{
		PromptKey:      "summary.default",
		AssignmentUnit: "item_id",
		AssignmentKey:  itemID,
	})
	summaryPromptConfig := service.WorkerPromptConfigFromResolution(summaryPromptResolution)

	for attempt := 0; attempt <= maxSummaryFaithfulnessRetries; attempt++ {
		stepLabel := "summarize"
		if attempt > 0 {
			stepLabel = fmt.Sprintf("summarize-%d", attempt+1)
		}
		var primaryModelOverride *string
		var fallbackModelOverride *string
		var summaryPrimaryModel *string
		var summarySecondaryModel *string
		var summarySecondaryRatePercent int
		if userModelSettings != nil {
			summaryPrimaryModel = ptrStringOrNil(userModelSettings.SummaryModel)
			summarySecondaryModel = ptrStringOrNil(userModelSettings.SummarySecondaryModel)
			summarySecondaryRatePercent = userModelSettings.SummarySecondaryRatePercent
			selectionStepLabel := "select-summary-model"
			if attempt > 0 {
				selectionStepLabel = fmt.Sprintf("select-summary-model-%d", attempt+1)
			}
			selectedModel, err := step.Run(ctx, selectionStepLabel, func(ctx context.Context) (*string, error) {
				return service.ChooseSplitPrimaryModelWithUsage(
					ctx,
					deps.cache,
					ptrStringValue(userIDPtr),
					"summary",
					summaryPrimaryModel,
					summarySecondaryModel,
					summarySecondaryRatePercent,
				), nil
			})
			if err != nil {
				return nil, fmt.Errorf("select summary model: %w", err)
			}
			primaryModelOverride = selectedModel
			fallbackModelOverride = ptrStringOrNil(userModelSettings.SummaryFallbackModel)
		}
		var primaryRuntime *llmRuntime
		summaryAttempt, err := step.Run(ctx, stepLabel, func(ctx context.Context) (*processSummaryAttemptResult, error) {
			log.Printf("process-item summarize start item_id=%s attempt=%d", itemID, attempt+1)
			runtime, err := resolveLLMRuntime(ctx, deps.keyProvider, userIDPtr, primaryModelOverride, "summary")
			if err != nil {
				return nil, err
			}
			primaryRuntime = runtime
			sourceChars := len(sourceContent)
			workerCtx := service.WithWorkerTraceMetadata(ctx, "summary", userIDPtr, &data.SourceID, &itemID, nil)
			started := time.Now()
			resp, err := deps.worker.SummarizeWithModel(workerCtx, titleForLLM, facts, &sourceChars, runtime.AnthropicKey, runtime.GoogleKey, runtime.GroqKey, runtime.DeepSeekKey, runtime.AlibabaKey, runtime.MistralKey, runtime.XAIKey, runtime.ZAIKey, runtime.FireworksKey, runtime.OpenAIKey, runtime.Model, summaryPromptConfig)
			if err != nil {
				if !canUseLLMFallback(runtime.Model, fallbackModelOverride, err) {
					return nil, err
				}
				primaryFailure := &llmPrimaryFailure{Model: runtime.Model, Message: err.Error()}
				log.Printf("process-item summarize fallback item_id=%s attempt=%d primary_model=%s fallback_model=%s", itemID, attempt+1, ptrStringValue(runtime.Model), ptrStringValue(fallbackModelOverride))
				fallbackRuntime, fallbackErr := resolveLLMRuntime(ctx, deps.keyProvider, userIDPtr, fallbackModelOverride, "summary")
				if fallbackErr != nil {
					return nil, fallbackErr
				}
				primaryRuntime = fallbackRuntime
				started = time.Now()
				resp, fallbackErr = deps.worker.SummarizeWithModel(workerCtx, titleForLLM, facts, &sourceChars, fallbackRuntime.AnthropicKey, fallbackRuntime.GoogleKey, fallbackRuntime.GroqKey, fallbackRuntime.DeepSeekKey, fallbackRuntime.AlibabaKey, fallbackRuntime.MistralKey, fallbackRuntime.XAIKey, fallbackRuntime.ZAIKey, fallbackRuntime.FireworksKey, fallbackRuntime.OpenAIKey, fallbackRuntime.Model, summaryPromptConfig)
				if fallbackErr != nil {
					return nil, fallbackErr
				}
				return &processSummaryAttemptResult{Summary: resp, Runtime: fallbackRuntime, PrimaryFailure: primaryFailure, WorkerElapsedMS: workerRoundTripMS(started)}, nil
			}
			return &processSummaryAttemptResult{
				Summary:         resp,
				Runtime:         runtime,
				WorkerElapsedMS: workerRoundTripMS(started),
			}, nil
		})
		if err != nil {
			failedModel := executionFailedModel(primaryRuntime, primaryModelOverride)
			if summaryAttempt != nil {
				failedModel = executionFailedModel(summaryAttempt.Runtime, failedModel)
			}
			recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "summary", failedModel, attempt, userIDPtr, &data.SourceID, &itemID, nil, summaryPromptResolution, err)
			return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "summarize", err)
		}
		if summaryAttempt.PrimaryFailure != nil {
			recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "summary", summaryAttempt.PrimaryFailure.Model, attempt, userIDPtr, &data.SourceID, &itemID, nil, summaryPromptResolution, fmt.Errorf("%s", summaryAttempt.PrimaryFailure.Message))
		}

		summary = summaryAttempt.Summary
		summary.Summary = strings.TrimSpace(summary.Summary)
		recordLLMExecutionFailuresFromUsage(ctx, deps.llmExecutionRepo, "summary", summary.LLM, attempt, userIDPtr, &data.SourceID, &itemID, nil, summaryPromptResolution)
		recordLLMUsage(ctx, deps.llmUsageRepo, "summary", summary.LLM, userIDPtr, &data.SourceID, &itemID, nil, summaryPromptResolution)
		if summary.Summary == "" {
			err := fmt.Errorf("empty summary returned from worker")
			recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "summary", summaryAttempt.Runtime.Model, attempt, userIDPtr, &data.SourceID, &itemID, nil, summaryPromptResolution, err)
			return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "summarize", err)
		}
		recordLLMExecutionSuccess(ctx, deps.llmExecutionRepo, "summary", summary.LLM, attempt, userIDPtr, &data.SourceID, &itemID, nil, summaryPromptResolution,
			workerExecutionObservation(summaryAttempt.WorkerElapsedMS, summaryAttempt.PrimaryFailure != nil, summary.LLM))
		service.RecordSplitPrimaryModelUsage(ctx, deps.cache, ptrStringValue(userIDPtr), "summary", summaryPrimaryModel, summarySecondaryModel, summarySecondaryRatePercent, executionFailedModel(summaryAttempt.Runtime, primaryModelOverride))

		var faithfulnessModel *string
		var faithfulnessFallbackModel *string
		if userModelSettings != nil {
			faithfulnessModel = ptrStringOrNil(userModelSettings.FaithfulnessCheckModel)
			faithfulnessFallbackModel = ptrStringOrNil(userModelSettings.FaithfulnessCheckFallbackModel)
		}
		var faithfulness *service.SummaryFaithfulnessResponse
		var shouldRetry bool
		provider := executeFaithfulnessQualityGate(ctx, deps, data, itemID, userIDPtr, attempt, titleForLLM, facts, summary.Summary)
		recordProductionRouteDecision(ctx, deps, itemID, data.TriggerID, "faithfulness", attempt, provider)
		if provider != "" {
			faithfulness = &service.SummaryFaithfulnessResponse{Verdict: "pass", ShortComment: qualityGateComment(provider)}
		} else {
			markProductionReviewDispatched(ctx, deps, itemID, data.TriggerID, "faithfulness", attempt)
			faithfulness, shouldRetry, err = executeLLMCheck(ctx, deps, llmCheckConfig[service.SummaryFaithfulnessResponse]{
				baseStepName:   "check-summary-faithfulness",
				purpose:        "faithfulness_check",
				resolvePurpose: "summary",
				attempt:        attempt,
				userID:         userIDPtr,
				sourceID:       &data.SourceID,
				itemID:         &itemID,
				modelOverride:  faithfulnessModel,
				fallbackModel:  faithfulnessFallbackModel,
				defaultRuntime: summaryAttempt.Runtime,
				call: func(runtime *llmRuntime) (*service.SummaryFaithfulnessResponse, error) {
					workerCtx := service.WithWorkerTraceMetadata(ctx, "faithfulness_check", userIDPtr, &data.SourceID, &itemID, nil)
					return deps.worker.CheckSummaryFaithfulnessWithModel(
						workerCtx,
						titleForLLM,
						facts,
						summary.Summary,
						runtime.AnthropicKey,
						runtime.GoogleKey,
						runtime.GroqKey,
						runtime.DeepSeekKey,
						runtime.AlibabaKey,
						runtime.MistralKey,
						runtime.XAIKey,
						runtime.ZAIKey,
						runtime.FireworksKey,
						runtime.OpenAIKey,
						runtime.Model,
					)
				},
				getLLM:           func(result *service.SummaryFaithfulnessResponse) *service.LLMUsage { return result.LLM },
				getVerdict:       func(result *service.SummaryFaithfulnessResponse) string { return result.Verdict },
				onExecutionError: fallbackFaithfulnessCheckWarning,
			})
		}
		if err != nil {
			markProductionReviewCompleted(ctx, deps, itemID, data.TriggerID, "faithfulness", attempt, "failed")
			return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "faithfulness check", err)
		}
		if provider == "" {
			markProductionReviewCompleted(ctx, deps, itemID, data.TriggerID, "faithfulness", attempt, "completed")
		}

		finalFaithfulness = faithfulness
		if !shouldRetry || attempt >= maxSummaryFaithfulnessRetries {
			summaryRetryCount = attempt
			break
		}
		log.Printf("process-item faithfulness retry item_id=%s attempt=%d verdict=%s comment=%s", itemID, attempt+1, faithfulness.Verdict, faithfulness.ShortComment)
	}

	if summary == nil {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "summarize", fmt.Errorf("summary generation produced no result"))
	}
	if finalFaithfulness == nil {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "faithfulness check", fmt.Errorf("faithfulness check produced no result"))
	}
	var faithfulnessComment *string
	if comment := strings.TrimSpace(finalFaithfulness.ShortComment); comment != "" {
		faithfulnessComment = &comment
	}
	if err := deps.itemRepo.UpsertSummaryFaithfulnessCheck(ctx, itemID, finalFaithfulness.Verdict, summaryRetryCount, faithfulnessComment); err != nil {
		return nil, fmt.Errorf("upsert summary faithfulness check: %w", err)
	}
	if finalFaithfulness.Verdict == "fail" {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "faithfulness check", fmt.Errorf("%s", finalFaithfulness.ShortComment))
	}
	genre := ""
	if summary.Genre != nil {
		genre = *summary.Genre
	}
	canonicalTopics, err := topiccatalog.Normalize(summary.Topics, genre)
	if err != nil {
		return nil, markProcessItemFailed(ctx, deps.itemRepo, deps.cache, itemID, "normalize topics", err)
	}
	summary.Topics = canonicalTopics
	if err := deps.itemRepo.InsertSummary(
		ctx,
		itemID,
		summary.Summary,
		summary.Topics,
		summary.Genre,
		summary.OtherGenreLabel,
		summary.TranslatedTitle,
		summary.Score,
		summary.ScoreBreakdown,
		summary.ScoreReason,
		summary.ScorePolicyVersion,
	); err != nil {
		return nil, fmt.Errorf("insert summary: %w", err)
	}
	if userIDPtr != nil {
		if err := deps.itemViewRepo.PersistPersonalScores(ctx, *userIDPtr, []string{itemID}); err != nil {
			log.Printf("process-item personal score persist failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
		}
		bumpProcessUserItemsCacheVersion(ctx, deps.cache, *userIDPtr)
	}
	bumpProcessItemDetailCacheVersion(ctx, deps.cache, itemID)
	if err := deps.publisher.SendItemSearchUpsertE(ctx, itemID); err != nil {
		log.Printf("process-item search upsert event failed item_id=%s err=%v", itemID, err)
	}
	if err := deps.publisher.SendSearchSuggestionArticleUpsertE(ctx, itemID); err != nil {
		log.Printf("process-item search suggestion article upsert failed item_id=%s err=%v", itemID, err)
	}
	if err := deps.publisher.SendSearchSuggestionSourceUpsertE(ctx, data.SourceID); err != nil {
		log.Printf("process-item search suggestion source upsert failed item_id=%s source_id=%s err=%v", itemID, data.SourceID, err)
	}
	if userIDPtr != nil {
		if err := deps.publisher.SendSearchSuggestionTopicsRefreshE(ctx, *userIDPtr); err != nil {
			log.Printf("process-item search suggestion topics refresh failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
		}
	}
	log.Printf("process-item summarize done item_id=%s topics=%d score=%.3f retries=%d faithfulness=%s", itemID, len(summary.Topics), summary.Score, summaryRetryCount, finalFaithfulness.Verdict)

	return &processSummaryStageResult{
		Summary:    summary,
		Check:      finalFaithfulness,
		RetryCount: summaryRetryCount,
	}, nil
}

func sendPickNotificationIfNeeded(
	ctx context.Context,
	deps processItemDeps,
	itemID string,
	url string,
	userIDPtr *string,
	titleForLLM *string,
	summary *service.SummarizeResponse,
) {
	if deps.oneSignal == nil || !deps.oneSignal.Enabled() || userIDPtr == nil || *userIDPtr == "" {
		return
	}
	rule := &model.NotificationPriorityRule{
		Sensitivity:      "medium",
		DailyCap:         deps.pickMaxPerDay,
		ThemeWeight:      1,
		ImmediateEnabled: true,
		GoalMatchEnabled: true,
	}
	if deps.notificationRepo != nil {
		if next, err := deps.notificationRepo.EnsureDefaults(ctx, *userIDPtr); err == nil && next != nil {
			rule = next
		}
	}
	var matchedGoals []model.ReadingGoal
	if deps.itemViewRepo != nil && deps.readingGoalRepo != nil {
		if detail, err := deps.itemViewRepo.GetDetail(ctx, itemID, *userIDPtr); err == nil && detail != nil {
			if goals, goalErr := deps.readingGoalRepo.ListByUser(ctx, *userIDPtr); goalErr == nil {
				matchedGoals = service.MatchReadingGoals(detail.Item, goals)
			}
		}
	}
	kind := "pick_update"
	if len(matchedGoals) > 0 {
		kind = "goal_match"
	}
	if kind == "pick_update" && summary.Score < deps.pickScoreThreshold {
		return
	}
	if (kind == "pick_update" && !rule.ImmediateEnabled) || (kind == "goal_match" && !rule.GoalMatchEnabled) {
		return
	}
	alreadyNotified, err := deps.pushLogRepo.ExistsByUserKindItem(ctx, *userIDPtr, kind, itemID)
	if err != nil || alreadyNotified {
		if err != nil {
			log.Printf("process-item pick-notify exists failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
		}
		return
	}
	dayJST := timeutil.StartOfDayJST(timeutil.NowJST())
	countToday, err := deps.pushLogRepo.CountByUserKindsDay(ctx, *userIDPtr, []string{"pick_update", "goal_match"}, dayJST)
	if err != nil || countToday >= deps.pickMaxPerDay {
		if err != nil {
			log.Printf("process-item pick-notify count failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
		}
		return
	}
	decision := service.RouteNotificationPriority(service.NotificationPriorityInput{
		ItemScore:           summary.Score,
		GoalMatch:           len(matchedGoals) > 0,
		RecentNotifications: countToday,
		DuplicateDigestRisk: false,
		Sensitivity:         rule.Sensitivity,
		DailyCap:            rule.DailyCap,
		ThemeWeight:         rule.ThemeWeight,
	})
	if decision.Route == "suppress" || (decision.Route != "send_now" && len(matchedGoals) == 0) {
		return
	}
	u, err := deps.userRepo.GetByID(ctx, *userIDPtr)
	if err != nil {
		log.Printf("process-item pick-notify user lookup failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
		return
	}
	title := "Sifto: 注目記事を追加しました"
	itemTitle := strings.TrimSpace(summary.TranslatedTitle)
	if itemTitle == "" {
		itemTitle = strings.TrimSpace(coalescePtrStr(titleForLLM, url))
	}
	message := itemTitle
	if len(matchedGoals) > 0 {
		title = "Sifto: 読書ゴールに一致する新着があります"
		message = fmt.Sprintf("「%s」に一致: %s", matchedGoals[0].Title, itemTitle)
	}
	if len(message) > 120 {
		message = message[:120]
	}
	pushRes, err := deps.oneSignal.SendToExternalID(
		ctx,
		u.Email,
		title,
		message,
		appPageURL("/items/"+itemID),
		map[string]any{
			"type":     kind,
			"item_id":  itemID,
			"item_url": appPageURL("/items/" + itemID),
			"url":      url,
			"score":    summary.Score,
			"reason":   decision.Reason,
		},
	)
	if err != nil {
		log.Printf("process-item pick-notify send failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
		return
	}
	var oneSignalID *string
	recipients := 0
	if pushRes != nil {
		if strings.TrimSpace(pushRes.ID) != "" {
			id := strings.TrimSpace(pushRes.ID)
			oneSignalID = &id
		}
		recipients = pushRes.Recipients
	}
	if err := deps.pushLogRepo.Insert(ctx, repository.PushNotificationLogInput{
		UserID:                  *userIDPtr,
		Kind:                    kind,
		ItemID:                  &itemID,
		DayJST:                  dayJST,
		Title:                   title,
		Message:                 message,
		OneSignalNotificationID: oneSignalID,
		Recipients:              recipients,
	}); err != nil {
		log.Printf("process-item pick-notify log failed item_id=%s user_id=%s err=%v", itemID, *userIDPtr, err)
	}
}

func createEmbeddingIfPossible(
	ctx context.Context,
	deps processItemDeps,
	data processItemEventData,
	itemID string,
	userIDPtr *string,
	userModelSettings *model.UserSettings,
	titleForLLM *string,
	summary *service.SummarizeResponse,
	facts []string,
) {
	userOpenAIKey, err := loadUserAPIKey(ctx, deps.keyProvider, userIDPtr, "openai")
	if err != nil {
		log.Printf("process-item embedding skip item_id=%s reason=%v", itemID, err)
		return
	}
	inputText := buildItemEmbeddingInput(titleForLLM, summary.Summary, summary.Topics, facts)
	embModel := service.OpenAIEmbeddingModel()
	if userModelSettings != nil && userModelSettings.EmbeddingModel != nil && service.IsSupportedOpenAIEmbeddingModel(*userModelSettings.EmbeddingModel) {
		embModel = *userModelSettings.EmbeddingModel
	}
	embResp, err := step.Run(ctx, "create-embedding", func(ctx context.Context) (*service.CreateEmbeddingResponse, error) {
		log.Printf("process-item create-embedding start item_id=%s model=%s", itemID, embModel)
		return deps.openAI.CreateEmbedding(ctx, *userOpenAIKey, embModel, inputText)
	})
	if err != nil {
		recordLLMExecutionFailure(ctx, deps.llmExecutionRepo, "embedding", &embModel, 0, userIDPtr, &data.SourceID, &itemID, nil, nil, err)
		log.Printf("process-item create-embedding failed item_id=%s err=%v", itemID, err)
		return
	}
	if err := deps.itemRepo.UpsertEmbedding(ctx, itemID, embModel, embResp.Embedding); err != nil {
		log.Printf("process-item upsert-embedding failed item_id=%s err=%v", itemID, err)
		return
	}
	recordLLMUsage(ctx, deps.llmUsageRepo, "embedding", embResp.LLM, userIDPtr, &data.SourceID, &itemID, nil, nil)
	recordLLMExecutionSuccess(ctx, deps.llmExecutionRepo, "embedding", embResp.LLM, 0, userIDPtr, &data.SourceID, &itemID, nil, nil)
	log.Printf("process-item create-embedding done item_id=%s dims=%d", itemID, len(embResp.Embedding))
}

func updateItemAfterExtract(
	ctx context.Context,
	itemRepo *repository.ItemInngestRepo,
	itemID string,
	extracted *service.ExtractBodyResponse,
) error {
	var publishedAt *time.Time
	if extracted.PublishedAt != nil {
		t, err := timeutil.ParseToJST(*extracted.PublishedAt)
		if err == nil {
			publishedAt = &t
		}
	}
	return itemRepo.UpdateAfterExtract(ctx, itemID, extracted.Content, extracted.Title, extracted.ImageURL, publishedAt)
}
