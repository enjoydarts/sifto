package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProductionWorkloadWarningUsesApprovedProxyBaselineAndConsecutiveJSTDays(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, source := uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,email) VALUES ($1,$2)`, user, user+"@example.invalid")
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(cleanup, `DELETE FROM llm_usage_logs WHERE user_id=$1`, user); err != nil {
			t.Error(err)
		}
		if _, err := db.Exec(cleanup, `DELETE FROM users WHERE id=$1`, user); err != nil {
			t.Error(err)
		}
	}()
	exec(`INSERT INTO sources(id,user_id,url,type) VALUES ($1,$2,$3,'manual')`, source, user, "https://example.invalid/"+source)
	now := time.Now().In(evaluationReportingZone).AddDate(0, 0, -30)
	first := time.Date(now.Year(), now.Month(), now.Day(), 0, 30, 0, 0, evaluationReportingZone)
	date := func(offset int) time.Time { return first.AddDate(0, 0, offset) }
	repo := NewEvaluationLabProductionRepo(db)
	for offset, counts := range map[int][2]int{
		0: {100, 20}, 1: {100, 20}, 2: {100, 20}, 3: {100, 20}, 4: {100, 20}, 5: {100, 20}, 6: {100, 20},
		7: {100, 30}, 8: {99, 100}, 9: {100, 35}, 11: {100, 35}, 12: {100, 50}, 13: {100, 30}, 14: {100, 30},
		15: {100, 140}, 16: {100, 0}, 17: {100, 29}, 18: {100, 30}, 19: {100, 31},
		20: {100, 35}, 21: {100, 34}, 22: {100, 20}, 23: {100, 20}, 24: {100, 30}, 25: {100, 32},
	} {
		exec(`WITH inserted AS (
			INSERT INTO items(id,source_id,url,status)
			SELECT gen_random_uuid(),$1,'https://example.invalid/'||gen_random_uuid(),'summarized'
			FROM generate_series(1,$2::int) RETURNING id
		) INSERT INTO item_summaries(item_id,summary,summarized_at)
		SELECT id,'Fixture summary.',$3 FROM inserted`, source, counts[0], date(offset))
		exec(`INSERT INTO llm_usage_logs(user_id,provider,model,purpose,created_at)
			SELECT $1,'openai','fixture','facts_check',$2 FROM generate_series(1,$3::int)`, user, date(offset), counts[1])
	}
	var routeItem string
	if err := db.QueryRow(ctx, `SELECT sm.item_id::text FROM item_summaries sm JOIN items i ON i.id=sm.item_id
		WHERE i.source_id=$1 AND sm.summarized_at=$2 LIMIT 1`, source, date(12)).Scan(&routeItem); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordRoute(ctx, routeItem, "direct-facts-run", "facts", 0, "continue", "precheck_accepted", "jev", "fixture", date(12)); err != nil {
		t.Fatal(err)
	}
	criteria := DefaultProductionBaselineCriteria()
	criteria.MinDailyValidCount = 25
	create := func(end int) (string, error) {
		return repo.CreateBaselineCandidate(ctx, user, "facts", reviewWorkloadProvider, reviewWorkloadVersion, reviewWorkloadVersion, date(0), date(end), &user, criteria)
	}
	if _, err := create(5); err == nil {
		t.Fatal("accepted a baseline with six eligible days")
	}
	baseline, err := create(6)
	if err != nil {
		t.Fatal(err)
	}
	getPoints := func() []ProductionChangePoint {
		t.Helper()
		points, err := repo.ListChangePoints(ctx, user, date(0), date(25))
		if err != nil {
			t.Fatal(err)
		}
		return points
	}
	detect := func(offset int) {
		t.Helper()
		if err := repo.DetectChanges(ctx, user, date(offset)); err != nil {
			t.Fatal(err)
		}
	}
	detect(14)
	if points := getPoints(); len(points) != 0 {
		t.Fatalf("pending baseline generated alerts: %+v", points)
	}
	approve := func(id string) {
		t.Helper()
		if err := repo.ApproveBaseline(ctx, user, id, &user, "fixture-approved"); err != nil {
			t.Fatal(err)
		}
	}
	approve(baseline)
	for _, offset := range []int{7, 8, 9, 10, 11, 12, 13} {
		detect(offset)
		if points := getPoints(); len(points) != 0 {
			t.Fatalf("ineligible or isolated day %d generated alerts: %+v", offset, points)
		}
	}
	for _, offset := range []int{14, 14, 15, 15} {
		detect(offset)
	}
	points := getPoints()
	if len(points) != 1 {
		t.Fatalf("consecutive threshold days should open one alert: %+v", points)
	}
	point := points[0]
	if point.MetricKey != "review_workload_shift" || point.State != "open" || point.Direction != "up" ||
		point.SuspectedStartDay.Format(time.DateOnly) != date(13).Format(time.DateOnly) || point.SampleCount != 100 ||
		point.PreRate != nil || point.PostRate != nil || point.DeltaPP != nil ||
		point.Evidence["reason_code"] != "review_workload_shift" || point.Evidence["severity"] != "warning" ||
		point.Evidence["metric_unit"] != "logs_per_100_articles" || point.Evidence["baseline_id"] != baseline ||
		point.Evidence["baseline_logs_per_100_articles"] != float64(20) || point.Evidence["delta_logs_per_100_articles"] != float64(10) ||
		point.Evidence["last_observed_logs_per_100_articles"] != float64(140) || point.Evidence["occurrence_count"] != float64(2) {
		t.Fatalf("unexpected warning evidence: %+v", point)
	}
	workload, err := repo.ListEscalationWorkload(ctx, user, date(8), date(16))
	if err != nil {
		t.Fatal(err)
	}
	facts := make(map[string]ProductionWorkloadDay)
	for _, row := range workload {
		if row.EvaluationType == "facts" {
			facts[row.LocalDate] = row
		}
	}
	if got := facts[date(8).Format(time.DateOnly)]; got.ComparisonStatus != "insufficient_articles" || got.DeltaLogsPer100Articles != nil || got.MinimumDailyArticles != 100 {
		t.Fatalf("low-sample day should be ineligible: %+v", got)
	}
	if _, exists := facts[date(12).Format(time.DateOnly)]; exists {
		t.Fatal("direct routing cohort leaked into the proxy")
	}
	if got := facts[date(15).Format(time.DateOnly)]; got.ComparisonStatus != "eligible" ||
		got.BaselineID == nil || *got.BaselineID != baseline || got.DeltaLogsPer100Articles == nil || *got.DeltaLogsPer100Articles != 120 {
		t.Fatalf("missing comparable workload values: %+v", got)
	}
	if got := facts[date(16).Format(time.DateOnly)]; got.LogsPer100Articles == nil || *got.LogsPer100Articles != 0 {
		t.Fatalf("known zero logs should be represented: %+v", got)
	}
	detect(16)
	if points := getPoints(); points[0].State != "open" {
		t.Fatalf("recovery requires two eligible days: %+v", points)
	}
	detect(17)
	if points := getPoints(); points[0].State != "resolved" {
		t.Fatalf("warning did not recover: %+v", points)
	}
	detect(14)
	detect(18)
	detect(19)
	points = getPoints()
	if len(points) != 2 || points[0].State != "open" || points[1].State != "resolved" {
		t.Fatalf("next sustained increase should open a distinct warning: %+v", points)
	}
	reason := "operator closed the alert"
	if err := repo.UpdateChangePointState(ctx, user, points[0].ID, "resolved", &reason, &user); err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{20, 21, 22, 23, 24} {
		detect(offset)
		if points := getPoints(); len(points) != 2 || points[0].State != "resolved" {
			t.Fatalf("manually resolved alert reopened without a new episode on day %d: %+v", offset, points)
		}
	}
	detect(25)
	if points := getPoints(); len(points) != 3 || points[0].State != "open" || points[1].Evidence["recovery_local_date"] != date(23).Format(time.DateOnly) {
		t.Fatalf("healthy observations should allow a later independent alert: %+v", points)
	}
	next, err := create(6)
	if err != nil {
		t.Fatal(err)
	}
	approve(next)
	if err := repo.RestoreProductionBaseline(ctx, user, baseline, &user, "fixture-restore"); err != nil {
		t.Fatal(err)
	}
	baselines, err := repo.ListProductionBaselines(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range baselines {
		if item.ID == baseline && item.Status == "active" && item.MetricKey == reviewWorkloadMetric &&
			item.LogsPer100Articles != nil && *item.LogsPer100Articles == 20 && item.DetailedReviewLogs != nil &&
			*item.DetailedReviewLogs == 140 && item.PassRate == nil && item.PassCount == nil {
			return
		}
	}
	t.Fatalf("restored workload baseline missing or mislabeled: %+v", baselines)
}
