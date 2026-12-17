package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type llmSpendUsageReader interface {
	QueryMCPUsage(context.Context, string, repository.MCPUsageQuery) ([]repository.MCPUsageRow, error)
	QueryMCPUsageComparison(context.Context, string, repository.MCPUsageQuery, repository.MCPUsageQuery) ([]repository.MCPUsageRow, []repository.MCPUsageRow, error)
}

type llmSpendFilters struct {
	ExecutionScope string   `json:"execution_scope,omitempty" jsonschema:"Optional execution scope: production or evaluation_lab. Omit for total spend."`
	Timezone       string   `json:"timezone,omitempty" jsonschema:"IANA time zone such as Asia/Tokyo or America/New_York. Defaults to Asia/Tokyo."`
	Provider       string   `json:"provider,omitempty" jsonschema:"Optional exact provider filter."`
	Model          string   `json:"model,omitempty" jsonschema:"Optional exact recorded model filter."`
	Purpose        string   `json:"purpose,omitempty" jsonschema:"Optional exact Sifto purpose filter."`
	Operation      string   `json:"operation,omitempty" jsonschema:"Alias for purpose. Accepts a recorded Sifto operation key."`
	GroupBy        []string `json:"group_by,omitempty" jsonschema:"Dimensions: provider, model, purpose (operation). Omit for all three, or use [] for totals across dimensions."`
}

type llmSpendDetailInput struct {
	llmSpendFilters
	StartDate   string `json:"start_date,omitempty" jsonschema:"Inclusive local start date (YYYY-MM-DD). Omit both dates for the latest 30 dates including today."`
	EndDate     string `json:"end_date,omitempty" jsonschema:"Inclusive local end date (YYYY-MM-DD)."`
	Granularity string `json:"granularity,omitempty" jsonschema:"day, week (Monday start), month, or total. Defaults to day."`
}

type llmSpendCompareInput struct {
	llmSpendFilters
	StartDate         string `json:"start_date,omitempty" jsonschema:"Inclusive local start date (YYYY-MM-DD). Omit both dates for the latest 30 dates including today."`
	EndDate           string `json:"end_date,omitempty" jsonschema:"Inclusive local end date (YYYY-MM-DD)."`
	BaselineStartDate string `json:"baseline_start_date,omitempty" jsonschema:"Inclusive local comparison start date. Omit both baseline dates for the previous comparable period."`
	BaselineEndDate   string `json:"baseline_end_date,omitempty" jsonschema:"Inclusive local comparison end date (YYYY-MM-DD)."`
}

type llmSpendPeriod struct {
	StartDate string    `json:"start_date"`
	EndDate   string    `json:"end_date"`
	Days      int       `json:"days"`
	Until     time.Time `json:"until_exclusive"`
}

type llmSpendMetadata struct {
	ExecutionScope string    `json:"execution_scope,omitempty"`
	Currency       string    `json:"currency"`
	Timezone       string    `json:"timezone"`
	AsOf           time.Time `json:"as_of"`
	GroupBy        []string  `json:"group_by"`
}

type llmSpendMetrics struct {
	Calls                     int64   `json:"calls"`
	KnownRequestCount         int64   `json:"known_provider_request_count"`
	RequestCountedRows        int64   `json:"rows_with_provider_request_count"`
	TokenCountedCalls         int64   `json:"token_counted_calls"`
	InputTokens               int64   `json:"input_tokens"`
	OutputTokens              int64   `json:"output_tokens"`
	CacheCreationInputTokens  int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens      int64   `json:"cache_read_input_tokens"`
	CostUSD                   float64 `json:"cost_usd" jsonschema:"Sifto recorded usage cost, including provider-reported values where available. Excludes unpriced calls."`
	CostNanoUSD               int64   `json:"cost_nano_usd"`
	UnpricedCalls             int64   `json:"unpriced_calls"`
	OpenRouterReportedCostUSD float64 `json:"openrouter_reported_cost_usd" jsonschema:"Reported OpenRouter subset for reference. May overlap cost_usd, so never add the two."`
	OpenRouterReportedNanoUSD int64   `json:"openrouter_reported_nano_usd"`
	OpenRouterReportedCalls   int64   `json:"openrouter_reported_calls"`
}

type llmSpendDimensions struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Purpose  string `json:"purpose,omitempty"`
}

type llmSpendPricing struct {
	PricingSource string `json:"pricing_source"`
	llmSpendMetrics
}

type llmSpendRow struct {
	Bucket          string `json:"bucket"`
	ItemCount       int64  `json:"distinct_linked_articles"`
	ItemLinkedCalls int64  `json:"article_linked_calls"`
	llmSpendDimensions
	llmSpendPricing
}

type llmSpendDetailResult struct {
	llmSpendMetadata
	Period      llmSpendPeriod  `json:"period"`
	Granularity string          `json:"granularity"`
	Totals      llmSpendMetrics `json:"totals"`
	Rows        []llmSpendRow   `json:"rows"`
}

type llmSpendComparisonRow struct {
	llmSpendDimensions
	PricingSource string          `json:"pricing_source"`
	Current       llmSpendMetrics `json:"current"`
	Baseline      llmSpendMetrics `json:"baseline"`
	Delta         llmSpendMetrics `json:"delta"`
}

type llmSpendCompareResult struct {
	llmSpendMetadata
	Period         llmSpendPeriod          `json:"period"`
	BaselinePeriod llmSpendPeriod          `json:"baseline_period"`
	Current        llmSpendMetrics         `json:"current"`
	Baseline       llmSpendMetrics         `json:"baseline"`
	Delta          llmSpendMetrics         `json:"delta"`
	Rows           []llmSpendComparisonRow `json:"rows"`
}

func NewLLMSpendMCPHandler(usage llmSpendUsageReader, evalLab ...EvalLabMCPDependencies) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "sifto-llm-spend", Version: "1.0.0"}, nil)
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	detail := func(ctx context.Context, _ *mcp.CallToolRequest, input llmSpendDetailInput) (*mcp.CallToolResult, llmSpendDetailResult, error) {
		userID, _ := ctx.Value(middleware.UserIDKey).(string)
		result, err := getLLMSpendDetail(ctx, usage, userID, time.Now(), input)
		return nil, result, err
	}
	mcp.AddTool(server, &mcp.Tool{Name: "get_llm_spend_detail", Description: "Get daily, weekly or monthly Sifto LLM usage costs, calls, tokens, and pricing sources. Empty buckets are omitted.", Annotations: readOnly}, detail)
	mcp.AddTool(server, &mcp.Tool{
		Name: "compare_llm_spend", Description: "Compare Sifto LLM usage across two date ranges in the selected timezone. Delta is current minus baseline. Use group_by to find which providers, models, purposes and pricing sources account for the change.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input llmSpendCompareInput) (*mcp.CallToolResult, llmSpendCompareResult, error) {
		userID, _ := ctx.Value(middleware.UserIDKey).(string)
		result, err := compareLLMSpend(ctx, usage, userID, time.Now(), input)
		return nil, result, err
	})
	registerLLMAnalyticsTools(server, usage)
	var evalLabDeps *EvalLabMCPDependencies
	if len(evalLab) > 0 && evalLab[0].Store != nil {
		evalLabDeps = &evalLab[0]
		registerEvaluationLabMCPTools(server, *evalLabDeps)
		registerEvaluationLabAuditTools(server, *evalLabDeps)
	}
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if middleware.GetUserID(r) == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if evalLabDeps != nil {
			admin := canRunAdminOperation(r, evalLabDeps.Users, evalLabDeps.Auth)
			r = r.WithContext(context.WithValue(r.Context(), evalLabAdminContextKey{}, admin))
		}
		streamable.ServeHTTP(w, r)
	})
}

func getLLMSpendDetail(ctx context.Context, usage llmSpendUsageReader, userID string, now time.Time, input llmSpendDetailInput) (llmSpendDetailResult, error) {
	granularity := input.Granularity
	if granularity == "" {
		granularity = "day"
	}
	if !slices.Contains([]string{"day", "week", "month", "total"}, granularity) {
		return llmSpendDetailResult{}, errors.New("granularity must be day, week, month, or total")
	}
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, granularity, input.llmSpendFilters)
	if err != nil {
		return llmSpendDetailResult{}, err
	}
	rows, err := usage.QueryMCPUsage(ctx, userID, query)
	if err != nil {
		return llmSpendDetailResult{}, llmSpendQueryError(err)
	}
	result := llmSpendDetailResult{
		llmSpendMetadata: newLLMSpendMetadata(now, query),
		Period:           period, Granularity: granularity, Rows: make([]llmSpendRow, 0, len(rows)),
	}
	for _, row := range rows {
		metrics := metricsForLLMSpendRow(row)
		result.Totals = result.Totals.plus(metrics)
		result.Rows = append(result.Rows, llmSpendRow{
			Bucket: row.Bucket, ItemCount: row.ItemCount, ItemLinkedCalls: row.ItemLinkedCalls, llmSpendDimensions: dimensionsForLLMSpendRow(row),
			llmSpendPricing: llmSpendPricing{PricingSource: row.PricingSource, llmSpendMetrics: metrics},
		})
	}
	return result, nil
}

func compareLLMSpend(ctx context.Context, usage llmSpendUsageReader, userID string, now time.Time, input llmSpendCompareInput) (llmSpendCompareResult, error) {
	current, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmSpendCompareResult{}, err
	}
	baselineStart, baselineEnd := input.BaselineStartDate, input.BaselineEndDate
	automaticBaseline := baselineStart == "" && baselineEnd == ""
	if automaticBaseline {
		baselineStart, baselineEnd = defaultLLMSpendBaseline(period)
	}
	baseline, baselinePeriod, err := llmSpendQuery(now, baselineStart, baselineEnd, "total", input.llmSpendFilters)
	if err != nil {
		return llmSpendCompareResult{}, fmt.Errorf("baseline: %w", err)
	}
	if automaticBaseline && current.Until.Equal(now) && period.Days == baselinePeriod.Days {
		location, _ := time.LoadLocation(current.Timezone)
		endLocal, _ := time.ParseInLocation(time.DateOnly, baselineEnd, location)
		hour, minute, second := now.In(location).Clock()
		clipped := time.Date(endLocal.Year(), endLocal.Month(), endLocal.Day(), hour, minute, second, now.Nanosecond(), location)
		if clipped.After(baseline.Since) && clipped.Before(baseline.Until) {
			baseline.Until, baselinePeriod.Until = clipped, clipped.UTC()
		}
	}
	currentRows, baselineRows, err := usage.QueryMCPUsageComparison(ctx, userID, current, baseline)
	if err != nil {
		return llmSpendCompareResult{}, llmSpendQueryError(err)
	}
	result := llmSpendCompareResult{
		llmSpendMetadata: newLLMSpendMetadata(now, current),
		Period:           period, BaselinePeriod: baselinePeriod,
	}
	type dimensionKey struct {
		llmSpendDimensions
		PricingSource string
	}
	groups := make(map[dimensionKey]llmSpendComparisonRow, len(currentRows)+len(baselineRows))
	for _, row := range currentRows {
		key := dimensionKey{dimensionsForLLMSpendRow(row), row.PricingSource}
		metrics := metricsForLLMSpendRow(row)
		groups[key] = llmSpendComparisonRow{llmSpendDimensions: key.llmSpendDimensions, PricingSource: key.PricingSource, Current: metrics}
		result.Current = result.Current.plus(metrics)
	}
	for _, row := range baselineRows {
		key := dimensionKey{dimensionsForLLMSpendRow(row), row.PricingSource}
		group := groups[key]
		group.llmSpendDimensions, group.PricingSource = key.llmSpendDimensions, key.PricingSource
		group.Baseline = metricsForLLMSpendRow(row)
		groups[key] = group
		result.Baseline = result.Baseline.plus(group.Baseline)
	}
	result.Delta = result.Current.minus(result.Baseline)
	result.Rows = make([]llmSpendComparisonRow, 0, len(groups))
	for _, group := range groups {
		group.Delta = group.Current.minus(group.Baseline)
		result.Rows = append(result.Rows, group)
	}
	slices.SortFunc(result.Rows, func(a, b llmSpendComparisonRow) int {
		return compareLLMSpendRows(a, b)
	})
	return result, nil
}

func compareLLMSpendRows(a, b llmSpendComparisonRow) int {
	if a.Delta.CostUSD != b.Delta.CostUSD {
		if a.Delta.CostUSD > b.Delta.CostUSD {
			return -1
		}
		return 1
	}
	return slices.Compare([]string{a.Provider, a.Model, a.Purpose, a.PricingSource}, []string{b.Provider, b.Model, b.Purpose, b.PricingSource})
}

func llmSpendQuery(now time.Time, start, end, granularity string, filters llmSpendFilters) (repository.MCPUsageQuery, llmSpendPeriod, error) {
	if !slices.Contains([]string{"day", "week", "month", "total"}, granularity) {
		return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("granularity must be day, week, month, or total")
	}
	timezone := filters.Timezone
	if timezone == "" {
		timezone = "Asia/Tokyo"
	}
	location, err := time.LoadLocation(timezone)
	if err != nil || timezone == "Local" {
		return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("timezone must be a valid IANA time zone")
	}
	nowLocal := now.In(location)
	today := nowLocal.Format(time.DateOnly)
	if start == "" && end == "" {
		start = nowLocal.AddDate(0, 0, -29).Format(time.DateOnly)
		end = today
	}
	since, startErr := time.ParseInLocation(time.DateOnly, start, location)
	lastDay, endErr := time.ParseInLocation(time.DateOnly, end, location)
	if startErr != nil || endErr != nil || since.Format(time.DateOnly) != start || lastDay.Format(time.DateOnly) != end {
		return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("provide both dates in YYYY-MM-DD format")
	}
	if since.Year() < 1 || lastDay.Before(since) || end > today || !lastDay.Before(since.AddDate(0, 0, 366)) {
		return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("date range must be chronological, at most 366 days, and end no later than today in the specified timezone")
	}
	groupBy := filters.GroupBy
	if groupBy == nil {
		groupBy = []string{"provider", "model", "purpose"}
	}
	groupBy = slices.Clone(groupBy)
	seen := map[string]bool{}
	for index, group := range groupBy {
		if group == "operation" {
			group = "purpose"
			groupBy[index] = group
		}
		if !slices.Contains([]string{"provider", "model", "purpose"}, group) || seen[group] {
			return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("group_by accepts provider, model, and purpose at most once each")
		}
		seen[group] = true
	}
	until := lastDay.AddDate(0, 0, 1)
	if now.Before(until) {
		until = now
	}
	purpose := strings.TrimSpace(filters.Purpose)
	if operation := strings.TrimSpace(filters.Operation); operation != "" {
		if purpose != "" && purpose != operation {
			return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("purpose and operation must match when both are specified")
		}
		purpose = operation
	}
	scope := strings.TrimSpace(filters.ExecutionScope)
	if !slices.Contains([]string{"", "production", "evaluation_lab"}, scope) {
		return repository.MCPUsageQuery{}, llmSpendPeriod{}, errors.New("execution_scope must be production or evaluation_lab")
	}
	firstUTC, _ := time.Parse(time.DateOnly, start)
	lastUTC, _ := time.Parse(time.DateOnly, end)
	return repository.MCPUsageQuery{
		Since: since, Until: until, Granularity: granularity, Timezone: timezone, GroupBy: groupBy,
		Provider: strings.TrimSpace(filters.Provider), Model: strings.TrimSpace(filters.Model), Purpose: purpose, ExecutionScope: scope,
	}, llmSpendPeriod{StartDate: start, EndDate: end, Days: int(lastUTC.Sub(firstUTC)/(24*time.Hour)) + 1, Until: until.UTC()}, nil
}

func defaultLLMSpendBaseline(period llmSpendPeriod) (string, string) {
	start, _ := time.Parse(time.DateOnly, period.StartDate)
	end, _ := time.Parse(time.DateOnly, period.EndDate)
	var previousStart, previousEnd time.Time
	if start.Day() == 1 && start.Month() == end.Month() && start.Year() == end.Year() {
		previousStart = start.AddDate(0, -1, 0)
		previousEnd = previousStart.AddDate(0, 0, end.Day()-1)
		if !previousEnd.Before(start) {
			previousEnd = start.AddDate(0, 0, -1)
		}
	} else {
		days := int(end.Sub(start)/(24*time.Hour)) + 1
		previousStart, previousEnd = start.AddDate(0, 0, -days), start.AddDate(0, 0, -1)
	}
	return previousStart.Format(time.DateOnly), previousEnd.Format(time.DateOnly)
}

func newLLMSpendMetadata(now time.Time, query repository.MCPUsageQuery) llmSpendMetadata {
	return llmSpendMetadata{Currency: "USD", Timezone: query.Timezone, ExecutionScope: query.ExecutionScope, AsOf: now.UTC(), GroupBy: query.GroupBy}
}

func dimensionsForLLMSpendRow(row repository.MCPUsageRow) llmSpendDimensions {
	return llmSpendDimensions{Provider: row.Provider, Model: row.Model, Purpose: row.Purpose}
}

func metricsForLLMSpendRow(row repository.MCPUsageRow) llmSpendMetrics {
	return llmSpendMetrics{
		Calls: row.Calls, TokenCountedCalls: row.TokenCountedCalls, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
		KnownRequestCount: row.KnownRequestCount, RequestCountedRows: row.RequestCountedRows,
		CacheCreationInputTokens: row.CacheCreationInputTokens, CacheReadInputTokens: row.CacheReadInputTokens,
		CostUSD: float64(row.EstimatedCostNanoUSD) / 1e9, CostNanoUSD: row.EstimatedCostNanoUSD, UnpricedCalls: row.UnpricedCalls,
		OpenRouterReportedCostUSD: float64(row.OpenRouterCostNanoUSD) / 1e9, OpenRouterReportedNanoUSD: row.OpenRouterCostNanoUSD, OpenRouterReportedCalls: row.OpenRouterPricedCalls,
	}
}

func (a llmSpendMetrics) plus(b llmSpendMetrics) llmSpendMetrics {
	return llmSpendMetrics{
		Calls: a.Calls + b.Calls, TokenCountedCalls: a.TokenCountedCalls + b.TokenCountedCalls, InputTokens: a.InputTokens + b.InputTokens, OutputTokens: a.OutputTokens + b.OutputTokens,
		KnownRequestCount: a.KnownRequestCount + b.KnownRequestCount, RequestCountedRows: a.RequestCountedRows + b.RequestCountedRows,
		CacheCreationInputTokens: a.CacheCreationInputTokens + b.CacheCreationInputTokens, CacheReadInputTokens: a.CacheReadInputTokens + b.CacheReadInputTokens,
		CostUSD: float64(a.CostNanoUSD+b.CostNanoUSD) / 1e9, CostNanoUSD: a.CostNanoUSD + b.CostNanoUSD, UnpricedCalls: a.UnpricedCalls + b.UnpricedCalls,
		OpenRouterReportedCostUSD: float64(a.OpenRouterReportedNanoUSD+b.OpenRouterReportedNanoUSD) / 1e9, OpenRouterReportedNanoUSD: a.OpenRouterReportedNanoUSD + b.OpenRouterReportedNanoUSD, OpenRouterReportedCalls: a.OpenRouterReportedCalls + b.OpenRouterReportedCalls,
	}
}

func (a llmSpendMetrics) minus(b llmSpendMetrics) llmSpendMetrics {
	return a.plus(llmSpendMetrics{
		Calls: -b.Calls, TokenCountedCalls: -b.TokenCountedCalls, InputTokens: -b.InputTokens, OutputTokens: -b.OutputTokens,
		KnownRequestCount: -b.KnownRequestCount, RequestCountedRows: -b.RequestCountedRows,
		CacheCreationInputTokens: -b.CacheCreationInputTokens, CacheReadInputTokens: -b.CacheReadInputTokens,
		CostNanoUSD: -b.CostNanoUSD, UnpricedCalls: -b.UnpricedCalls,
		OpenRouterReportedNanoUSD: -b.OpenRouterReportedNanoUSD, OpenRouterReportedCalls: -b.OpenRouterReportedCalls,
	})
}

func llmSpendQueryError(err error) error {
	if errors.Is(err, repository.ErrMCPUsageTooManyRows) {
		return errors.New("too many spend rows: narrow the period, add a filter, or use fewer group_by dimensions")
	}
	return errors.New("could not load Sifto LLM spending")
}
