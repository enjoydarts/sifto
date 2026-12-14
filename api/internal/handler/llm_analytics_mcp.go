package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type llmUsageOverviewReader interface {
	QueryMCPUsageOverview(context.Context, string, repository.MCPUsageQuery) (repository.MCPUsageOverview, error)
}

var (
	_ llmSpendUsageReader        = (*repository.LLMUsageLogRepo)(nil)
	_ llmUsageOverviewReader     = (*repository.LLMUsageLogRepo)(nil)
	_ llmOperationsReader        = (*repository.LLMUsageLogRepo)(nil)
	_ llmSettingsAnalyticsReader = (*repository.LLMUsageLogRepo)(nil)
)

func addAnalyticsTool[Input, Output any](server *mcp.Server, name, description string, run func(context.Context, string, time.Time, Input) (Output, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *mcp.CallToolRequest, input Input) (*mcp.CallToolResult, Output, error) {
			userID, _ := ctx.Value(middleware.UserIDKey).(string)
			output, err := run(ctx, userID, time.Now(), input)
			return nil, output, err
		})
}

func registerLLMAnalyticsTools(server *mcp.Server, usage llmSpendUsageReader) {
	a := llmAnalytics{usage: usage}
	a.overview, _ = usage.(llmUsageOverviewReader)
	a.operations, _ = usage.(llmOperationsReader)
	a.settings, _ = usage.(llmSettingsAnalyticsReader)
	addAnalyticsTool(server, "get_cost_breakdown", "Read Sifto LLM cost logs by local calendar bucket, provider, model, operation and pricing source, with recorded and reported costs and coverage. Invoice, tax and credit totals require a billing source.", a.costBreakdown)
	addAnalyticsTool(server, "get_token_usage", "Read observed Sifto LLM token counts by calendar bucket, provider, model and operation. Includes coverage, normalized token classes where available, and distinct linked articles.", a.tokenUsage)
	addAnalyticsTool(server, "get_usage_overview", "Read a Sifto operating snapshot for the requested local dates: article processing, LLM calls and tokens, recorded costs and available subscription costs.", a.usageOverview)
	addAnalyticsTool(server, "get_processing_stats", "Read unique Sifto article intake and processing cohorts and recorded request activity. Stage completions use persisted timestamps. Non-article operations remain separate.", a.processingStats)
	addAnalyticsTool(server, "get_subscription_usage", "Read configured subscription terms and Sifto-observed usage. Provider account totals, shared costs, and uncertain allocations are explicitly unavailable.", a.subscriptionUsage)
	addAnalyticsTool(server, "get_model_performance", "Read Sifto model execution statistics from observed attempts, grouped by provider, model and operation where applicable.", a.modelPerformance)
	addAnalyticsTool(server, "get_pipeline_stats", "Read Sifto pipeline activity and LLM spending by the existing operation keys, including article, digest and podcast operations.", a.pipelineStats)
	addAnalyticsTool(server, "compare_periods", "Compare two periods of Sifto LLM usage and processing. Deltas are current minus baseline, with day-normalized totals and null change rates when the baseline is zero.", a.comparePeriods)
	addAnalyticsTool(server, "get_model_change_history", "Read recorded changes to Sifto model and routing settings. Includes changes recorded since audit tracking was enabled.", a.modelHistory)
	addAnalyticsTool(server, "simulate_model_cost", "Estimate an alternative catalog model's usage-based cost from recorded Sifto token volumes. This is a counterfactual estimate using current catalog rates, not a provider invoice or a prediction of token use.", a.simulateCost)
	addAnalyticsTool(server, "get_quality_metrics", "Read persisted automated Sifto quality evaluations, including decision counts and evaluator coverage. These evaluations represent automated judgments.", a.qualityMetrics)
	addAnalyticsTool(server, "get_operation_report", "Compose a structured Sifto operations report from recorded articles, costs, usage, performance, quality, subscriptions, and model changes. Makes no LLM API calls.", a.operationReport)
}

type llmAnalytics struct {
	usage      llmSpendUsageReader
	overview   llmUsageOverviewReader
	operations llmOperationsReader
	settings   llmSettingsAnalyticsReader
}

type llmAnalyticsCoverage struct {
	EarliestUsageAt   *time.Time `json:"earliest_usage_at"`
	LoggedCalls       int64      `json:"logged_calls"`
	UnpricedCalls     int64      `json:"unpriced_calls"`
	TokenCountedCalls int64      `json:"token_counted_calls"`
	TokenCoverage     *float64   `json:"token_coverage"`
	Scope             string     `json:"scope"`
	Limitations       []string   `json:"limitations"`
}

type llmCostBreakdownRow struct {
	llmSpendRow
	CostMethod     string   `json:"cost_method"`
	ShareOfCost    *float64 `json:"share_of_logged_cost"`
	CostPerCallUSD *float64 `json:"logged_cost_per_call_usd"`
	CostPerItemUSD *float64 `json:"logged_cost_per_linked_article_usd"`
}

type llmCostBreakdownResult struct {
	llmSpendMetadata
	Period             llmSpendPeriod        `json:"period"`
	Granularity        string                `json:"granularity"`
	Totals             llmSpendMetrics       `json:"totals"`
	Rows               []llmCostBreakdownRow `json:"rows"`
	Coverage           llmAnalyticsCoverage  `json:"coverage"`
	DistinctItems      int64                 `json:"distinct_linked_articles"`
	ProviderCount      int64                 `json:"provider_count"`
	ModelCount         int64                 `json:"provider_model_count"`
	ActualPaidUSD      *float64              `json:"actual_paid_usd"`
	BilledUSD          *float64              `json:"confirmed_billed_usd"`
	CreditsUSD         *float64              `json:"credits_usd"`
	TaxesUSD           *float64              `json:"taxes_usd"`
	LoggedCostByMethod map[string]int64      `json:"logged_cost_nano_usd_by_method"`
}

func (a llmAnalytics) costBreakdown(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmCostBreakdownResult, error) {
	if input.Granularity == "" {
		input.Granularity = "total"
	}
	detail, err := getLLMSpendDetail(ctx, a.usage, userID, now, input)
	if err != nil {
		return llmCostBreakdownResult{}, err
	}
	query, _, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmCostBreakdownResult{}, err
	}
	overview, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return llmCostBreakdownResult{}, err
	}
	result := llmCostBreakdownResult{
		llmSpendMetadata: detail.llmSpendMetadata,
		Period:           detail.Period, Granularity: detail.Granularity, Totals: detail.Totals,
		Rows: make([]llmCostBreakdownRow, 0, len(detail.Rows)), Coverage: analyticsCoverage(overview),
		DistinctItems: overview.Totals.ItemCount, ProviderCount: overview.ProviderCount, ModelCount: overview.ModelCount,
		LoggedCostByMethod: make(map[string]int64),
	}
	for _, row := range detail.Rows {
		method := recordedCostMethod(row)
		result.LoggedCostByMethod[method] += row.CostNanoUSD
		var costPerItem *float64
		if row.ItemLinkedCalls == row.Calls {
			costPerItem = ratio(row.CostUSD, float64(row.ItemCount))
		}
		result.Rows = append(result.Rows, llmCostBreakdownRow{
			llmSpendRow: row, CostMethod: method,
			ShareOfCost:    ratio(float64(row.CostNanoUSD), float64(detail.Totals.CostNanoUSD)),
			CostPerCallUSD: ratio(row.CostUSD, float64(row.Calls)),
			CostPerItemUSD: costPerItem,
		})
	}
	return result, nil
}

func recordedCostMethod(row llmSpendRow) string {
	switch {
	case row.Calls == row.UnpricedCalls:
		return "unavailable"
	case row.PricingSource == "openrouter_billed" || row.PricingSource == "openrouter_reported":
		return "reported"
	case row.PricingSource == "" || row.PricingSource == "default" || row.PricingSource == "unknown":
		return "estimated"
	case row.Provider == "xiaomi_mimo_token_plan" || strings.HasPrefix(row.PricingSource, "xiaomi_mimo_token_plan_subscription"):
		return "subscription_usage_record"
	default:
		return "calculated"
	}
}

func (a llmAnalytics) readOverview(ctx context.Context, userID string, query repository.MCPUsageQuery) (repository.MCPUsageOverview, error) {
	if a.overview == nil {
		return repository.MCPUsageOverview{}, errors.New("usage coverage is unavailable")
	}
	overview, err := a.overview.QueryMCPUsageOverview(ctx, userID, query)
	if err != nil {
		return repository.MCPUsageOverview{}, llmSpendQueryError(err)
	}
	return overview, nil
}

func analyticsCoverage(overview repository.MCPUsageOverview) llmAnalyticsCoverage {
	return llmAnalyticsCoverage{
		EarliestUsageAt: overview.EarliestUsageAt, LoggedCalls: overview.Totals.Calls,
		UnpricedCalls: overview.Totals.UnpricedCalls, TokenCountedCalls: overview.Totals.TokenCountedCalls,
		TokenCoverage: ratio(float64(overview.Totals.TokenCountedCalls), float64(overview.Totals.Calls)),
		Scope:         "sifto_llm_logs",
		Limitations: []string{
			"Usage comes from recorded Sifto rows; attempts with no usage record are excluded from cost and token totals.",
			"The calls field matches the dashboard's count of usage log rows. Explicit provider request counts may cover only a subset of those rows.",
			"Historical prices are preserved as logged. OpenRouter reported values may already be included in recorded cost.",
			"Earlier zero-valued records without price provenance cannot reliably be separated into free and unmeasured calls.",
			"Invoice totals, credits, taxes, and infrastructure costs are not present in the usage logs.",
		},
	}
}

func ratio(numerator, denominator float64) *float64 {
	if denominator == 0 {
		return nil
	}
	value := numerator / denominator
	return &value
}
