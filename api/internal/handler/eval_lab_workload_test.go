package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEvalLabProxyWorkloadBaselineAndAlertContract(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	userID, sourceID := uuid.NewString(), uuid.NewString()
	const email = "workload-admin@example.test"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,email) VALUES ($1,$2)`, userID, userID+"@example.invalid")
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(cleanup, `DELETE FROM llm_usage_logs WHERE user_id=$1`, userID); err != nil {
			t.Error(err)
		}
		if _, err := db.Exec(cleanup, `DELETE FROM users WHERE id=$1`, userID); err != nil {
			t.Error(err)
		}
	}()
	exec(`INSERT INTO sources(id,user_id,url,type) VALUES ($1,$2,$3,'manual')`, sourceID, userID, "https://example.invalid/"+sourceID)
	now := time.Now().In(evalJST).AddDate(0, 0, -14)
	first := time.Date(now.Year(), now.Month(), now.Day(), 0, 15, 0, 0, evalJST)
	for i := 0; i < 9; i++ {
		day := first.AddDate(0, 0, i)
		exec(`WITH article_rows AS (
			INSERT INTO items(id,source_id,url,status)
			SELECT gen_random_uuid(),$1,'https://example.invalid/'||gen_random_uuid(),'summarized'
			FROM generate_series(1,100) RETURNING id
		) INSERT INTO item_summaries(item_id,summary,summarized_at)
		SELECT id,'Fixture summary.',$2 FROM article_rows`, sourceID, day)
		if i >= 7 {
			exec(`INSERT INTO llm_usage_logs(user_id,provider,model,purpose,created_at)
				SELECT $1,'openai','fixture','faithfulness_check',$2 FROM generate_series(1,10)`, userID, day)
		}
	}
	production := repository.NewEvaluationLabProductionRepo(db)
	router := chi.NewRouter()
	RegisterEvalLabRoutes(router, evaluationlab.Store{DB: db}, production,
		&fakeAdminUserStore{user: &model.User{Email: email}}, service.NewPromptAdminAuthService([]string{email}))
	request := func(method, path, body string, into any) {
		t.Helper()
		req := httptest.NewRequest(method, "/admin/eval-lab/"+path, strings.NewReader(body))
		req = req.WithContext(context.WithValue(ctx, middleware.UserIDKey, userID))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s status=%d body=%s", method, path, response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	window := func(start, end time.Time) string {
		return "?" + url.Values{"start_date": {start.Format(time.DateOnly)}, "end_date": {end.Format(time.DateOnly)}}.Encode()
	}
	const selector = `{"evaluation_type":"faithfulness","provider":"review_workload","model_id":"review-workload-v1","comparison_fingerprint":"review-workload-v1"}`
	short := httptest.NewRequest(http.MethodPost, "/admin/eval-lab/leading-baselines"+window(first, first.AddDate(0, 0, 5)), strings.NewReader(selector))
	short = short.WithContext(context.WithValue(ctx, middleware.UserIDKey, userID))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, short)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "at least seven historical days") {
		t.Fatalf("unexpected insufficient baseline response: status=%d body=%s", response.Code, response.Body.String())
	}
	var pending struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	request(http.MethodPost, "leading-baselines"+window(first, first.AddDate(0, 0, 6)), selector, &pending)
	if pending.ID == "" || pending.Status != "pending" {
		t.Fatalf("unexpected baseline candidate: %+v", pending)
	}
	var approved map[string]bool
	request(http.MethodPost, "leading-baselines/"+pending.ID+"/approve", `{"reason":"Fixture approved"}`, &approved)
	if !approved["ok"] {
		t.Fatal("baseline was not approved")
	}
	var baselines []repository.ProductionBaseline
	request(http.MethodGet, "leading-baselines", "", &baselines)
	if len(baselines) != 1 || baselines[0].MetricKey != "detailed_review_records_per_100_articles" ||
		baselines[0].PassRate != nil || baselines[0].LogsPer100Articles == nil || *baselines[0].LogsPer100Articles != 0 {
		t.Fatalf("incorrect proxy baseline response: %+v", baselines)
	}
	last := first.AddDate(0, 0, 8)
	var workload []repository.ProductionWorkloadDay
	request(http.MethodGet, "escalation-workload"+window(last, last), "", &workload)
	if len(workload) != 2 || workload[1].EvaluationType != "faithfulness" || workload[1].ComparisonStatus != "eligible" ||
		workload[1].DeltaLogsPer100Articles == nil || *workload[1].DeltaLogsPer100Articles != 10 {
		t.Fatalf("incorrect proxy workload response: %+v", workload)
	}
	if err := production.DetectChanges(ctx, userID, last); err != nil {
		t.Fatal(err)
	}
	points, err := production.ListChangePoints(ctx, userID, first, time.Now().In(evalJST))
	if err != nil {
		t.Fatal(err)
	}
	alerts := productionChangePointAlerts(points)
	if len(alerts) != 1 || alerts[0]["reason_code"] != "review_workload_shift" || alerts[0]["severity"] != "warning" ||
		alerts[0]["metric_unit"] != "logs_per_100_articles" || alerts[0]["baseline_value"] != float64(0) ||
		alerts[0]["observed_value"] != float64(10) || alerts[0]["delta_logs_per_100_articles"] != float64(10) {
		t.Fatalf("incorrect workload MCP alert: %+v", alerts)
	}
}
