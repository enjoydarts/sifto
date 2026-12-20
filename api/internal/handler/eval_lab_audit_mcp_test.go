package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type evalLabAuditStub struct {
	user        string
	healthErr   error
	deliveryErr error
	delivery    repository.EvalLabAuditDeliveryFilter
	jobs        repository.EvalLabAuditJobFilter
}

func (s *evalLabAuditStub) AuditHealth(_ context.Context, user string, _ repository.EvalLabAuditWindow, includeSeries bool) (repository.EvalLabAuditHealthReport, error) {
	s.user = user
	r := repository.EvalLabAuditHealthReport{Checks: []repository.EvalLabAuditCheck{
		{Key: "detector_readiness", Status: "degraded", ReasonCodes: []string{"baseline_not_ready"}, DetailTool: "get_eval_baseline_transitions"},
	}}
	if includeSeries {
		r.Series = []repository.EvalLabAuditSeries{{}}
	}
	return r, s.healthErr
}

func (s *evalLabAuditStub) AuditDeliveries(_ context.Context, user string, f repository.EvalLabAuditDeliveryFilter) (repository.EvalLabAuditDeliveryReport, error) {
	s.user, s.delivery = user, f
	at := f.Window.From.Add(time.Hour)
	return repository.EvalLabAuditDeliveryReport{
		Entries: []repository.EvalLabAuditDelivery{{ID: "00000000-0000-4000-8000-000000000002", CreatedAt: at, Channel: "email"}},
		Summary: repository.EvalLabAuditDeliverySummary{EmailEnabledAt: &at, FailedCount: 1, Total: 1,
			Channels: []repository.EvalLabAuditDeliveryChannel{{Channel: "email", EnabledAt: &at, Status: "attempts_exhausted", CurrentStatus: "provider_accepted", ExhaustedCount: 1, HistoricalFailureCount: 1, AcceptedSinceFixCount: 1}}},
		Truncated: f.AfterID == "",
	}, s.deliveryErr
}

func TestEvalLabAuditDeliveryHealthUsesCurrentStatus(t *testing.T) {
	user := "00000000-0000-4000-8000-000000000001"
	stub := &evalLabAuditStub{}
	session := openEvalLabAuditSession(t, user, "admin@example.test", stub)
	r, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_lab_health", Arguments: map[string]any{}})
	if err != nil || r.IsError {
		t.Fatalf("health call failed: %+v %v", r, err)
	}
	checks := r.StructuredContent.(map[string]any)["checks"].([]any)
	check := checks[len(checks)-1].(map[string]any)
	if check["key"] != "alert_delivery" || check["status"] != "healthy" {
		t.Fatalf("historical exhausted delivery contaminated current health: %#v", check)
	}
	_ = session.Close()
}

func (s *evalLabAuditStub) AuditJobs(_ context.Context, user string, f repository.EvalLabAuditJobFilter) (repository.EvalLabAuditJobReport, error) {
	s.user, s.jobs = user, f
	return repository.EvalLabAuditJobReport{
		Entries:   []repository.EvalLabAuditJobEntry{{JobName: "queue-evaluation-lab-daily", Status: "unknown", SortAt: f.Window.From}},
		Truncated: f.AfterJobName == "",
	}, nil
}

func openEvalLabAuditSession(t *testing.T, user, email string, stub *evalLabAuditStub) *mcp.ClientSession {
	t.Helper()
	deps := EvalLabMCPDependencies{
		Store: &evalLabMCPTestStore{}, Production: evalLabMCPAnalyticsTestProduction{},
		Users: evalLabMCPTestUsers{email: email}, Auth: service.NewPromptAdminAuthService([]string{"admin@example.test"}),
	}
	if stub != nil {
		deps.Health, deps.Delivery, deps.Jobs = stub, stub, stub
	}
	handler := NewLLMSpendMCPHandler(nil, deps)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserIDKey, user)))
	}))
	t.Cleanup(endpoint.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "eval-lab-audit-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestEvalLabAuditMCPRegistration(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	before := openEvalLabAuditSession(t, user, "admin@example.test", nil)
	after := openEvalLabAuditSession(t, user, "admin@example.test", &evalLabAuditStub{})
	tools := func(session *mcp.ClientSession) map[string]*mcp.Tool {
		out := map[string]*mcp.Tool{}
		for tool, err := range session.Tools(context.Background(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			if out[tool.Name] != nil {
				t.Fatalf("duplicate tool %s", tool.Name)
			}
			out[tool.Name] = tool
		}
		return out
	}
	old, current := tools(before), tools(after)
	if len(old) != 33 || len(current) != 36 {
		t.Fatalf("expected 33 existing and 36 updated tools, got %d and %d", len(old), len(current))
	}
	for name := range old {
		if current[name] == nil {
			t.Errorf("old tool disappeared: %s", name)
		}
	}
	for _, name := range []string{"get_eval_lab_health", "get_eval_alert_delivery_status", "get_eval_lab_job_history"} {
		tool := current[name]
		if tool == nil || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || old[name] != nil {
			t.Fatalf("missing or invalid new read-only tool: %s", name)
		}
		schema := tool.InputSchema.(map[string]any)
		props := schema["properties"].(map[string]any)
		if props["from"] == nil || props["to"] == nil || props["user_id"] != nil || schema["additionalProperties"] != false {
			t.Fatalf("%s has unexpected input schema: %#v", name, schema)
		}
	}
}

func TestEvalLabAuditMCPAuthorizationAndPaging(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	asOf := time.Now().In(evalJST)
	yesterday := asOf.AddDate(0, 0, -1).Format(time.DateOnly)
	stub := &evalLabAuditStub{}
	session := openEvalLabAuditSession(t, user, "admin@example.test", stub)
	nonAdmin := openEvalLabAuditSession(t, user, "reader@example.test", stub)
	for _, name := range []string{"get_eval_lab_health", "get_eval_alert_delivery_status", "get_eval_lab_job_history"} {
		assertAuditToolError(t, nonAdmin, name, map[string]any{}, "not_authorized")
	}
	if stub.user != "" {
		t.Fatal("denied request reached the read repository")
	}
	assertAuditToolError(t, session, "get_eval_lab_health", map[string]any{"from": yesterday}, "invalid_range")
	assertAuditToolError(t, session, "get_eval_alert_delivery_status", map[string]any{"channel": "sms"}, "invalid_filter")
	assertAuditToolError(t, session, "get_eval_lab_job_history", map[string]any{"limit": 101}, "invalid_limit")

	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		r, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || r.IsError {
			t.Fatalf("%s failed: %+v %v", name, r, err)
		}
		return r.StructuredContent.(map[string]any)
	}
	health := call("get_eval_lab_health", map[string]any{"include_series": false})
	if health["status"] != "degraded" || health["series"] != nil || stub.user != user {
		t.Fatalf("health did not return limited tenant-scoped report: %#v", health)
	}
	for _, name := range []string{"get_eval_alert_delivery_status", "get_eval_lab_job_history"} {
		args := map[string]any{"from": yesterday, "to": yesterday, "limit": 1}
		first := call(name, args)
		cursor, ok := first["next_cursor"].(string)
		if !ok || cursor == "" {
			t.Fatalf("missing cursor in %s: %#v", name, first)
		}
		args["cursor"] = cursor + "x"
		assertAuditToolError(t, session, name, args, "invalid_cursor")
		args["cursor"] = cursor
		second := call(name, args)
		if first["as_of"] != second["as_of"] || second["next_cursor"] != nil || second["truncated"] != false {
			t.Fatalf("page changed time or failed to finish: %#v", second)
		}
		filterField, filterValue := "job_name", "queue-evaluation-lab-daily"
		if name == "get_eval_alert_delivery_status" {
			filterField, filterValue = "channel", "push"
			if stub.delivery.AfterID == "" {
				t.Fatal("delivery cursor did not reach repository")
			}
		} else if stub.jobs.AfterJobName != "queue-evaluation-lab-daily" {
			t.Fatal("job cursor did not reach repository")
		}
		args[filterField] = filterValue
		assertAuditToolError(t, session, name, args, "invalid_cursor")
	}
}

func TestEvalLabAuditMCPSourceErrors(t *testing.T) {
	const user = "00000000-0000-4000-8000-000000000001"
	stub := &evalLabAuditStub{deliveryErr: errors.New("sensitive database detail")}
	session := openEvalLabAuditSession(t, user, "admin@example.test", stub)
	assertAuditToolError(t, session, "get_eval_alert_delivery_status", map[string]any{}, "source_unavailable")
	r, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_lab_health", Arguments: map[string]any{}})
	if err != nil || r.IsError {
		t.Fatalf("partial source failure must return health checks: %+v %v", r, err)
	}
	checks := r.StructuredContent.(map[string]any)["checks"].([]any)
	if check := checks[len(checks)-1].(map[string]any); check["key"] != "alert_delivery" || check["status"] != "unknown" {
		t.Fatalf("missing unknown check for unavailable delivery data: %#v", check)
	}
	stub.healthErr = errors.New("sensitive database detail")
	assertAuditToolError(t, session, "get_eval_lab_health", map[string]any{}, "source_unavailable")
	stub.deliveryErr = nil
	r, err = session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_eval_lab_health", Arguments: map[string]any{}})
	if err != nil || r.IsError {
		t.Fatalf("health source failure must keep delivery evidence: %+v %v", r, err)
	}
	checks = r.StructuredContent.(map[string]any)["checks"].([]any)
	if len(checks) != 10 || checks[0].(map[string]any)["status"] != "unknown" {
		t.Fatalf("incorrect partial-source response: %#v", checks)
	}
}

func assertAuditToolError(t *testing.T, session *mcp.ClientSession, name string, args map[string]any, code string) {
	t.Helper()
	r, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || !r.IsError || len(r.Content) == 0 {
		t.Fatalf("%s did not return tool error %s: %+v %v", name, code, r, err)
	}
	body := r.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(body, `"code":"`+code+`"`) || strings.Contains(body, "sensitive database detail") {
		t.Fatalf("unexpected tool error: %s", body)
	}
}

func TestEvalLabAuditDateWindowAndCursor(t *testing.T) {
	now := time.Date(2026, time.December, 1, 0, 5, 0, 0, evalJST)
	w, err := evalLabAuditDateWindow(evalLabAuditDates{}, now)
	if err != nil || w.From.Format(time.DateOnly) != "2026-11-24" || w.Until.Format(time.DateOnly) != "2026-12-01" || auditMeta(w).Period.Provisional {
		t.Fatalf("incorrect full-day window across month boundary: %+v %v", w, err)
	}
	w, err = evalLabAuditDateWindow(evalLabAuditDates{From: "2026-11-01", To: "2026-12-01"}, now)
	if err != nil || !auditMeta(w).Period.Provisional {
		t.Fatalf("today must be explicitly provisional: %+v %v", w, err)
	}
	for _, args := range []evalLabAuditDates{
		{To: "2026-12-01"}, {From: "2026-10-31", To: "2026-12-01"},
		{From: "2026-12-02", To: "2026-12-02"}, {From: "2026-12-01", To: "2026-11-30"},
	} {
		if _, err := evalLabAuditDateWindow(args, now); err == nil {
			t.Errorf("accepted invalid date range %+v", args)
		}
	}
	aead := newEvalLabAuditCursorCipher()
	binding := auditCursorBinding("delivery", "tenant-a")
	c := evalLabAuditCursor{Binding: binding, AsOf: now, At: w.From, ID: "row-key"}
	token := sealAuditCursor(aead, c)
	if _, ok := readAuditCursor(aead, binding, token, now.Add(time.Minute)); !ok {
		t.Fatal("valid cursor rejected")
	}
	if _, ok := readAuditCursor(aead, auditCursorBinding("delivery", "tenant-b"), token, now); ok {
		t.Fatal("accepted cursor for a different tenant")
	}
	if _, ok := readAuditCursor(aead, binding, token, now.Add(time.Hour)); ok {
		t.Fatal("accepted expired cursor")
	}
}
