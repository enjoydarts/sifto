package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPAnalyticsCalendarRange(t *testing.T) {
	now := time.Date(2026, 3, 12, 1, 30, 0, 0, time.UTC)
	query, period, err := llmSpendQuery(now, "2026-03-08", "2026-03-08", "week", llmSpendFilters{Timezone: "America/New_York", Operation: "summary"})
	if err != nil {
		t.Fatal(err)
	}
	if query.Until.Sub(query.Since) != 23*time.Hour || period.Days != 1 || query.Purpose != "summary" {
		t.Fatalf("unexpected DST query: %+v, %+v", query, period)
	}
	_, rolling, err := llmSpendQuery(now, "", "", "month", llmSpendFilters{})
	if err != nil || rolling.Days != 30 || rolling.StartDate != "2026-02-11" || rolling.EndDate != "2026-03-12" {
		t.Fatalf("unexpected default range: %+v, %v", rolling, err)
	}
	if _, _, err := llmSpendQuery(now, "", "", "hour", llmSpendFilters{}); err == nil {
		t.Fatal("expected unsupported granularity to fail")
	}
	if _, _, err := llmSpendQuery(now, "", "", "day", llmSpendFilters{GroupBy: []string{"operation", "purpose"}}); err == nil {
		t.Fatal("expected equivalent group dimensions to be rejected as duplicates")
	}
}

func TestMCPAnalyticsDefaultComparisonMatchesPartialDay(t *testing.T) {
	now := time.Date(2026, 6, 14, 3, 45, 0, 0, time.UTC)
	reader := &llmSpendMCPTestReader{}
	result, err := compareLLMSpend(context.Background(), reader, "user", now, llmSpendCompareInput{StartDate: "2026-06-01", EndDate: "2026-06-14"})
	if err != nil {
		t.Fatal(err)
	}
	baseline := time.Date(2026, 5, 14, 3, 45, 0, 0, time.UTC)
	if len(reader.comparisonCalls) != 1 || !reader.comparisonCalls[0][1].Until.Equal(baseline) || !result.BaselinePeriod.Until.Equal(baseline) {
		t.Fatalf("baseline should end at the same local time: %+v", result.BaselinePeriod)
	}
}

func TestMCPAnalyticsWithPostgreSQL(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := repository.NewPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	userID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email) VALUES ($1, $2)`, userID, userID+"@example.com"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM llm_usage_logs WHERE user_id = $1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	})
	usage := repository.NewLLMUsageLogRepo(pool)
	if err := usage.Insert(ctx, repository.LLMUsageLogInput{
		UserID: &userID, Provider: "openai", Model: "mcp-integration-model", Purpose: "summary",
		InputTokens: 1000, OutputTokens: 100, PricingSource: "catalog", EstimatedCostUSD: 0.025, RequestCount: 1,
	}); err != nil {
		t.Fatal(err)
	}
	handler := NewLLMSpendMCPHandler(usage)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "sifto-db-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_operation_report", Arguments: map[string]any{"granularity": "total"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		for _, block := range result.Content {
			if message, ok := block.(*mcp.TextContent); ok {
				t.Log(message.Text)
			}
		}
		t.Fatal("the MCP operation report returned an error")
	}
	wire := decodeSpendResult(t, result.StructuredContent)
	overview, ok := wire["overview"].(map[string]any)
	if !ok {
		t.Fatal("the operation report did not contain an overview")
	}
	metrics, ok := overview["usage"].(map[string]any)
	if !ok || metrics["cost_nano_usd"] != float64(25_000_000) || metrics["known_provider_request_count"] != float64(1) {
		t.Fatalf("unexpected operation report usage: %+v", metrics)
	}
}

func TestMCPAnalyticsUnavailableTokensAndFixedPointSimulation(t *testing.T) {
	unknown := observedTokens(repository.MCPUsageRow{Calls: 2})
	if unknown.Input != nil || unknown.Output != nil || unknown.Total != nil || unknown.Reasoning != nil {
		t.Fatalf("unmeasured tokens must remain null: %+v", unknown)
	}
	measured := observedTokens(repository.MCPUsageRow{
		Calls: 1, TokenCountedCalls: 1, NormalizedTokenCalls: 1, InputTokens: 100, PromptTokens: 150,
		UncachedInputTokens: 100, CacheReadInputTokens: 40, CacheCreationInputTokens: 10, OutputTokens: 50,
	})
	if measured.Total == nil || *measured.Total != 200 || measured.Reasoning != nil {
		t.Fatalf("unexpected cache accounting: %+v", measured)
	}
	got, err := estimateCatalogNanoUSD(5_000_000, 2_000_000, &service.LLMModelPricing{InputPerMTokUSD: 0.075, OutputPerMTokUSD: 0.4})
	if err != nil || got != 1_175_000_000 {
		t.Fatalf("simulated cost = %d nano USD, %v", got, err)
	}
}
