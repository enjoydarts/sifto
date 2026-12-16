package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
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

type evalLabMCPAnalyticsTestProduction struct{}

func (evalLabMCPAnalyticsTestProduction) ListSignals(context.Context, string, time.Time, time.Time) ([]repository.ProductionDailySignal, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListChangePoints(context.Context, string, time.Time, time.Time) ([]repository.ProductionChangePoint, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListEscalationWorkload(context.Context, string, time.Time, time.Time) ([]repository.ProductionWorkloadDay, error) {
	return nil, nil
}
func (evalLabMCPAnalyticsTestProduction) ListArticleTaskCosts(context.Context, string, time.Time, time.Time) ([]repository.ArticleTaskCostDay, error) {
	return nil, nil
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
func (evalLabMCPAnalyticsTestProduction) ListProductionPairs(context.Context, string, time.Time, time.Time) ([]repository.ProductionEvaluatorPairDay, error) {
	return nil, nil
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
	return []evaluationlab.Document{}, nil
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
		Auth: service.NewPromptAdminAuthService([]string{"admin@example.com"}),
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
