package repository

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEvalLabAuditHealthJSTFreshnessBoundary(t *testing.T) {
	// December 31 UTC pushes the scheduled period across the JST year boundary.
	day := time.Date(2027, 1, 1, 0, 0, 0, 0, evaluationReportingZone)
	for _, tc := range []struct {
		offset time.Duration
		want   string
	}{
		{3*time.Hour - time.Nanosecond, "2026-12-30"},
		{3 * time.Hour, "2026-12-30"},
		{4*time.Hour - time.Nanosecond, "2026-12-30"},
		{4 * time.Hour, "2026-12-31"},
	} {
		if got := auditLatestSignalDue(day.Add(tc.offset).UTC()).Format(time.DateOnly); got != tc.want {
			t.Errorf("offset %s: latest due date %s, want %s", tc.offset, got, tc.want)
		}
	}
}

func TestEvalLabAuditHealthTenantAndScheduleEvidence(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	today := time.Date(2026, 12, 17, 0, 0, 0, 0, evaluationReportingZone)
	user, other := uuid.NewString(), uuid.NewString()
	for _, id := range []string{user, other} {
		exec(`INSERT INTO users(id,email) VALUES($1,$2)`, id, id+"@audit-health.test")
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, user, other) })
	exec(`INSERT INTO eval_lab_production_settings (user_id,enabled) VALUES($1,true)`, user)
	exec(`INSERT INTO eval_audit(user_id,action,details,created_at)
		VALUES($1,'production_monitor_setting_changed','{"enabled":true}',$2)`, user, today.AddDate(0, 0, -3))
	for _, row := range []struct{ id, model string }{{user, "local-model"}, {other, "other-tenant-private-model"}} {
		exec(`INSERT INTO eval_daily_signals(user_id,signal_source,evaluation_type,provider,model_id,comparison_fingerprint,
			local_date,aggregated_at,valid_count,pass_count,review_count,sample_count)
			VALUES($1,'production','faithfulness','jev',$2,'unknown:test',$3,$4,5,4,1,5)`,
			row.id, row.model, today.AddDate(0, 0, -1).Format(time.DateOnly), today.Add(3*time.Hour))
	}
	repo := NewEvalLabAuditHealthRepo(pool)
	window := EvalLabAuditWindow{From: today.AddDate(0, 0, -1), Until: today.AddDate(0, 0, 1), AsOf: today.Add(4 * time.Hour)}
	audit := func() EvalLabAuditHealthReport {
		t.Helper()
		report, err := repo.AuditHealth(ctx, user, window, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, check := range report.Checks {
			if slices.Contains(check.ReasonCodes, "source_unavailable") {
				t.Errorf("section query failed: %s", check.Key)
			}
		}
		return report
	}
	find := func(report EvalLabAuditHealthReport, key string) EvalLabAuditCheck {
		t.Helper()
		for _, check := range report.Checks {
			if check.Key == key {
				return check
			}
		}
		t.Fatalf("missing check %s", key)
		return EvalLabAuditCheck{}
	}
	first := audit()
	if first.Coverage == nil || first.Coverage.ExpectedSeries != 1 || len(first.Series) != 1 {
		t.Fatalf("unexpected series coverage: %+v", first)
	}
	if c := find(first, "golden_execution"); c.Status != "unknown" {
		t.Fatalf("historical schedule gap was treated as verified: %+v", c)
	}
	raw, err := json.Marshal(first)
	if err != nil || strings.Contains(string(raw), "other-tenant-private-model") {
		t.Fatalf("tenant isolation or marshaling failed: %v", err)
	}
	version, target := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO eval_audit(user_id,action,details,created_at) VALUES($1,'schedule_saved',
		jsonb_build_object('schedule',jsonb_build_object('enabled',true,'dataset_version_id',$2::text,'target_version_ids',jsonb_build_array($3::text))),$4)`,
		user, version, target, today.Add(2*time.Hour))
	window.AsOf = today.Add(3*time.Hour + 59*time.Minute)
	beforeGrace := find(audit(), "golden_execution").Evidence.(evalLabAuditExecutionEvidence)
	if beforeGrace.ExpectedRuns != 0 || beforeGrace.NotDueDays != 1 {
		t.Fatalf("slot is not yet due: %+v", beforeGrace)
	}
	window.AsOf = today.Add(4 * time.Hour)
	afterGrace := find(audit(), "golden_execution")
	evidence := afterGrace.Evidence.(evalLabAuditExecutionEvidence)
	if afterGrace.Status != "critical" || evidence.ExpectedRuns != 1 || evidence.MissingRuns != 1 || evidence.UnknownDays != 1 {
		t.Fatalf("missing expected slot at grace boundary: %+v", afterGrace)
	}

	dataset, pinned, manual := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO eval_datasets(id,user_id,name,evaluation_type) VALUES($1,$2,'fixed','faithfulness')`, dataset, user)
	exec(`INSERT INTO eval_dataset_versions(id,dataset_id,version) VALUES($1,$2,1)`, version, dataset)
	exec(`INSERT INTO eval_dataset_items(dataset_version_id,case_key,snapshot,input_hash,reviewed_at,reviewed_by)
		SELECT $1,n::text,'{}','hash',$2,$3 FROM generate_series(1,50) n`, version, today.Add(-time.Hour), user)
	exec(`UPDATE eval_dataset_versions SET status='published',content_hash='fixture-hash',published_at=$2 WHERE id=$1`, version, today.Add(time.Hour))
	exec(`INSERT INTO eval_targets(id,user_id,name,provider,model_id,config,enabled,approved_at)
		VALUES($1,$2,'approved','jev','golden-model','{}',true,$3)`, target, user, today.Add(time.Hour))
	addRun := func(id, mode string) {
		exec(`INSERT INTO eval_runs(id,user_id,dataset_version_id,target_version_id,experiment_group_id,run_mode,scheduled_for,
			created_at,started_at,finished_at,status,idempotency_key,plan,planned_count,valid_count,pass_count,review_count,skipped_count,coverage)
			VALUES($1,$2,$3,$4,$1,$5,$6,$7,$7,$7,'completed',$5,'{"full":true,"manifest":{"comparison_fingerprint":"golden-fingerprint"}}',
				50,45,40,5,5,.90)`, id, user, version, target, mode, today.Format(time.DateOnly), today.Add(3*time.Hour))
	}
	addRun(manual, "current_config")
	if got := find(audit(), "golden_execution").Evidence.(evalLabAuditExecutionEvidence).MissingRuns; got != 1 {
		t.Fatalf("manual comparison satisfied a pinned slot: %d", got)
	}
	addRun(pinned, "pinned_daily")
	exec(`INSERT INTO eval_run_results (run_id,dataset_item_id,case_key,manifest,status,finished_at)
		SELECT $1,id,case_key,'{}',CASE WHEN case_key::int<=40 THEN 'pass' WHEN case_key::int<=45 THEN 'review' ELSE 'skipped' END,$3
		FROM eval_dataset_items WHERE dataset_version_id=$2`, pinned, version, today.Add(3*time.Hour))
	exec(`INSERT INTO eval_attempts(run_id,dataset_item_id,attempt,user_id,reserved_day,reserved_usd,cost_usd,started_at,finished_at)
		SELECT $1,id,1,$2,$3,CASE WHEN case_key='1' THEN .02 ELSE .01 END,CASE WHEN case_key='1' THEN .03 END,$5,$5
		FROM eval_dataset_items WHERE dataset_version_id=$4 AND case_key IN ('1','2')`, pinned, user, today.Format(time.DateOnly), version, today.Add(3*time.Hour))
	report := audit()
	if got := find(report, "golden_execution").Evidence.(evalLabAuditExecutionEvidence).MissingRuns; got != 0 {
		t.Fatalf("pinned run did not satisfy slot: %d", got)
	}
	golden := find(report, "golden_coverage")
	counts := golden.Evidence.(evalLabAuditGoldenCoverageEvidence)
	if golden.Status != "degraded" || counts.EligibleFrozenRuns != 1 || counts.ComparableFrozenRuns != 0 {
		t.Fatalf("45/50 completed cases should qualify for review without an approved baseline: %+v", golden)
	}
	budget := find(report, "queue_and_budget").Evidence.(evalLabAuditBudgetEvidence)
	if budget.BudgetAccountedUSD != .04 || budget.KnownCostUSD == nil || *budget.KnownCostUSD != .03 || budget.UnknownPriceAttempts != 1 {
		t.Fatalf("budget accounting double-counted a reservation or concealed an unknown price: %+v", budget)
	}

	secondTarget := uuid.NewString()
	exec(`INSERT INTO eval_targets(id,user_id,name,provider,model_id,config,enabled,approved_at)
		VALUES($1,$2,'second approved','d1','second-golden-model','{}',true,$3)`, secondTarget, user, today.Add(time.Hour))
	exec(`INSERT INTO eval_schedules(user_id,dataset_version_id,target_version_ids,enabled,case_limit)
		VALUES($1,$2,ARRAY[$3::uuid,$4::uuid],true,50)`, user, version, target, secondTarget)
	config := find(audit(), "production_config")
	if config.Status != "degraded" || !slices.Contains(config.ReasonCodes, "golden_schedule_case_limit_below_planned_cases") {
		t.Fatalf("50 cases across two approved targets exceeded a 50-case schedule limit: %+v", config)
	}
	exec(`UPDATE eval_schedules SET case_limit=100 WHERE user_id=$1`, user)
	if config := find(audit(), "production_config"); config.Status != "healthy" {
		t.Fatalf("exactly 100 cases should fit the plan limit: %+v", config)
	}

	baseline := uuid.NewString()
	exec(`INSERT INTO eval_baselines(id,user_id,comparison_fingerprint,source_run_ids,case_metrics,reason)
		VALUES($1,$2,'golden-fingerprint',ARRAY[$3::uuid],'{}','fixture approval')`, baseline, user, pinned)
	exec(`INSERT INTO eval_golden_series(user_id,comparison_fingerprint,status,baseline_id,collecting_since,eligible_days,approved_at)
		VALUES($1,'golden-fingerprint','active',$2,$3,7,$4)`, user, baseline, today.AddDate(0, 0, -7).Format(time.DateOnly), today.Add(time.Hour))
	expectComparison := func(checkStatus, comparison string, comparable bool) {
		t.Helper()
		report := audit()
		check := find(report, "golden_coverage")
		if check.Status != checkStatus {
			t.Fatalf("Golden coverage status %s, want %s: %+v", check.Status, checkStatus, check)
		}
		for _, series := range report.Series {
			if series.Scope == "golden" && series.Model == "golden-model" {
				if series.ComparisonStatus == nil || *series.ComparisonStatus != comparison || series.Comparable != comparable {
					t.Fatalf("unexpected historical comparison state: %+v", series)
				}
				return
			}
		}
		t.Fatal("Golden series missing")
	}
	expectComparison("unknown", "unknown", false)
	exec(`UPDATE eval_runs SET baseline_id=$2,aggregate_metrics='{"baseline_comparison":{"status":"insufficient_data","matched_count":44}}'
		WHERE id=$1`, pinned, baseline)
	expectComparison("degraded", "insufficient_data", false)
	exec(`UPDATE eval_runs SET aggregate_metrics='{"baseline_comparison":{"status":"comparable","matched_count":45}}' WHERE id=$1`, pinned)
	expectComparison("healthy", "comparable", true)
	exec(`UPDATE eval_baselines SET status='retired',retired_at=$2 WHERE id=$1`, baseline, today.Add(3*time.Hour))
	expectComparison("degraded", "comparable", true)

	source, item := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO sources(id,user_id,url,type) VALUES($1,$2,$3,'rss')`, source, user, "https://audit-health.test/"+source)
	exec(`INSERT INTO items(id,source_id,url) VALUES($1,$2,$3)`, item, source, "https://audit-health.test/"+item)
	missingDay := today.AddDate(0, 0, -2)
	exec(`INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,
		confidence_threshold,gate_policy_version,decision,created_at,updated_at)
		VALUES($1,'faithfulness',0,'jev','fixture-model','fixture-model',.8,.8,'v1','accepted',$2,$3)`,
		item, missingDay.Add(time.Hour), today.AddDate(0, 0, -1).Add(3*time.Hour+30*time.Minute))
	window.From = missingDay
	freshness := find(audit(), "production_freshness").Evidence.(evalLabAuditFreshnessEvidence)
	if freshness.MissingWithRetainedLogs != 0 {
		t.Fatalf("a retained log after the 03:00 event cutoff should not establish missing aggregation: %+v", freshness)
	}
	exec(`UPDATE item_quality_evaluations SET updated_at=$2 WHERE item_id=$1`, item, today.AddDate(0, 0, -1).Add(3*time.Hour))
	freshness = find(audit(), "production_freshness").Evidence.(evalLabAuditFreshnessEvidence)
	if freshness.MissingWithRetainedLogs != 1 {
		t.Fatalf("a retained log at the 03:00 event cutoff should establish missing aggregation: %+v", freshness)
	}

}
