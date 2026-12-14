package repository

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLLMUsageLogRepoMCPUsageAggregatesCostsAndTokens(t *testing.T) {
	ctx := context.Background()
	pool := testItemQualityEvaluationRepoDB(t)
	userID := insertMCPUsageTestUser(t, ctx, pool)
	sourceID := insertMCPUsageTestSource(t, ctx, pool, userID)
	itemID := insertMCPUsageTestItem(t, ctx, pool, sourceID)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM llm_usage_logs WHERE user_id = $1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})

	records := []mcpUsageTestRecord{
		{
			key: "first-attempt", provider: "openai", model: "mcp-test-model", purpose: "summary",
			pricingSource: "catalog", itemID: itemID, at: time.Date(2026, 1, 1, 14, 59, 0, 0, time.UTC),
			input: 100, output: 5, cacheCreation: 5, cacheRead: 20, cost: 0.1234567894,
		},
		{
			key: "retry-attempt", provider: "openai", model: "mcp-test-model", purpose: "summary",
			pricingSource: "catalog", itemID: itemID, at: time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC),
			input: 50, output: 4, cacheCreation: 5, cacheRead: 10, cost: 0.0000000006,
		},
		{
			key: "unpriced-attempt", provider: "openai", model: "mcp-test-model", purpose: "summary",
			pricingSource: "catalog_missing", itemID: itemID, at: time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC),
			cost: -1,
		},
		{
			key: "unmeasured-attempt", provider: "openai", model: "mcp-test-model", purpose: "summary",
			pricingSource: "catalog", itemID: itemID, at: time.Date(2026, 1, 2, 16, 0, 0, 0, time.UTC),
		},
		{
			key: "reported-attempt", provider: "openrouter", model: "mcp-test-model", purpose: "summary",
			pricingSource: "openrouter_reported", at: time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC),
			input: 40, output: 3, cost: 0.00000001, reportedCost: 0.00000005,
		},
		{
			key: "known-large-request", provider: "anthropic", model: "mcp-tier-test", purpose: "summary",
			pricingSource: "tier_catalog", at: time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC),
			input: 40, output: 5, cacheCreation: 5, cacheRead: 10, cost: 0.000001, requestCount: 1,
		},
	}
	for _, record := range records {
		insertMCPUsageTestRecord(t, ctx, pool, userID, record)
	}

	repo := NewLLMUsageLogRepo(pool)
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	query := MCPUsageQuery{
		Granularity: "day", Timezone: "Asia/Tokyo", Since: since, Until: until,
		GroupBy: []string{"provider", "model", "purpose"},
	}
	dailyRows, err := repo.QueryMCPUsage(ctx, userID, query)
	if err != nil {
		t.Fatalf("QueryMCPUsage(daily) error = %v", err)
	}
	if len(dailyRows) == 0 || dailyRows[0].Bucket != "2026-01-01" {
		t.Fatalf("daily rows should begin on the JST date before midnight UTC, got %#v", dailyRows)
	}
	if dailyRows[1].Bucket != "2026-01-02" {
		t.Fatalf("15:00 UTC record should be in the next JST day, got %#v", dailyRows)
	}
	assertMCPDailySummaryMatches(t, ctx, repo, userID, since, dailyRows)
	assertMCPMonthlyTotalsMatchDaily(t, ctx, repo, userID, query, dailyRows)

	query.Granularity = "total"
	totalRows, err := repo.QueryMCPUsage(ctx, userID, query)
	if err != nil {
		t.Fatalf("QueryMCPUsage(total) error = %v", err)
	}
	var openAI *MCPUsageRow
	var openRouter *MCPUsageRow
	for index := range totalRows {
		row := &totalRows[index]
		switch row.PricingSource {
		case "catalog":
			openAI = row
		case "openrouter_reported":
			openRouter = row
		case "catalog_missing":
			if row.UnpricedCalls != 1 || row.EstimatedCostNanoUSD != 0 {
				t.Fatalf("unpriced aggregate = %#v", row)
			}
		}
	}
	if openAI == nil || openAI.Calls != 3 || openAI.ItemCount != 1 || openAI.ItemLinkedCalls != 3 {
		t.Fatalf("retry calls and distinct item count = %#v", openAI)
	}
	if openAI.EstimatedCostNanoUSD != 123456790 {
		t.Fatalf("estimated nanodollars = %d, want 123456790", openAI.EstimatedCostNanoUSD)
	}
	if openAI.TokenCountedCalls != 2 || openAI.NormalizedTokenCalls != 2 || openAI.PromptTokens != 150 || openAI.UncachedInputTokens != 110 {
		t.Fatalf("normalized tokens = %#v", openAI)
	}
	if openRouter == nil || openRouter.OpenRouterPricedCalls != 1 || openRouter.OpenRouterCostNanoUSD != 50 {
		t.Fatalf("reported OpenRouter cost = %#v", openRouter)
	}

	tierQuery := query
	tierQuery.GroupBy = nil
	tiers, err := repo.QueryMCPUsageTokenTiers(ctx, userID, tierQuery, 50)
	if err != nil {
		t.Fatalf("QueryMCPUsageTokenTiers() error = %v", err)
	}
	if tiers.WithinThreshold.Calls != 2 || tiers.WithinThreshold.Bucket != "within_threshold" {
		t.Fatalf("within-threshold requests = %#v", tiers.WithinThreshold)
	}
	if tiers.AboveThreshold.Calls != 1 || tiers.AboveThreshold.KnownRequestCount != 1 || tiers.AboveThreshold.RequestCountedRows != 1 {
		t.Fatalf("known above-threshold request = %#v", tiers.AboveThreshold)
	}
	if tiers.Unknown.Calls != 3 || tiers.Unknown.TokenCountedCalls != 1 || tiers.Unknown.KnownRequestCount != 0 {
		t.Fatalf("legacy above-threshold and unmeasured rows should be unknown = %#v", tiers.Unknown)
	}

	overview, err := repo.QueryMCPUsageOverview(ctx, userID, query)
	if err != nil {
		t.Fatalf("QueryMCPUsageOverview() error = %v", err)
	}
	if overview.ProviderCount != 3 || overview.ModelCount != 3 || overview.PricingSourceCount != 4 {
		t.Fatalf("overview distinct counts = %#v", overview)
	}
	if overview.EarliestUsageAt == nil || !overview.EarliestUsageAt.Equal(records[0].at) {
		t.Fatalf("overview earliest historical record = %v, want %v", overview.EarliestUsageAt, records[0].at)
	}

	current := query
	current.Since = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	baseline := query
	baseline.Since = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	baseline.Until = current.Since
	currentRows, baselineRows, err := repo.QueryMCPUsageComparison(ctx, userID, current, baseline)
	if err != nil {
		t.Fatalf("QueryMCPUsageComparison() error = %v", err)
	}
	if len(currentRows) == 0 || len(baselineRows) == 0 {
		t.Fatalf("comparison rows are empty: current=%#v baseline=%#v", currentRows, baselineRows)
	}
}

type mcpUsageGroupKey struct {
	bucket        string
	provider      string
	model         string
	purpose       string
	pricingSource string
}

func assertMCPDailySummaryMatches(t *testing.T, ctx context.Context, repo *LLMUsageLogRepo, userID string, month time.Time, dailyRows []MCPUsageRow) {
	t.Helper()
	existingRows, err := repo.DailySummaryByUserMonth(ctx, userID, month)
	if err != nil {
		t.Fatalf("DailySummaryByUserMonth() error = %v", err)
	}
	type totals struct {
		calls, input, output, cacheCreation, cacheRead int64
		costNano                                       int64
		unpriced                                       int64
	}
	newTotals := make(map[[4]string]totals)
	for _, row := range dailyRows {
		key := [4]string{row.Bucket, row.Provider, row.Purpose, row.PricingSource}
		value := newTotals[key]
		value.calls += row.Calls
		value.input += row.InputTokens
		value.output += row.OutputTokens
		value.cacheCreation += row.CacheCreationInputTokens
		value.cacheRead += row.CacheReadInputTokens
		value.costNano += row.EstimatedCostNanoUSD
		value.unpriced += row.UnpricedCalls
		newTotals[key] = value
	}
	for _, row := range existingRows {
		key := [4]string{row.DateJST, row.Provider, row.Purpose, row.PricingSource}
		value, ok := newTotals[key]
		if !ok || value.calls != int64(row.Calls) || value.input != row.InputTokens || value.output != row.OutputTokens || value.cacheCreation != row.CacheCreationInputTokens || value.cacheRead != row.CacheReadInputTokens {
			t.Fatalf("daily MCP aggregate differs from existing daily summary for %v: existing=%#v MCP=%#v", key, row, value)
		}
		if value.unpriced == 0 && value.costNano != int64(math.Round(row.EstimatedCostUSD*1_000_000_000)) {
			t.Fatalf("daily MCP cost differs from existing summary for %v: existing=%v MCP nano=%d", key, row.EstimatedCostUSD, value.costNano)
		}
	}
}

func assertMCPMonthlyTotalsMatchDaily(t *testing.T, ctx context.Context, repo *LLMUsageLogRepo, userID string, dailyQuery MCPUsageQuery, dailyRows []MCPUsageRow) {
	t.Helper()
	monthlyQuery := dailyQuery
	monthlyQuery.Granularity = "month"
	monthlyRows, err := repo.QueryMCPUsage(ctx, userID, monthlyQuery)
	if err != nil {
		t.Fatalf("QueryMCPUsage(monthly) error = %v", err)
	}
	type totals struct {
		calls, input, output, cacheCreation, cacheRead, costNano, unpriced int64
	}
	dailyTotals := make(map[mcpUsageGroupKey]totals)
	for _, row := range dailyRows {
		key := mcpUsageGroupKey{provider: row.Provider, model: row.Model, purpose: row.Purpose, pricingSource: row.PricingSource}
		value := dailyTotals[key]
		value.calls += row.Calls
		value.input += row.InputTokens
		value.output += row.OutputTokens
		value.cacheCreation += row.CacheCreationInputTokens
		value.cacheRead += row.CacheReadInputTokens
		value.costNano += row.EstimatedCostNanoUSD
		value.unpriced += row.UnpricedCalls
		dailyTotals[key] = value
	}
	for _, row := range monthlyRows {
		key := mcpUsageGroupKey{provider: row.Provider, model: row.Model, purpose: row.Purpose, pricingSource: row.PricingSource}
		value := dailyTotals[key]
		if value.calls != row.Calls || value.input != row.InputTokens || value.output != row.OutputTokens || value.cacheCreation != row.CacheCreationInputTokens || value.cacheRead != row.CacheReadInputTokens || value.costNano != row.EstimatedCostNanoUSD || value.unpriced != row.UnpricedCalls {
			t.Fatalf("monthly MCP aggregate differs from daily totals for %v: monthly=%#v daily=%#v", key, row, value)
		}
	}
}

type mcpUsageTestRecord struct {
	key           string
	provider      string
	model         string
	purpose       string
	pricingSource string
	itemID        string
	at            time.Time
	input         int
	output        int
	cacheCreation int
	cacheRead     int
	cost          float64
	reportedCost  float64
	requestCount  int
}

func insertMCPUsageTestUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	var userID string
	email := fmt.Sprintf("mcp-usage-repo-%d@example.com", time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert MCP usage test user: %v", err)
	}
	return userID
}

func insertMCPUsageTestSource(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID string) string {
	t.Helper()
	var sourceID string
	url := fmt.Sprintf("https://mcp-usage-test-%d.example.com/feed", time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO sources (user_id, url, type) VALUES ($1, $2, 'rss') RETURNING id`, userID, url).Scan(&sourceID); err != nil {
		t.Fatalf("insert MCP usage test source: %v", err)
	}
	return sourceID
}

func insertMCPUsageTestItem(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sourceID string) string {
	t.Helper()
	var itemID string
	url := fmt.Sprintf("https://mcp-usage-test-%d.example.com/item", time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO items (source_id, url) VALUES ($1, $2) RETURNING id`, sourceID, url).Scan(&itemID); err != nil {
		t.Fatalf("insert MCP usage test item: %v", err)
	}
	return itemID
}

func insertMCPUsageTestRecord(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID string, record mcpUsageTestRecord) {
	t.Helper()
	var itemID any
	if record.itemID != "" {
		itemID = record.itemID
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO llm_usage_logs (
			idempotency_key, user_id, item_id, provider, model, purpose, pricing_source,
			input_tokens, output_tokens, cache_creation_input_tokens, cache_read_input_tokens,
			estimated_cost_usd, openrouter_cost_usd, created_at, request_count
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NULLIF($15::integer, 0))`,
		record.key, userID, itemID, record.provider, record.model, record.purpose, record.pricingSource,
		record.input, record.output, record.cacheCreation, record.cacheRead,
		record.cost, nullableMCPTestCost(record.reportedCost), record.at, record.requestCount,
	); err != nil {
		t.Fatalf("insert MCP usage test record %q: %v", record.key, err)
	}
}

func nullableMCPTestCost(value float64) any {
	if value == 0 {
		return nil
	}
	return value
}
