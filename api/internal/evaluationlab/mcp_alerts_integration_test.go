package evaluationlab

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMCPFilteredGoldenAlertsFilterBeforeLimit(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	createRun := func() (user, run string) {
		t.Helper()
		user = uuid.NewString()
		if _, err := db.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, user, user+"@eval-lab-mcp-alert.test"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
		if err := db.QueryRow(ctx, `
			WITH dataset AS (
				INSERT INTO eval_datasets(user_id,name,evaluation_type) VALUES($1,'Fixture','faithfulness') RETURNING id
			), version AS (
				INSERT INTO eval_dataset_versions(dataset_id,version) SELECT id,1 FROM dataset RETURNING id
			), target AS (
				INSERT INTO eval_targets(user_id,name,provider,model_id,config)
					VALUES($1,'Fixture','d1','fixture-model','{}') RETURNING id
			)
			INSERT INTO eval_runs(user_id,dataset_version_id,target_version_id,experiment_group_id,run_mode,
				scheduled_for,idempotency_key,plan,planned_count)
			SELECT $1,version.id,target.id,gen_random_uuid(),'pinned_daily','2026-12-01','fixture',
				'{"manifest":{"requested_model":"fixture-model","comparison_fingerprint":"fixture-fingerprint"}}',1
			FROM version,target RETURNING id::text`, user).Scan(&run); err != nil {
			t.Fatal(err)
		}
		return user, run
	}
	user, run := createRun()
	otherUser, otherRun := createRun()
	if _, err := db.Exec(ctx, `INSERT INTO eval_drift_alerts(user_id,run_id,reason_code,severity,metric_key,evidence,deduplication_key,last_detected_at)
		VALUES ($1,$2,'pass_rate_change_point','warning','pass_rate','{"local_date":"2026-12-01"}','target','2026-12-02 02:00:00+09'),
			($1,$2,'pass_rate_change_point','warning','pass_rate','{}','later','2026-12-04 02:00:00+09'),
			($1,$2,'api_failure','warning','provider_call','{"local_date":"2026-12-01"}','other_type','2026-12-03 02:00:00+09'),
			($3,$4,'pass_rate_change_point','warning','pass_rate','{"local_date":"2026-12-01"}','other_tenant','2026-12-05 02:00:00+09')`,
		user, run, otherUser, otherRun); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: db}
	rows, err := store.FilteredAlerts(ctx, user, AlertFilter{
		From: "2026-12-01", To: "2026-12-01", AlertType: "pass_rate_change_point",
		Severity: "warning", Status: "open", Model: "fixture-model", Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["deduplication_key"] != "target" || rows[0]["signal_source"] != "golden" {
		t.Fatalf("unexpected filtered Golden alerts: %+v", rows)
	}
	runs, err := store.Runs(ctx, user, RunFilter{Mode: "pinned_daily", Status: "queued", ComparisonFingerprint: "fixture-fingerprint", Limit: 1})
	if err != nil || len(runs) != 1 || runs[0]["id"] != run {
		t.Fatalf("unexpected filtered runs: %+v, err=%v", runs, err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO eval_golden_series(user_id,comparison_fingerprint,status,collecting_since,created_at)
		VALUES($1,'older','collecting','2026-11-30','2026-11-30 03:00:00+09'),
		      ($1,'newer','collecting','2026-12-01','2026-12-01 03:00:00+09'),
		      ($2,'other-tenant','collecting','2026-12-02','2026-12-02 03:00:00+09')`, user, otherUser); err != nil {
		t.Fatal(err)
	}
	series, err := store.GoldenSeriesLimited(ctx, user, 1)
	if err != nil || len(series) != 1 || series[0]["comparison_fingerprint"] != "newer" {
		t.Fatalf("unexpected limited Golden series: %+v, err=%v", series, err)
	}
}
