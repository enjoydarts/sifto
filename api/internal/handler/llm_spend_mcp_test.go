package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type llmSpendMCPTestReader struct {
	queryCalls      []repository.MCPUsageQuery
	comparisonCalls [][2]repository.MCPUsageQuery
}

func (r *llmSpendMCPTestReader) QueryMCPUsage(_ context.Context, _ string, query repository.MCPUsageQuery) ([]repository.MCPUsageRow, error) {
	r.queryCalls = append(r.queryCalls, query)
	return []repository.MCPUsageRow{{
		Bucket: "2026-06-01", Provider: "openai", Model: "gpt-test", Purpose: "summary",
		PricingSource: "catalog", Calls: 3, TokenCountedCalls: 3, InputTokens: 120, OutputTokens: 45,
		EstimatedCostUSD: 0.12, EstimatedCostNanoUSD: 120_000_000,
	}}, nil
}

func (r *llmSpendMCPTestReader) QueryMCPUsageComparison(_ context.Context, _ string, current, baseline repository.MCPUsageQuery) ([]repository.MCPUsageRow, []repository.MCPUsageRow, error) {
	r.comparisonCalls = append(r.comparisonCalls, [2]repository.MCPUsageQuery{current, baseline})
	return []repository.MCPUsageRow{{
		Provider: "openai", Model: "gpt-test", Purpose: "summary", PricingSource: "catalog",
		Calls: 3, TokenCountedCalls: 3, InputTokens: 120, OutputTokens: 45, EstimatedCostUSD: 0.12, EstimatedCostNanoUSD: 120_000_000,
	}}, []repository.MCPUsageRow{{
		Provider: "openai", Model: "gpt-test", Purpose: "summary", PricingSource: "catalog",
		Calls: 2, TokenCountedCalls: 2, InputTokens: 80, OutputTokens: 30, EstimatedCostUSD: 0.08, EstimatedCostNanoUSD: 80_000_000,
	}}, nil
}

func (r *llmSpendMCPTestReader) QueryMCPUsageOverview(_ context.Context, _ string, _ repository.MCPUsageQuery) (repository.MCPUsageOverview, error) {
	return repository.MCPUsageOverview{
		Totals: repository.MCPUsageRow{
			Calls: 3, ItemCount: 2, ItemLinkedCalls: 2, TokenCountedCalls: 3, NormalizedTokenCalls: 3,
			InputTokens: 120, PromptTokens: 120, UncachedInputTokens: 100, OutputTokens: 45,
			EstimatedCostUSD: 0.12, EstimatedCostNanoUSD: 120_000_000,
		}, ProviderCount: 1, ModelCount: 1, PricingSourceCount: 1,
	}, nil
}

func (r *llmSpendMCPTestReader) GetMCPProcessingStats(_ context.Context, _ string, query repository.MCPOperationsQuery) (repository.MCPProcessingStats, error) {
	return repository.MCPProcessingStats{PeriodStart: query.Since, PeriodEnd: query.Until, ArticlesCreated: 2, ArticlesSummarized: 1, CreatedStatusCounts: map[string]int64{}}, nil
}

func (r *llmSpendMCPTestReader) GetMCPProcessingTimeline(_ context.Context, _ string, _ repository.MCPOperationsQuery) (repository.MCPProcessingTimeline, error) {
	return repository.MCPProcessingTimeline{RSSSourceCount: 1, EnabledRSSSourceCount: 1, Buckets: []repository.MCPProcessingTimelineBucket{}}, nil
}

func (r *llmSpendMCPTestReader) GetMCPModelPerformance(_ context.Context, _ string, _ repository.MCPOperationsQuery) ([]repository.MCPModelPerformance, error) {
	return []repository.MCPModelPerformance{{Provider: "openai", Model: "gpt-test", Purpose: "summary", Attempts: 3, Successes: 2, Failures: 1, ErrorsByKind: map[string]int64{}, ErrorKindRatesPct: map[string]float64{}}}, nil
}

func (r *llmSpendMCPTestReader) GetMCPPipelineStats(_ context.Context, _ string, _ repository.MCPOperationsQuery) ([]repository.MCPPipelineStats, error) {
	return []repository.MCPPipelineStats{{Purpose: "summary", Attempts: 3, Successes: 2, Failures: 1, ErrorsByKind: map[string]int64{}, ErrorKindRatesPct: map[string]float64{}}}, nil
}

func (r *llmSpendMCPTestReader) GetMCPQualityMetrics(_ context.Context, _ string, _ repository.MCPOperationsQuery) ([]repository.MCPQualityMetrics, error) {
	return []repository.MCPQualityMetrics{{Kind: "facts", Provider: "jev", Model: "jev-test", Evaluations: 1, Accepted: 1}}, nil
}

func (r *llmSpendMCPTestReader) GetModelChangeHistory(_ context.Context, _ string, _, _ time.Time, _ int) ([]repository.ModelChangeHistoryEntry, error) {
	return []repository.ModelChangeHistoryEntry{}, nil
}

func (r *llmSpendMCPTestReader) GetSubscriptionUsage(_ context.Context, _ string, _, _ time.Time) ([]repository.SubscriptionUsageEntry, error) {
	return []repository.SubscriptionUsageEntry{}, nil
}

func TestLLMSpendMCPProtocol(t *testing.T) {
	reader := &llmSpendMCPTestReader{}
	handler := NewLLMSpendMCPHandler(reader)
	userID := "00000000-0000-4000-8000-000000000001"
	withUser := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), middleware.UserIDKey, userID)
		handler.ServeHTTP(w, r.WithContext(ctx))
	})
	server := httptest.NewServer(withUser)
	defer server.Close()

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	gotNames := make(map[string]bool, len(tools.Tools))
	for _, tool := range tools.Tools {
		gotNames[tool.Name] = true
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %q is not annotated read-only", tool.Name)
		}
	}
	for _, name := range []string{"get_llm_spend_detail", "compare_llm_spend"} {
		if !gotNames[name] {
			t.Errorf("expected read-only tool %q in list, got %v", name, gotNames)
		}
	}

	detail, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_llm_spend_detail",
		Arguments: map[string]any{
			"start_date": "2026-06-01", "end_date": "2026-06-01", "granularity": "day",
		},
	})
	if err != nil {
		t.Fatalf("call detail tool: %v", err)
	}
	if detail.IsError {
		t.Fatalf("detail tool returned error: %s", mcpTextContent(detail))
	}
	detailResult := decodeSpendResult(t, detail.StructuredContent)
	if totals := detailResult["totals"].(map[string]any); totals["calls"] != float64(3) || totals["cost_usd"] != 0.12 {
		t.Fatalf("unexpected detail totals: %#v", totals)
	}
	if detailResult["currency"] != "USD" || detailResult["timezone"] != "Asia/Tokyo" {
		t.Fatalf("missing currency/timezone metadata: %#v", detailResult)
	}
	if len(reader.queryCalls) != 1 || reader.queryCalls[0].Since.In(time.FixedZone("JST", 9*60*60)).Format(time.DateOnly) != "2026-06-01" {
		t.Fatalf("detail query did not preserve the requested day: %#v", reader.queryCalls)
	}

	beforeDefault := time.Now()
	defaultDetail, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_llm_spend_detail", Arguments: map[string]any{}})
	if err != nil || defaultDetail.IsError {
		t.Fatalf("call detail tool with default period: result=%#v err=%v", defaultDetail, err)
	}
	if len(reader.queryCalls) != 2 {
		t.Fatalf("expected the default period query, got %d queries", len(reader.queryCalls))
	}
	defaultQuery := reader.queryCalls[1]
	expectedStart := beforeDefault.In(time.FixedZone("JST", 9*60*60)).AddDate(0, 0, -29).Format(time.DateOnly)
	if got := defaultQuery.Since.In(time.FixedZone("JST", 9*60*60)).Format(time.DateOnly); got != expectedStart {
		t.Fatalf("default period should cover 30 calendar days including today, start=%s want=%s", got, expectedStart)
	}

	comparison, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "compare_llm_spend",
		Arguments: map[string]any{"start_date": "2026-06-01", "end_date": "2026-06-14"},
	})
	if err != nil {
		t.Fatalf("call comparison tool: %v", err)
	}
	if comparison.IsError {
		t.Fatalf("comparison tool returned error: %s", mcpTextContent(comparison))
	}
	comparisonResult := decodeSpendResult(t, comparison.StructuredContent)
	current := comparisonResult["current"].(map[string]any)
	baseline := comparisonResult["baseline"].(map[string]any)
	delta := comparisonResult["delta"].(map[string]any)
	if current["calls"] != float64(3) || baseline["calls"] != float64(2) || delta["calls"] != float64(1) {
		t.Fatalf("unexpected comparison totals: current=%#v baseline=%#v delta=%#v", current, baseline, delta)
	}
	if len(reader.comparisonCalls) != 1 {
		t.Fatalf("expected one comparison query, got %d", len(reader.comparisonCalls))
	}
	gotBaseline := reader.comparisonCalls[0][1]
	if gotBaseline.Since.In(time.FixedZone("JST", 9*60*60)).Format(time.DateOnly) != "2026-05-01" || gotBaseline.Until.In(time.FixedZone("JST", 9*60*60)).Format(time.DateOnly) != "2026-05-15" {
		t.Fatalf("default comparison period should be the comparable range in the previous calendar month, got [%s, %s)", gotBaseline.Since, gotBaseline.Until)
	}

	invalid, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_llm_spend_detail",
		Arguments: map[string]any{"start_date": "2026-06-31", "end_date": "2026-06-31"},
	})
	if err != nil {
		t.Fatalf("invalid input call should return an MCP tool result: %v", err)
	}
	if !invalid.IsError {
		t.Fatal("expected invalid date input to be rejected")
	}
	if content := mcpTextContent(invalid); content == "" {
		t.Fatal("invalid input error should include a text explanation")
	}
}

func TestLLMSpendMCPRejectsMissingUser(t *testing.T) {
	handler := NewLLMSpendMCPHandler(&llmSpendMCPTestReader{})
	request := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without a user ID, got %d", recorder.Code)
	}
}

func TestLLMAnalyticsMCPToolsSmoke(t *testing.T) {
	reader := &llmSpendMCPTestReader{}
	endpoint := NewLLMSpendMCPHandler(reader)
	userID := "00000000-0000-4000-8000-000000000001"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), middleware.UserIDKey, userID)
		endpoint.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer server.Close()

	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "analytics-test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list analytics tools: %v", err)
	}
	toolNames := make(map[string]bool, len(tools.Tools))
	for _, tool := range tools.Tools {
		toolNames[tool.Name] = true
	}
	toolCalls := []struct {
		name      string
		arguments map[string]any
	}{
		{name: "get_llm_spend_detail", arguments: map[string]any{}},
		{name: "compare_llm_spend", arguments: map[string]any{"start_date": "2026-06-02", "end_date": "2026-06-15"}},
		{name: "get_cost_breakdown", arguments: map[string]any{}},
		{name: "get_token_usage", arguments: map[string]any{}},
		{name: "get_usage_overview", arguments: map[string]any{}},
		{name: "get_processing_stats", arguments: map[string]any{}},
		{name: "get_subscription_usage", arguments: map[string]any{}},
		{name: "get_model_performance", arguments: map[string]any{}},
		{name: "get_pipeline_stats", arguments: map[string]any{}},
		{name: "compare_periods", arguments: map[string]any{"start_date": "2026-06-02", "end_date": "2026-06-15"}},
		{name: "get_model_change_history", arguments: map[string]any{}},
		{name: "simulate_model_cost", arguments: map[string]any{"target_model": "not-in-catalog"}},
		{name: "get_quality_metrics", arguments: map[string]any{}},
		{name: "get_operation_report", arguments: map[string]any{}},
	}
	for _, call := range toolCalls {
		if !toolNames[call.name] {
			t.Errorf("tool list is missing %q", call.name)
			continue
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: call.name, Arguments: call.arguments})
		if err != nil {
			t.Errorf("call %s: %v", call.name, err)
			continue
		}
		if result.IsError {
			t.Errorf("tool %s returned an MCP error: %s", call.name, mcpTextContent(result))
		}
	}
}

func mcpTextContent(result *mcp.CallToolResult) string {
	var messages []string
	for _, block := range result.Content {
		if textBlock, ok := block.(*mcp.TextContent); ok {
			messages = append(messages, textBlock.Text)
		}
	}
	return strings.Join(messages, "\n")
}

func decodeSpendResult(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var result map[string]any
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	return result
}
