package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type evalLabAuditOAuthFixture struct{}

func (evalLabAuditOAuthFixture) VerifyOAuthToken(_ context.Context, token, resource string) (*service.ClerkOAuthClaims, error) {
	if resource != "https://audit-fixture.example/mcp" {
		return nil, errors.New("unexpected resource")
	}
	if _, err := uuid.Parse(token); err != nil {
		return nil, err
	}
	return &service.ClerkOAuthClaims{Subject: token, Scope: "llm_usage:read"}, nil
}

type evalLabAuditBearerTransport string

func (b evalLabAuditBearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestEvalLabAuditMCPReadOnlyDatabase(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL must identify a disposable local database")
	}
	ctx := context.Background()
	fixtures, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer fixtures.Close()
	readerConfig := fixtures.Config()
	readerConfig.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	reader, err := pgxpool.NewWithConfig(ctx, readerConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err = reader.Exec(ctx, "UPDATE users SET updated_at=updated_at WHERE false"); err == nil {
		t.Fatal("MCP test pool permitted a write")
	} else if pgErr := (*pgconn.PgError)(nil); !errors.As(err, &pgErr) || pgErr.Code != "25006" {
		t.Fatalf("expected a read-only violation, got %v", err)
	}

	owners := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	alert := uuid.NewString()
	emails := []string{"audit-admin-" + owners[0] + "@example.test", "audit-admin-" + owners[1] + "@example.test", "audit-member-" + owners[2] + "@example.test"}
	defer func() {
		_, _ = fixtures.Exec(ctx, "DELETE FROM users WHERE id=ANY($1::uuid[])", owners)
	}()
	for i, owner := range owners {
		if _, err := fixtures.Exec(ctx, "INSERT INTO users(id,email) VALUES($1,$2)", owner, emails[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := fixtures.Exec(ctx, "INSERT INTO user_identities(user_id,provider,provider_user_id,email) VALUES($1,'clerk',$2,$3)", owner, owner, emails[i]); err != nil {
			t.Fatal(err)
		}
	}
	fixtureDate := time.Now().In(evalJST).AddDate(0, 0, -1)
	fixtureAt := time.Date(fixtureDate.Year(), fixtureDate.Month(), fixtureDate.Day(), 8, 0, 0, 0, evalJST)
	if _, err := fixtures.Exec(ctx, `
		INSERT INTO eval_lab_alert_channel_settings(user_id,email_enabled_at) VALUES($1,$2::timestamptz-interval '1 day');
	`, owners[0], fixtureAt); err != nil {
		t.Fatal(err)
	}
	if _, err := fixtures.Exec(ctx, `
		INSERT INTO eval_lab_alert_deliveries(user_id,scope,alert_id,channel,snapshot,status,attempt_count,created_at,updated_at,failure_code)
		VALUES($1,'article_task_cost',$2,'email','{"nested":{"prompt":"must-never-leave-db"}}','failed',4,$3,$3,'attempts_exhausted')
	`, owners[0], alert, fixtureAt); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var snapshot string
		err := fixtures.QueryRow(ctx, `
		SELECT jsonb_build_object(
			'delivery',(SELECT jsonb_agg(d ORDER BY d.id) FROM eval_lab_alert_deliveries d WHERE d.user_id=ANY($1::uuid[])),
			'channels',(SELECT jsonb_agg(c ORDER BY c.user_id) FROM eval_lab_alert_channel_settings c WHERE c.user_id=ANY($1::uuid[])),
			'runs',(SELECT count(*) FROM eval_runs WHERE user_id=ANY($1::uuid[])),
			'attempts',(SELECT count(*) FROM eval_attempts WHERE user_id=ANY($1::uuid[])),
			'audit',(SELECT count(*) FROM eval_audit WHERE user_id=ANY($1::uuid[])),
			'usage',(SELECT count(*) FROM llm_usage_logs WHERE user_id=ANY($1::uuid[])))::text
		`, owners).Scan(&snapshot)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	before := state()
	h := NewLLMSpendMCPHandler(repository.NewLLMUsageLogRepo(reader), EvalLabMCPDependencies{
		Store: evaluationlab.Store{DB: reader}, Production: repository.NewEvaluationLabProductionRepo(reader),
		Users: repository.NewUserRepo(reader), Auth: service.NewPromptAdminAuthService(emails[:2]),
		Health: repository.NewEvalLabAuditHealthRepo(reader), Delivery: repository.NewEvalLabAlertDeliveryRepo(reader),
		Jobs: repository.NewEvalLabAuditJobRepo(reader),
	})
	endpoint := httptest.NewServer(middleware.MCPAuthMiddleware(repository.NewUserIdentityRepo(reader),
		evalLabAuditOAuthFixture{}, "https://audit-fixture.example/mcp")(h))
	defer endpoint.Close()
	session := func(owner string) *mcp.ClientSession {
		t.Helper()
		c := mcp.NewClient(&mcp.Implementation{Name: "read-only-db-audit-fixture", Version: "1.0.0"}, nil)
		session, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint.URL,
			HTTPClient: &http.Client{Transport: evalLabAuditBearerTransport(owner)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	read := func(s *mcp.ClientSession, name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s failed: %+v %v", name, res, err)
		}
		return res.StructuredContent.(map[string]any)
	}
	admin, foreign, member := session(owners[0]), session(owners[1]), session(owners[2])
	health := read(admin, "get_eval_lab_health", map[string]any{})
	checks, _ := health["checks"].([]any)
	if len(checks) != 10 || health["status"] == "healthy" {
		t.Fatalf("missing evidence must be reflected in nine checks: %#v", health)
	}
	deliveryTool := "get_eval_alert_delivery_status"
	own := read(admin, deliveryTool, map[string]any{"alert_id": alert})
	entries, _ := own["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["failure_code"] != "attempts_exhausted" {
		t.Fatalf("expected only the stored safe delivery state: %#v", own)
	}
	body, _ := json.Marshal(own)
	if strings.Contains(string(body), "must-never-leave-db") || strings.Contains(string(body), "provider_idempotency_key") {
		t.Fatal("unapproved fields leaked through MCP")
	}
	if other := read(foreign, deliveryTool, map[string]any{"alert_id": alert}); len(other["entries"].([]any)) != 0 {
		t.Fatalf("another tenant can see an alert: %#v", other)
	}
	for _, name := range []string{"get_eval_lab_health", deliveryTool, "get_eval_lab_job_history"} {
		assertAuditToolError(t, member, name, map[string]any{}, "not_authorized")
	}
	job := read(admin, "get_eval_lab_job_history", map[string]any{"job_name": "deliver-evaluation-lab-alerts", "limit": 2})
	for _, item := range job["entries"].([]any) {
		entry := item.(map[string]any)
		if entry["status"] != "unknown" || entry["evidence_source"] != "derived_artifacts" || entry["actual_finished_at"] != nil {
			t.Fatalf("derived evidence overclaims execution: %#v", entry)
		}
	}
	if after := state(); before != after {
		t.Fatal("read-only MCP calls altered settings, deliveries or evaluation records")
	}
}
