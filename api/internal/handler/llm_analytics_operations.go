package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
)

type llmOperationsReader interface {
	GetMCPProcessingStats(context.Context, string, repository.MCPOperationsQuery) (repository.MCPProcessingStats, error)
	GetMCPProcessingTimeline(context.Context, string, repository.MCPOperationsQuery) (repository.MCPProcessingTimeline, error)
	GetMCPModelPerformance(context.Context, string, repository.MCPOperationsQuery) ([]repository.MCPModelPerformance, error)
	GetMCPPipelineStats(context.Context, string, repository.MCPOperationsQuery) ([]repository.MCPPipelineStats, error)
	GetMCPQualityMetrics(context.Context, string, repository.MCPOperationsQuery) ([]repository.MCPQualityMetrics, error)
}

type llmSettingsAnalyticsReader interface {
	GetModelChangeHistory(context.Context, string, time.Time, time.Time, int) ([]repository.ModelChangeHistoryEntry, error)
	GetSubscriptionUsage(context.Context, string, time.Time, time.Time) ([]repository.SubscriptionUsageEntry, error)
}

type llmOperationalContext struct {
	llmSpendMetadata
	Period      llmSpendPeriod `json:"period"`
	Limitations []string       `json:"limitations"`
}

type llmProcessingResult struct {
	llmOperationalContext
	Articles                 repository.MCPProcessingStats    `json:"articles"`
	Timeline                 repository.MCPProcessingTimeline `json:"article_timeline"`
	ArticleLLM               llmSpendMetrics                  `json:"article_linked_llm"`
	NonArticleLLM            llmSpendMetrics                  `json:"non_article_llm"`
	LLMCallsPerLinkedArticle *float64                         `json:"llm_calls_per_linked_article"`
	CostPerLinkedArticleUSD  *float64                         `json:"logged_cost_per_linked_article_usd"`
	DuplicateArticles        *int64                           `json:"duplicate_articles"`
	SkippedArticles          *int64                           `json:"skipped_articles"`
}

type llmPerformanceResult struct {
	llmOperationalContext
	Rows []llmPerformanceRow `json:"rows"`
}

type llmPerformanceRow struct {
	repository.MCPModelPerformance
	Usage             *llmSpendMetrics `json:"logged_usage"`
	MeanInputTokens   *float64         `json:"mean_recorded_input_tokens"`
	MeanOutputTokens  *float64         `json:"mean_output_tokens"`
	MeanLoggedCallUSD *float64         `json:"mean_logged_cost_per_call_usd"`
}

type llmPipelineResult struct {
	llmOperationalContext
	Executions []repository.MCPPipelineStats `json:"execution_statistics"`
	Usage      []llmCostBreakdownRow         `json:"usage_by_pricing_source"`
}

type llmQualityResult struct {
	llmOperationalContext
	Rows []repository.MCPQualityMetrics `json:"rows"`
}

type llmModelHistoryInput struct {
	llmSpendDetailInput
	Limit       int `json:"limit,omitempty" jsonschema:"Maximum entries, between 1 and 500. Defaults to 100."`
	ContextDays int `json:"context_days,omitempty" jsonschema:"Optional days before and after each change to compare model usage and performance. 1 to 30 days, maximum 10 changes."`
}

type llmModelHistoryResult struct {
	llmOperationalContext
	Entries []llmModelChangeEntry `json:"entries"`
	HasMore bool                  `json:"may_have_more"`
	Limit   int                   `json:"limit"`
}

type llmModelChangeEntry struct {
	repository.ModelChangeHistoryEntry
	Purpose          string                `json:"purpose,omitempty"`
	PreviousProvider string                `json:"previous_catalog_provider,omitempty"`
	NextProvider     string                `json:"next_catalog_provider,omitempty"`
	Before           *llmModelChangePeriod `json:"before,omitempty"`
	After            *llmModelChangePeriod `json:"after,omitempty"`
}

type llmModelChangePeriod struct {
	Since                time.Time        `json:"since"`
	Until                time.Time        `json:"until_exclusive"`
	Usage                *llmSpendMetrics `json:"usage"`
	Attempts             int64            `json:"execution_attempts"`
	SuccessRate          *float64         `json:"success_rate"`
	WorkerElapsedSamples int64            `json:"worker_elapsed_samples"`
	MeanWorkerElapsedMS  *float64         `json:"mean_worker_elapsed_ms"`
}

type llmSubscriptionResult struct {
	llmOperationalContext
	Plans                  []repository.SubscriptionUsageEntry `json:"configured_plans"`
	KnownTokenPlanUsage    *llmSpendMetrics                    `json:"observed_mimo_token_plan_usage"`
	ProviderAccountBalance *int64                              `json:"provider_account_remaining_tokens"`
	ActualSpendUSD         *float64                            `json:"actual_paid_usd"`
}

type llmUsageOverviewResult struct {
	llmOperationalContext
	Coverage                      llmAnalyticsCoverage          `json:"coverage"`
	Articles                      repository.MCPProcessingStats `json:"articles"`
	Usage                         llmSpendMetrics               `json:"usage"`
	Tokens                        llmObservedTokens             `json:"tokens"`
	ProviderCount                 int64                         `json:"provider_count"`
	ModelCount                    int64                         `json:"provider_model_count"`
	ArticlesProcessedPerDay       *float64                      `json:"articles_summarized_per_day"`
	LoggedCostPerDayUSD           *float64                      `json:"logged_cost_per_day_usd"`
	MonthlyRunRateUSD             *float64                      `json:"logged_30_day_run_rate_usd"`
	LoggedCostPerLinkedArticleUSD *float64                      `json:"logged_cost_per_linked_article_usd"`
	ActualSpendUSD                *float64                      `json:"actual_paid_usd"`
	Subscriptions                 llmSubscriptionResult         `json:"subscriptions"`
}

func operationQuery(query repository.MCPUsageQuery) repository.MCPOperationsQuery {
	return repository.MCPOperationsQuery{Since: query.Since, Until: query.Until, Provider: query.Provider, Model: query.Model, Purpose: query.Purpose, Timezone: query.Timezone, Granularity: query.Granularity}
}

func operationContext(now time.Time, query repository.MCPUsageQuery, period llmSpendPeriod, limitations ...string) llmOperationalContext {
	return llmOperationalContext{llmSpendMetadata: newLLMSpendMetadata(now, query), Period: period, Limitations: limitations}
}

func readOperationData[T any](data T, err error) (T, error) {
	if err != nil {
		return data, errors.New("could not load recorded Sifto operations data")
	}
	return data, nil
}

func (a llmAnalytics) processingStats(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmProcessingResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmProcessingResult{}, err
	}
	if a.operations == nil {
		return llmProcessingResult{}, errors.New("article operations data is unavailable")
	}
	articles, err := readOperationData(a.operations.GetMCPProcessingStats(ctx, userID, operationQuery(query)))
	if err != nil {
		return llmProcessingResult{}, err
	}
	timelineQuery := operationQuery(query)
	if input.Granularity != "" && input.Granularity != "total" {
		timelineQuery.Granularity = input.Granularity
	} else {
		timelineQuery.Granularity = "day"
	}
	timeline, err := readOperationData(a.operations.GetMCPProcessingTimeline(ctx, userID, timelineQuery))
	if err != nil {
		return llmProcessingResult{}, err
	}
	if input.Granularity == "total" {
		timeline.Buckets = []repository.MCPProcessingTimelineBucket{{
			Bucket: "total", ArticlesCreated: articles.ArticlesCreated, RSSArticlesCreated: articles.RSSArticlesCreated,
			ArticlesFetched: articles.ArticlesFetched, ArticlesFactsReady: articles.ArticlesFactsReady, ArticlesSummarized: articles.ArticlesSummarized,
		}}
	}
	query.ArticleScope = "linked"
	linked, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return llmProcessingResult{}, err
	}
	query.ArticleScope = "unlinked"
	unlinked, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return llmProcessingResult{}, err
	}
	articleMetrics := metricsForLLMSpendRow(linked.Totals)
	return llmProcessingResult{
		llmOperationalContext: operationContext(now, query, period,
			"Each lifecycle count uses the timestamp of that stage and counts each persisted article once. Status counts describe the current state of articles created in the period.",
			"Article lifecycle counts cover the whole user account. Provider, model and operation filters apply to request statistics only.",
			"Unlinked calls include non-article work and any historical logs without an article link. Dropped duplicates and skipped intake are not recorded."),
		Articles: articles, Timeline: timeline, ArticleLLM: articleMetrics, NonArticleLLM: metricsForLLMSpendRow(unlinked.Totals),
		LLMCallsPerLinkedArticle: ratio(float64(articleMetrics.Calls), float64(linked.Totals.ItemCount)),
		CostPerLinkedArticleUSD:  ratio(articleMetrics.CostUSD, float64(linked.Totals.ItemCount)),
	}, nil
}

func (a llmAnalytics) modelPerformance(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmPerformanceResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmPerformanceResult{}, err
	}
	if a.operations == nil {
		return llmPerformanceResult{}, errors.New("model execution data is unavailable")
	}
	rows, err := readOperationData(a.operations.GetMCPModelPerformance(ctx, userID, operationQuery(query)))
	if err != nil {
		return llmPerformanceResult{}, err
	}
	query.GroupBy = []string{"provider", "model", "purpose"}
	usageRows, err := a.usage.QueryMCPUsage(ctx, userID, query)
	if err != nil {
		return llmPerformanceResult{}, llmSpendQueryError(err)
	}
	usageByModel := make(map[llmSpendDimensions]llmSpendMetrics)
	for _, row := range usageRows {
		key := dimensionsForLLMSpendRow(row)
		usageByModel[key] = usageByModel[key].plus(metricsForLLMSpendRow(row))
	}
	resultRows := make([]llmPerformanceRow, 0, len(rows))
	for _, row := range rows {
		result := llmPerformanceRow{MCPModelPerformance: row}
		key := llmSpendDimensions{Provider: row.Provider, Model: row.Model, Purpose: row.Purpose}
		if usage, ok := usageByModel[key]; ok {
			result.Usage = &usage
			result.MeanInputTokens = ratio(float64(usage.InputTokens), float64(usage.TokenCountedCalls))
			result.MeanOutputTokens = ratio(float64(usage.OutputTokens), float64(usage.TokenCountedCalls))
			result.MeanLoggedCallUSD = ratio(usage.CostUSD, float64(usage.Calls))
		}
		resultRows = append(resultRows, result)
	}
	return llmPerformanceResult{
		llmOperationalContext: operationContext(now, query, period,
			"Rates use instrumented execution attempts as the denominator. Coverage can differ from usage logs.",
			"A retry is a recorded noninitial attempt. Worker round-trip observations cover instrumented successful facts and summary calls only. Fallback rates use successes with known orchestrator fallback status."),
		Rows: resultRows,
	}, nil
}

func (a llmAnalytics) pipelineStats(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmPipelineResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmPipelineResult{}, err
	}
	if a.operations == nil {
		return llmPipelineResult{}, errors.New("pipeline execution data is unavailable")
	}
	executions, err := readOperationData(a.operations.GetMCPPipelineStats(ctx, userID, operationQuery(query)))
	if err != nil {
		return llmPipelineResult{}, err
	}
	if input.Granularity == "" {
		input.Granularity = "total"
	}
	input.GroupBy = []string{"purpose", "provider", "model"}
	cost, err := a.costBreakdown(ctx, userID, now, input)
	return llmPipelineResult{
		llmOperationalContext: operationContext(now, query, period,
			"Execution and usage logs are independent signals; a recorded attempt can have no usage row.",
			"Worker elapsed and orchestrator fallback rates use only measured successful facts and summary calls."),
		Executions: executions, Usage: cost.Rows,
	}, err
}

func (a llmAnalytics) qualityMetrics(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmQualityResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmQualityResult{}, err
	}
	if a.operations == nil {
		return llmQualityResult{}, errors.New("quality evaluation data is unavailable")
	}
	rows, err := readOperationData(a.operations.GetMCPQualityMetrics(ctx, userID, operationQuery(query)))
	return llmQualityResult{
		llmOperationalContext: operationContext(now, query, period,
			"This data covers automated quality evaluations and evaluation errors. It does not measure independent human-verified accuracy.",
			"An empty array means no quality evaluations were recorded for the requested filters and dates."), Rows: rows,
	}, err
}

func (a llmAnalytics) modelHistory(ctx context.Context, userID string, now time.Time, input llmModelHistoryInput) (llmModelHistoryResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmModelHistoryResult{}, err
	}
	if a.settings == nil {
		return llmModelHistoryResult{}, errors.New("model change history is unavailable")
	}
	limit := input.Limit
	if limit == 0 {
		limit = 100
		if input.ContextDays > 0 {
			limit = 10
		}
	}
	if limit < 1 || limit > 500 {
		return llmModelHistoryResult{}, errors.New("limit must be between 1 and 500")
	}
	if input.ContextDays < 0 || input.ContextDays > 30 || (input.ContextDays > 0 && limit > 10) {
		return llmModelHistoryResult{}, errors.New("context_days must be between 0 and 30 and context allows at most 10 changes")
	}
	if query.Provider != "" || query.Model != "" || query.Purpose != "" {
		return llmModelHistoryResult{}, errors.New("model history accepts date and timezone filters")
	}
	entries, err := readOperationData(a.settings.GetModelChangeHistory(ctx, userID, query.Since, query.Until, limit))
	if err != nil {
		return llmModelHistoryResult{}, err
	}
	changes := make([]llmModelChangeEntry, 0, len(entries))
	for _, entry := range entries {
		change := llmModelChangeEntry{ModelChangeHistoryEntry: entry, Purpose: modelChangePurpose(entry.SettingKey)}
		if change.Purpose != "" {
			change.PreviousProvider, change.NextProvider = modelChangeCatalogProvider(entry.OldModel), modelChangeCatalogProvider(entry.NewModel)
		}
		if input.ContextDays != 0 && change.Purpose != "" {
			loc, _ := time.LoadLocation(query.Timezone)
			changedAt := entry.ChangedAt.In(loc)
			before, after := changedAt.AddDate(0, 0, -input.ContextDays), changedAt.AddDate(0, 0, input.ContextDays)
			if now.Before(after) {
				after = now
			}
			change.Before, err = a.modelChangePeriod(ctx, userID, query, before, changedAt, entry.OldModel, change.Purpose)
			if err != nil {
				return llmModelHistoryResult{}, err
			}
			change.After, err = a.modelChangePeriod(ctx, userID, query, changedAt, after, entry.NewModel, change.Purpose)
			if err != nil {
				return llmModelHistoryResult{}, err
			}
		}
		changes = append(changes, change)
	}
	return llmModelHistoryResult{
		llmOperationalContext: operationContext(now, query, period,
			"The log starts when the database migration is installed. Only explicit allowlisted model settings are recorded.",
			"Context compares exact model and operation cohorts. Other concurrent changes, routing, and workload mix can affect the difference. Catalog provider labels are current."),
		Entries: changes, HasMore: len(entries) == limit, Limit: limit,
	}, nil
}

func modelChangePurpose(setting string) string {
	for _, suffix := range []string{"_fallback_model", "_secondary_model", "_model"} {
		if purpose, ok := strings.CutSuffix(setting, suffix); ok {
			switch purpose {
			case "navigator":
				return "item_navigator"
			case "digest_cluster":
				return "digest_cluster_draft"
			default:
				return purpose
			}
		}
	}
	return ""
}

func modelChangeCatalogProvider(model *string) string {
	if model != nil {
		if entry := service.CatalogModelByID(*model); entry != nil {
			return entry.Provider
		}
	}
	return ""
}

func (a llmAnalytics) modelChangePeriod(ctx context.Context, userID string, query repository.MCPUsageQuery, since, until time.Time, model *string, purpose string) (*llmModelChangePeriod, error) {
	if model == nil || *model == "" || !until.After(since) {
		return nil, nil
	}
	if a.operations == nil {
		return nil, errors.New("model execution data is unavailable")
	}
	query.Model, query.Purpose, query.Since, query.Until = *model, purpose, since, until
	usage, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return nil, err
	}
	rows, err := readOperationData(a.operations.GetMCPModelPerformance(ctx, userID, operationQuery(query)))
	if err != nil {
		return nil, err
	}
	result := llmModelChangePeriod{Since: since, Until: until}
	if usage.Totals.Calls > 0 {
		metrics := metricsForLLMSpendRow(usage.Totals)
		result.Usage = &metrics
	}
	var successes int64
	var elapsedTotal float64
	for _, row := range rows {
		result.Attempts += row.Attempts
		successes += row.Successes
		if row.AvgWorkerElapsedMS != nil {
			result.WorkerElapsedSamples += row.WorkerElapsedSamples
			elapsedTotal += *row.AvgWorkerElapsedMS * float64(row.WorkerElapsedSamples)
		}
	}
	result.SuccessRate = ratio(float64(successes), float64(result.Attempts))
	result.MeanWorkerElapsedMS = ratio(elapsedTotal, float64(result.WorkerElapsedSamples))
	return &result, nil
}

func (a llmAnalytics) subscriptionUsage(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmSubscriptionResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmSubscriptionResult{}, err
	}
	if a.settings == nil {
		return llmSubscriptionResult{}, errors.New("subscription terms are unavailable")
	}
	plans, err := readOperationData(a.settings.GetSubscriptionUsage(ctx, userID, query.Since, query.Until))
	if err != nil {
		return llmSubscriptionResult{}, err
	}
	result := llmSubscriptionResult{
		llmOperationalContext: operationContext(now, query, period,
			"Configured fees are contract terms, not verified payments. Plan fees, open-market equivalents, and logged API costs are not added together.",
			"Observed provider activity does not establish account-wide consumption or a proportional share of a contract used outside Sifto."),
		Plans: make([]repository.SubscriptionUsageEntry, 0, len(plans)),
	}
	for _, plan := range plans {
		if query.Provider == "" || query.Provider == plan.Provider {
			result.Plans = append(result.Plans, plan)
		}
	}
	if query.Provider == "" || query.Provider == "xiaomi_mimo_token_plan" {
		query.Provider = "xiaomi_mimo_token_plan"
		observed, err := a.readOverview(ctx, userID, query)
		if err != nil {
			return llmSubscriptionResult{}, err
		}
		if observed.Totals.Calls != 0 {
			metrics := metricsForLLMSpendRow(observed.Totals)
			result.KnownTokenPlanUsage = &metrics
		}
	}
	return result, nil
}

func (a llmAnalytics) usageOverview(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmUsageOverviewResult, error) {
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmUsageOverviewResult{}, err
	}
	usage, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return llmUsageOverviewResult{}, err
	}
	processing, err := a.processingStats(ctx, userID, now, input)
	if err != nil {
		return llmUsageOverviewResult{}, err
	}
	subscriptions, err := a.subscriptionUsage(ctx, userID, now, input)
	if err != nil {
		return llmUsageOverviewResult{}, err
	}
	metrics := metricsForLLMSpendRow(usage.Totals)
	return llmUsageOverviewResult{
		llmOperationalContext: operationContext(now, query, period, "The cost scope is Sifto LLM usage. Configured subscriptions are listed separately. Infrastructure costs and actual invoices are unavailable."),
		Coverage:              analyticsCoverage(usage), Articles: processing.Articles, Usage: metrics, Tokens: observedTokens(usage.Totals),
		ProviderCount: usage.ProviderCount, ModelCount: usage.ModelCount,
		ArticlesProcessedPerDay: ratio(float64(processing.Articles.ArticlesSummarized), float64(period.Days)),
		LoggedCostPerDayUSD:     ratio(metrics.CostUSD, float64(period.Days)), MonthlyRunRateUSD: ratio(metrics.CostUSD*30, float64(period.Days)),
		LoggedCostPerLinkedArticleUSD: processing.CostPerLinkedArticleUSD, Subscriptions: subscriptions,
	}, nil
}
