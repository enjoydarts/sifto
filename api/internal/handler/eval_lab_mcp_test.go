package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type evalLabMCPTestStore struct{ user string }

func TestEvalMCPRangeUsesJSTCalendarDay(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 30, 0, 0, time.UTC) // 00:30 on Dec 24 in JST.
	start, end, err := evalMCPRangeAt("2026-12-24", "2026-12-24", now)
	if err != nil {
		t.Fatalf("JST current day should be accepted at 00:30 JST: %v", err)
	}
	if start.Format(time.RFC3339) != "2026-12-24T00:00:00+09:00" || end.Format(time.RFC3339) != "2026-12-24T00:00:00+09:00" {
		t.Fatalf("parsed JST day boundaries = %s / %s", start, end)
	}
	if _, _, err := evalMCPRangeAt("2026-12-25", "2026-12-25", now); err == nil {
		t.Fatal("future JST day must be rejected")
	}
}

type evalLabMCPAnalyticsTestProduction struct{}

func (evalLabMCPAnalyticsTestProduction) ListSignals(context.Context, string, time.Time, time.Time) ([]repository.ProductionDailySignal, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListChangePoints(context.Context, string, time.Time, time.Time) ([]repository.ProductionChangePoint, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListChangePointsByDetectionDate(context.Context, string, time.Time, time.Time) ([]repository.ProductionChangePoint, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListEscalationWorkload(context.Context, string, time.Time, time.Time) ([]repository.ProductionWorkloadDay, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListArticleTaskCosts(context.Context, string, time.Time, time.Time) ([]repository.ArticleTaskCostDay, error) {
	logCount, observedArticles := int64(25), int64(80)
	rate, coverage, p95 := 25.0, 0.8, 90000.0
	return []repository.ArticleTaskCostDay{{
		Scope: "production", PricingDefinitionVersion: "v3.1", CostMonitoringState: "collecting", RegimeEligibleDays: 3, Purpose: "faithfulness_check", Articles: 100, DetailedReviewLogs: &logCount, DetailedReviewLogsPer100: &rate,
		ArticleCompletionObservedArticles: &observedArticles, ArticleCompletionCoverage: &coverage,
		ArticleCompletionP95MS: &p95, ArticleCompletionSource: "item_summaries.summarized_at",
	}}, nil
}
func (evalLabMCPAnalyticsTestProduction) ListArticleTaskCostAlerts(context.Context, string, time.Time, time.Time) ([]repository.ArticleTaskCostAlert, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListArticleTaskCostBaselines(context.Context, string) ([]repository.ArticleTaskCostBaseline, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) CompareInputComposition(context.Context, string, time.Time, time.Time, time.Time, time.Time) (repository.InputCompositionComparison, error) {
	return repository.InputCompositionComparison{}, nil
}
func (evalLabMCPAnalyticsTestProduction) ListProductionPairsAsOf(_ context.Context, _ string, _, _ time.Time, version string, cutoff *time.Time) ([]repository.ProductionEvaluatorPairDay, error) {
	if version == "v3" {
		return []repository.ProductionEvaluatorPairDay{{MetricDefinitionVersion: "v3", PairCoverageDefinition: "legacy_v3_observed_series", AggregationLevel: "legacy", ComparisonStatus: "legacy_definition", LegacyComparisonStatus: "insufficient_data", PlannedPairs: 100, ValidPairs: 50}}, nil
	}
	missingEither := 2
	row := repository.ProductionEvaluatorPairDay{MetricDefinitionVersion: "v3.1", PairCoverageDefinition: "valid_planned_pairs_over_all_planned_pairs", AggregationLevel: "overall", PlannedPairs: 100, ValidPairs: 98, UnassignedPlannedPairs: 2, MissingA: 1, MissingB: 2, MissingBoth: 1, MissingEither: &missingEither}
	if cutoff != nil {
		row.AsOf = *cutoff
	}
	return []repository.ProductionEvaluatorPairDay{row}, nil
}
func (evalLabMCPAnalyticsTestProduction) ListBacktests(context.Context, string, time.Time, time.Time) ([]repository.EvaluationBacktestSummary, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListProductionTransitions(context.Context, string, time.Time, time.Time) ([]repository.EvaluationBaselineTransition, error) {
	return nil, nil
}

func (*evalLabMCPTestStore) Datasets(context.Context, string) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{}, nil
}
func (*evalLabMCPTestStore) GoldenSeries(context.Context, string) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{}, nil
}
func (*evalLabMCPTestStore) RollingVersions(context.Context, string, string) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{{"dataset_version_id": "version", "selected": []any{map[string]any{"article_ref": "private-article"}}, "excluded": []any{map[string]any{"article_ref": "private-article"}}, "population_count": 12, "strata": []any{map[string]any{"key": "unknown", "population": 12}}}}, nil
}
func (*evalLabMCPTestStore) Versions(context.Context, string, string) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{}, nil
}
func (*evalLabMCPTestStore) Runs(context.Context, string, evaluationlab.RunFilter) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{{"id": "run", "status": "completed", "comparison_fingerprint": "fixture", "run_mode": "pinned_daily"}}, nil
}
func (*evalLabMCPTestStore) GoldenRunCaseAudit(context.Context, string, string) (evaluationlab.Document, error) {
	return evaluationlab.Document{"prior_day": map[string]any{"status": "comparable", "case_audit": map[string]any{"counts": map[string]int{"common_valid": 50}, "raw_response": "private"}}}, nil
}

func (s *evalLabMCPTestStore) Alerts(_ context.Context, user string, _ int) ([]evaluationlab.Document, error) {
	s.user = user
	return []evaluationlab.Document{{"alert_type": "pass_rate_step", "source_snapshot": "private"}}, nil
}
func (*evalLabMCPTestStore) Baselines(context.Context, string) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{}, nil
}
func (*evalLabMCPTestStore) Compare(context.Context, string, string, string) (evaluationlab.Document, error) {
	return evaluationlab.Document{"coverage": 1}, nil
}
func (*evalLabMCPTestStore) UpgradeReviews(context.Context, string, int) ([]evaluationlab.Document, error) {
	return []evaluationlab.Document{}, nil
}

type evalLabMCPTestUsers struct{ email string }

func (u evalLabMCPTestUsers) GetByID(context.Context, string) (*model.User, error) {
	return &model.User{Email: u.email}, nil
}

type evalLabMCPJevShadowTestReader struct {
	userID string
	now    time.Time
	report *repository.JevShadowReport
	err    error
}

func (r *evalLabMCPJevShadowTestReader) Report(_ context.Context, userID string, now time.Time) (*repository.JevShadowReport, error) {
	r.userID, r.now = userID, now
	return r.report, r.err
}

func TestRequireEvalLabMCPAdminNeedsAdminAndUser(t *testing.T) {
	for _, test := range []struct {
		name  string
		admin bool
		user  string
		want  bool
	}{
		{name: "authorized", admin: true, user: "user-1", want: true},
		{name: "not admin", user: "user-1"},
		{name: "missing user", admin: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), evalLabAdminContextKey{}, test.admin)
			ctx = context.WithValue(ctx, middleware.UserIDKey, test.user)
			got, err := requireEvalLabMCPAdmin(ctx)
			if test.want && (err != nil || got != test.user) {
				t.Fatalf("expected authorized user %q, got %q and %v", test.user, got, err)
			}
			if !test.want && err == nil {
				t.Fatal("expected access to be denied")
			}
		})
	}
}

type evalLabMCPDetectionDateProduction struct {
	evalLabMCPAnalyticsTestProduction
	userID string
	point  repository.ProductionChangePoint
}

func (p evalLabMCPDetectionDateProduction) ListChangePointsByDetectionDate(_ context.Context, userID string, from, until time.Time) ([]repository.ProductionChangePoint, error) {
	detectionDate := p.point.DetectedAt.In(evalJST).Format(time.DateOnly)
	if userID != p.userID || detectionDate < from.Format(time.DateOnly) || detectionDate > until.Format(time.DateOnly) {
		return nil, nil
	}
	return []repository.ProductionChangePoint{p.point}, nil
}

func TestEvaluationLabMCPDriftAlertsIncludeEarlierChangesOnDetectionDay(t *testing.T) {
	ctx := context.Background()
	userID := "00000000-0000-4000-8000-000000000001"
	production := evalLabMCPDetectionDateProduction{
		userID: userID,
		point: repository.ProductionChangePoint{
			ID: "workload-alert", MetricKey: "review_workload_shift", State: "open",
			SuspectedStartDay: time.Date(2026, 11, 10, 0, 0, 0, 0, evalJST),
			DetectedAt:        time.Date(2026, 11, 11, 18, 0, 0, 0, time.UTC),
		},
	}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: &evalLabMCPTestStore{}, Production: production, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "eval-lab-test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_eval_drift_alerts", Arguments: map[string]any{
		"from": "2026-11-12", "to": "2026-11-12", "alert_type": "review_workload_shift",
	}})
	if err != nil || result.IsError {
		t.Fatalf("call result=%+v, err=%v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var alerts evalLabMCPListResult
	if err := json.Unmarshal(raw, &alerts); err != nil {
		t.Fatal(err)
	}
	if len(alerts.Items) != 1 || alerts.Items[0]["id"] != "workload-alert" || alerts.Items[0]["detection_date_jst"] != "2026-11-12" || alerts.Items[0]["suspected_start_day"] != "2026-11-10" {
		t.Fatalf("wrong alerts for one detection day: %s", raw)
	}
}

func TestSanitizeEvalLabMCPDocumentRemovesPrivateSnapshots(t *testing.T) {
	input := evaluationlab.Document{
		"case_key":        "case-1",
		"source_snapshot": "private source",
		"details":         map[string]any{"score": 0.4, "candidate_snapshot": "private candidate"},
	}
	got := sanitizeEvalLabDocument(input)
	if _, exists := got["source_snapshot"]; exists {
		t.Fatal("source snapshot must not be returned through MCP")
	}
	details := got["details"].(map[string]any)
	if _, exists := details["candidate_snapshot"]; exists || details["score"] != 0.4 {
		t.Fatalf("nested data was not sanitized correctly: %#v", details)
	}
}

func TestEvaluationLabMCPToolsRequireAdminAndScopeResults(t *testing.T) {
	store := &evalLabMCPTestStore{}
	userID := "00000000-0000-4000-8000-000000000001"
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: store, Production: evalLabMCPAnalyticsTestProduction{}, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth:      service.NewPromptAdminAuthService([]string{"admin@example.com"}),
		JevShadow: &evalLabMCPJevShadowTestReader{report: &repository.JevShadowReport{Status: "idle"}},
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), middleware.UserIDKey, userID)
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "eval-lab-test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	defer session.Close()
	tools, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list MCP tools: %v", err)
	}
	want := map[string]bool{
		"get_eval_datasets": true, "get_eval_run_history": true, "get_eval_regression_metrics": true,
		"get_eval_drift_alerts": true, "get_eval_leading_signals": true, "get_eval_escalation_metrics": true,
		"get_eval_change_points": true, "get_eval_criterion_distributions": true, "compare_eval_runs": true,
		"get_eval_upgrade_reviews":  true,
		"get_eval_production_pairs": true, "get_eval_article_task_costs": true, "get_eval_input_composition": true,
		"get_eval_article_task_cost_baselines": true,
		"get_eval_article_task_cost_alerts":    true,
		"get_eval_backtests":                   true,
		"get_eval_baseline_transitions":        true,
		"get_eval_jev_upgrade_shadow":          true,
		"get_eval_golden_series":               true, "get_eval_rolling_versions": true,
	}
	for _, tool := range tools.Tools {
		if !want[tool.Name] {
			continue
		}
		delete(want, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %q is not marked read-only", tool.Name)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing Evaluation Lab MCP tools: %#v", want)
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_drift_alerts", Arguments: map[string]any{}})
	if err != nil || result.IsError {
		t.Fatalf("admin alert read failed: result=%#v err=%v", result, err)
	}
	if store.user != userID {
		t.Fatalf("Store was called for user %q, want authenticated user %q", store.user, userID)
	}
	structured := result.StructuredContent.(map[string]any)
	items := structured["items"].([]any)
	alert := items[0].(map[string]any)
	if _, exists := alert["source_snapshot"]; exists {
		t.Fatal("MCP result exposed a private snapshot")
	}
	rolling, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_rolling_versions", Arguments: map[string]any{}})
	if err != nil || rolling.IsError {
		t.Fatalf("rolling metadata read failed: result=%#v err=%v", rolling, err)
	}
	rollingItems := rolling.StructuredContent.(map[string]any)["items"].([]any)
	rollingRow := rollingItems[0].(map[string]any)
	if _, exists := rollingRow["selected"]; exists {
		t.Fatal("MCP rolling metadata exposed selected article references")
	}
	if _, exists := rollingRow["excluded"]; exists {
		t.Fatal("MCP rolling metadata exposed excluded article references")
	}

	costs, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_article_task_costs", Arguments: map[string]any{}})
	if err != nil || costs.IsError {
		t.Fatalf("article task metrics read failed: result=%#v err=%v", costs, err)
	}
	costItems := costs.StructuredContent.(map[string]any)["items"].([]any)
	costRow := costItems[0].(map[string]any)
	for key, want := range map[string]any{
		"cost_monitoring_state": "collecting", "pricing_definition_version": "v3.1", "regime_eligible_days": json.Number("3"),
		"detailed_review_logs": json.Number("25"), "detailed_review_logs_per_100_articles": json.Number("25"),
		"article_completion_observed_articles": json.Number("80"), "article_completion_coverage": json.Number("0.8"),
		"article_completion_p50_ms": nil, "article_completion_p95_ms": json.Number("90000"),
		"article_completion_source": "item_summaries.summarized_at",
	} {
		if got, ok := costRow[key]; !ok || got != want {
			t.Errorf("%s = %v (%T), want %v (%T)", key, got, got, want, want)
		}
	}
	pairs, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_production_pairs", Arguments: map[string]any{"metric_definition_version": "v3.1", "as_of": "2026-12-18T03:00:00+09:00"}})
	if err != nil || pairs.IsError {
		t.Fatalf("pair history read: %v %v", pairs, err)
	}
	row := pairs.StructuredContent.(map[string]any)["items"].([]any)[0].(map[string]any)
	if row["metric_definition_version"] != "v3.1" || row["aggregation_level"] != "overall" || row["unassigned_planned_pairs"] != json.Number("2") || row["missing_both"] != json.Number("1") || row["missing_either"] != json.Number("2") || row["pair_coverage_definition"] != "valid_planned_pairs_over_all_planned_pairs" {
		t.Fatalf("pair projection: %v", row)
	}
	legacy, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_production_pairs", Arguments: map[string]any{"metric_definition_version": "v3"}})
	if err != nil || legacy.IsError {
		t.Fatalf("legacy pair read: %v %v", legacy, err)
	}
	old := legacy.StructuredContent.(map[string]any)["items"].([]any)[0].(map[string]any)
	if _, ok := old["missing_both"]; ok || old["comparison_status"] != "legacy_definition" || old["pair_coverage_definition"] != "legacy_v3_observed_series" {
		t.Fatalf("legacy evidence misrepresented: %v", old)
	}
	if _, ok := old["missing_either"]; ok {
		t.Fatalf("legacy evidence exposes v3.1 missing-either count: %v", old)
	}
	regression, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_regression_metrics", Arguments: map[string]any{"include_case_audit": true, "limit": 1}})
	if err != nil || regression.IsError {
		t.Fatalf("case audit read: %v %v", regression, err)
	}
	evidence := regression.StructuredContent.(map[string]any)["runs"].([]any)[0].(map[string]any)["golden_case_audit"].(map[string]any)["prior_day"].(map[string]any)["case_audit"].(map[string]any)
	if _, ok := evidence["raw_response"]; ok {
		t.Fatal("private response exposed by case audit")
	}
	if evidence["counts"].(map[string]any)["common_valid"] != json.Number("50") {
		t.Fatalf("case audit invalid: %v", evidence)
	}

}

func TestEvaluationLabMCPJevUpgradeShadowIsReadOnlyScopedAndAggregateOnly(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	reader := &evalLabMCPJevShadowTestReader{report: &repository.JevShadowReport{
		Status: "running", ReferenceModel: "jev-1.14.0", CandidateModel: "jev-1.16.0",
		Totals:    repository.JevShadowTotals{Pairs: 10, Missing: 1, Errors: 2},
		Reversals: map[string]int{"both_pass": 5, "reference_only": 2, "candidate_only": 1, "both_review": 2, "private_recipient": 99},
		Days:      []repository.JevShadowDay{{Date: "2026-12-18", Facts: 6, Faithfulness: 7, Reserved: 13, ValidPairs: 10, Missing: 1, Errors: 2}},
		Criteria: []repository.JevShadowCriterion{
			{Kind: "facts", Name: "source_support", Count: 4, ReferenceScoreMean: .81, CandidateScoreMean: .86, ReferenceConfidenceMean: .72, CandidateConfidenceMean: .77},
			{Kind: "facts", Name: "specificity", Count: 4, ReferenceScoreMean: .7, CandidateScoreMean: .8},
			{Kind: "facts", Name: "api_key", Count: 1},
		},
	}}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: &evalLabMCPTestStore{}, JevShadow: reader, Users: evalLabMCPTestUsers{email: "admin@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), middleware.UserIDKey, userID)
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "jev-shadow-test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	defer session.Close()
	tools, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	found := false
	for _, tool := range tools.Tools {
		if tool.Name == "get_eval_jev_upgrade_shadow" {
			found = true
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Fatal("Jev Shadow MCP tool must be marked read-only")
			}
		}
	}
	if !found {
		t.Fatal("Jev Shadow MCP tool is not registered")
	}

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_jev_upgrade_shadow"})
	if err != nil || result.IsError {
		t.Fatalf("Jev Shadow read failed: result=%#v err=%v", result, err)
	}
	if reader.userID != userID {
		t.Fatalf("reader was scoped to user %q; want authenticated tenant %q", reader.userID, userID)
	}
	if reader.now.IsZero() {
		t.Fatal("reader did not receive an as-of time")
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if got["timezone"] != "Asia/Tokyo" || got["status"] != "running" || got["as_of"] == nil {
		t.Fatalf("missing report time/status metadata: %s", encoded)
	}
	if got["reversal_rate"] != float64(0.3) {
		t.Fatalf("reversal_rate = %v, want 0.3", got["reversal_rate"])
	}
	if _, exists := got["private_recipient"]; exists {
		t.Fatalf("unexpected private field in result: %s", encoded)
	}
	if strings.Contains(string(encoded), "private_recipient") || strings.Contains(string(encoded), "api_key") || strings.Contains(string(encoded), "raw_response") {
		t.Fatalf("sensitive data exposed through Jev Shadow MCP: %s", encoded)
	}
	if len(got["days"].([]any)) != 1 || len(got["criteria"].([]any)) != 2 {
		t.Fatalf("daily/criterion aggregates missing: %s", encoded)
	}
}

func TestEvaluationLabMCPJevUpgradeShadowZeroDenominatorIsNull(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	reader := &evalLabMCPJevShadowTestReader{report: &repository.JevShadowReport{Status: "idle", Totals: repository.JevShadowTotals{}, Reversals: map[string]int{}}}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{Store: &evalLabMCPTestStore{}, JevShadow: reader, Users: evalLabMCPTestUsers{email: "admin@example.com"}, Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"})})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "jev-shadow-zero-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_jev_upgrade_shadow"})
	if err != nil || result.IsError {
		t.Fatalf("Jev Shadow read failed: %v %v", result, err)
	}
	got := result.StructuredContent.(map[string]any)
	if value, exists := got["reversal_rate"]; !exists || value != nil {
		t.Fatalf("zero-denominator reversal_rate = %#v, want explicit null", value)
	}
}

func TestEvaluationLabMCPJevUpgradeShadowRejectsNonAdmin(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	reader := &evalLabMCPJevShadowTestReader{report: &repository.JevShadowReport{Status: "idle"}}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{Store: &evalLabMCPTestStore{}, JevShadow: reader, Users: evalLabMCPTestUsers{email: "reader@example.com"}, Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"})})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "jev-shadow-denied-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_jev_upgrade_shadow"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("non-admin Jev Shadow request was not rejected")
	}
	if reader.userID != "" {
		t.Fatalf("reader was called for non-admin user %q", reader.userID)
	}
}

func TestEvaluationLabMCPJevUpgradeShadowHidesReaderError(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	reader := &evalLabMCPJevShadowTestReader{err: errors.New("provider payload includes api_key=secret-token")}
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{Store: &evalLabMCPTestStore{}, JevShadow: reader, Users: evalLabMCPTestUsers{email: "admin@example.com"}, Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"})})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, userID)))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "jev-shadow-error-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_jev_upgrade_shadow"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("reader error was not surfaced as a tool error")
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret-token") || strings.Contains(string(encoded), "provider payload") {
		t.Fatalf("internal reader error leaked to MCP: %s", encoded)
	}
}

func TestEvaluationLabMCPToolsRejectNonAdmin(t *testing.T) {
	userID := "00000000-0000-4000-8000-000000000001"
	handler := NewLLMSpendMCPHandler(nil, EvalLabMCPDependencies{
		Store: &evalLabMCPTestStore{}, Users: evalLabMCPTestUsers{email: "reader@example.com"},
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
	})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), middleware.UserIDKey, userID)
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	defer endpoint.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "eval-lab-nonadmin-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	defer session.Close()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_regression_metrics", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("call denied tool: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected non-admin request to be rejected")
	}
}

func TestEvalLabMCPAlarmPageLimitsAfterStableMerge(t *testing.T) {
	detected := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	items := []evaluationlab.Document{
		{"id": "late-production", "signal_source": "production", "detected_at": detected.Add(time.Hour)},
		{"id": "b", "signal_source": "golden", "last_detected_at": detected.Format(time.RFC3339)},
		{"id": "a", "signal_source": "golden", "last_detected_at": detected.Format(time.RFC3339)},
		{"id": "early-production", "signal_source": "production", "detected_at": detected.Add(-time.Hour)},
	}
	got := limitedEvalLabMCPAlerts(items, 2, false)
	if len(got.Items) != 2 || !got.Truncated || got.Items[0]["id"] != "late-production" || got.Items[1]["id"] != "a" {
		t.Fatalf("unexpected merge order or truncation: %+v", got)
	}
}

func TestEvalLabMCPRunProjectionAndRegressionStatus(t *testing.T) {
	run := evaluationlab.Document{
		"id": "run", "status": "completed", "baseline_id": "baseline", "comparison_fingerprint": "run-fingerprint",
		"prompt_hash": "prompt-hash", "plan": "private", "prompt": "private", "configuration": "private",
		"aggregate_metrics": map[string]any{"baseline_comparison": map[string]any{"status": "comparable"}},
	}
	projected := projectEvalLabMCPRuns([]evaluationlab.Document{run})[0]
	for _, field := range []string{"plan", "prompt", "configuration"} {
		if _, ok := projected[field]; ok {
			t.Fatalf("private field %q was returned", field)
		}
	}
	if projected["prompt_hash"] != "prompt-hash" {
		t.Fatalf("missing independent hash: %+v", projected)
	}
	wrong := evaluationlab.Document{"id": "baseline", "comparison_fingerprint": "other-fingerprint"}
	right := evaluationlab.Document{"id": "baseline", "comparison_fingerprint": "run-fingerprint"}
	if got := evalLabMCPRegressionStatus(projected, []evaluationlab.Document{wrong}); got != "fingerprint_mismatch" {
		t.Fatalf("wrong baseline fingerprint status = %q", got)
	}
	if got := evalLabMCPRegressionStatus(projected, []evaluationlab.Document{right}); got != "comparable" {
		t.Fatalf("recorded exact match status = %q", got)
	}
	projected["status"] = "partial"
	if got := evalLabMCPRegressionStatus(projected, []evaluationlab.Document{right}); got != "partial" {
		t.Fatalf("partial run status = %q", got)
	}
}
