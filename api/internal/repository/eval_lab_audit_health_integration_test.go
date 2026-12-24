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
	f := find(first, "production_freshness").Evidence.(evalLabAuditFreshnessEvidence)
	if f.LatestDueDate != "2026-12-16" || f.LatestRequestedDate != "2026-12-17" || f.RequestedDateStatus != "provisional" ||
		f.Cohort.LatestDueDate != "2026-12-15" || f.Cohort.ObservationStatus != "not_due" {
		t.Fatalf("distinct production/cohort clocks: %+v", f)
	}
	if first.Coverage == nil || first.Coverage.ExpectedSeries != 1 || len(first.Series) != 1 {
		t.Fatalf("unexpected series coverage: %+v", first)
	}
	if c := find(first, "golden_execution"); c.Status != "unknown" {
		t.Fatalf("historical schedule gap was treated as verified: %+v", c)
	}
	initialBudget := find(first, "queue_and_budget").Evidence.(evalLabAuditBudgetEvidence)
	if initialBudget.DailyCallLimitReached != nil || initialBudget.DailyCallsRemaining != nil || initialBudget.DailyCostRemaining != nil {
		t.Fatalf("missing schedule limits must remain unknown: %+v", initialBudget)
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

	// On Dec 18 at 09:00, the Dec 17 production day is due, Dec 18
	// Golden is already due, and the Dec 17 article cohort is premature.
	originalWindow := window
	window = EvalLabAuditWindow{From: today, Until: today.AddDate(0, 0, 1), AsOf: today.AddDate(0, 0, 1).Add(9 * time.Hour)}
	dec18 := audit()
	fresh := find(dec18, "production_freshness").Evidence.(evalLabAuditFreshnessEvidence)
	if fresh.LatestRequestedDate != "2026-12-17" || fresh.LatestDueDate != "2026-12-17" ||
		fresh.Cohort.LatestDueDate != "2026-12-16" || fresh.Cohort.ObservationStatus != "not_due" ||
		fresh.NextExpectedAt.Format(time.RFC3339) != "2026-12-19T03:00:00+09:00" {
		t.Fatalf("incorrect Dec 18 production/cohort clocks: %+v", fresh)
	}
	g := find(dec18, "golden_execution").Evidence.(evalLabAuditExecutionEvidence)
	if g.LatestRequestedDate != "2026-12-17" || g.LatestDueDate != "2026-12-18" ||
		g.ExecutionThroughDate != "2026-12-18" || g.LatestDayMissing != 1 || g.ObservationStatus != "missing" {
		t.Fatalf("Dec 18 Golden slot skipped: %+v", g)
	}
	window = originalWindow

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
	exec(`INSERT INTO eval_schedules(user_id,dataset_version_id,target_version_ids,enabled,case_limit,call_limit,group_cost_limit,daily_cost_limit)
		VALUES($1,$2,ARRAY[$3::uuid],true,50,3,1,2)`, user, version, target)
	// A pending provider reservation consumes one daily call slot as soon as it
	// is created (provider_attempted defaults to true); it is still in flight.
	exec(`INSERT INTO eval_attempts(run_id,dataset_item_id,attempt,user_id,reserved_day,reserved_usd,started_at)
		SELECT $1,id,2,$2,$3,.01,$4 FROM eval_dataset_items WHERE dataset_version_id=$5 AND case_key='1'`, pinned, user, today.Format(time.DateOnly), today.Add(3*time.Hour+59*time.Minute), version)
	// Neither another tenant's row nor a different JST day counts toward today's budget.
	exec(`INSERT INTO eval_attempts(run_id,dataset_item_id,attempt,user_id,reserved_day,reserved_usd,started_at,finished_at)
		SELECT $1,id,2,$2,$3,.10,$4,$4 FROM eval_dataset_items WHERE dataset_version_id=$5 AND case_key='2'`, pinned, other, today.Format(time.DateOnly), today.Add(3*time.Hour), version)
	exec(`INSERT INTO eval_attempts(run_id,dataset_item_id,attempt,user_id,reserved_day,reserved_usd,started_at,finished_at)
		SELECT $1,id,3,$2,$3,.20,$4,$4 FROM eval_dataset_items WHERE dataset_version_id=$5 AND case_key='2'`, pinned, user, today.AddDate(0, 0, -5).Format(time.DateOnly), today.Add(3*time.Hour), version)
	report := audit()
	if got := find(report, "golden_execution").Evidence.(evalLabAuditExecutionEvidence).MissingRuns; got != 0 {
		t.Fatalf("pinned run did not satisfy slot: %d", got)
	}
	golden := find(report, "golden_coverage")
	counts := golden.Evidence.(evalLabAuditGoldenCoverageEvidence)
	if golden.Status != "collecting" || counts.EligibleFrozenRuns != 1 || counts.ComparableFrozenRuns != 0 {
		t.Fatalf("45/50 completed cases should qualify for review without an approved baseline: %+v", golden)
	}
	// Keep the original completed-run fixture for Golden assertions; make the
	// run active only while checking that an unfinished reservation is in flight.
	exec(`UPDATE eval_runs SET status='running' WHERE id=$1`, pinned)
	budget := find(audit(), "queue_and_budget").Evidence.(evalLabAuditBudgetEvidence)
	if budget.BudgetAccountedUSD != .05 || budget.KnownCostUSD == nil || *budget.KnownCostUSD != .03 || budget.UnknownPriceAttempts != 1 {
		t.Fatalf("budget accounting double-counted a reservation or concealed an unknown price: %+v", budget)
	}
	if budget.BudgetDay != "2026-12-17" || budget.DailyProviderAttempts != 3 || budget.DailyInFlightCalls != 1 ||
		budget.DailyCallsRemaining == nil || *budget.DailyCallsRemaining != 0 || budget.DailyCallLimitReached == nil || !*budget.DailyCallLimitReached ||
		budget.DailyBudgetAccounted != .05 || budget.DailyCostRemaining == nil || *budget.DailyCostRemaining != 1.95 {
		t.Fatalf("current JST-day budget should include in-flight reservation and exclude other tenant/day: %+v", budget)
	}
	// The current JST day remains available even when it is outside the requested history window.
	window = EvalLabAuditWindow{From: today.AddDate(0, 0, -1), Until: today, AsOf: today.Add(4 * time.Hour)}
	priorDayReport := audit()
	windowOnlyPriorDay := find(priorDayReport, "queue_and_budget").Evidence.(evalLabAuditBudgetEvidence)
	priorDayExecution := find(priorDayReport, "golden_execution").Evidence.(evalLabAuditExecutionEvidence)
	if priorDayExecution.PeriodCompletedRuns != 0 || priorDayExecution.ObservedRuns != 1 || priorDayExecution.UnfinishedRuns != 1 || priorDayExecution.PeriodObservedRuns != 0 {
		t.Fatalf("requested reporting period must exclude today while latest execution includes it: %+v", priorDayExecution)
	}
	if windowOnlyPriorDay.DailyProviderAttempts != 3 || windowOnlyPriorDay.DailyCallLimitReached == nil || !*windowOnlyPriorDay.DailyCallLimitReached {
		t.Fatalf("current-day budget should not depend on requested range: %+v", windowOnlyPriorDay)
	}
	window = originalWindow
	exec(`UPDATE eval_runs SET status='completed' WHERE id=$1`, pinned)
	exec(`INSERT INTO eval_backtest_reports(user_id,period_start,period_end,as_of,report_key,summary,created_at)
        VALUES($1,'2026-11-21','2026-11-30',$2,'fixture-study','{"source":"as_of_log_reconstruction","rule_version":"cusum-v1","recorded_days":0,"reconstructed_days":23,"no_observation_days":1,"study":true,"detector_comparisons":[{"detection_status":"not_evaluable","quiet_status":"unavailable"}]}',$2)`,
		user, today.Add(3*time.Hour))
	replayCheck := find(audit(), "replay_readiness")
	replayEvidence := replayCheck.Evidence.(evalLabAuditReplayEvidence)
	if replayCheck.Status != "unknown" || !slices.Contains(replayCheck.ReasonCodes, "saved_detector_study_incident_not_evaluable") ||
		replayEvidence.DetectorComparisons != 1 || replayEvidence.IncidentEvaluableComparisons != 0 || replayEvidence.QuietEvaluableComparisons != 0 {
		t.Fatalf("a saved diagnostic study must not imply incident detection readiness: %+v", replayCheck)
	}
	exec(`UPDATE eval_backtest_reports SET summary=jsonb_set(summary,'{detector_comparisons}','[{"detection_status":"detected","quiet_status":"unavailable"}]'::jsonb) WHERE user_id=$1 AND report_key='fixture-study'`, user)
	replayCheck = find(audit(), "replay_readiness")
	if replayCheck.Status != "unknown" || !slices.Contains(replayCheck.ReasonCodes, "saved_detector_study_quiet_not_evaluable") {
		t.Fatalf("incident evidence without quiet-window evidence must not imply detector performance readiness: %+v", replayCheck)
	}

	// Golden usage and Jev upgrade shadow have different reference identities.
	// A valid shadow sample deliberately has no run ID or case key in its log.
	usageID, campaignID, sampleID, sourceID, articleID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO llm_usage_logs(id,user_id,provider,model,purpose,execution_scope,eval_run_id,eval_case_key,created_at)
		VALUES($1,$2,'jev','golden-model','evaluation_lab','evaluation_lab',$3,'1',$4)`, usageID, user, pinned, today.Add(3*time.Hour))
	exec(`UPDATE eval_attempts a SET usage_log_id=$2 FROM eval_dataset_items i WHERE a.run_id=$1 AND a.dataset_item_id=i.id AND i.case_key='1' AND a.attempt=1`, pinned, usageID)
	exec(`INSERT INTO sources(id,user_id,url,type) VALUES($1,$2,$3,'manual')`, sourceID, user, "https://example.invalid/"+sourceID)
	exec(`INSERT INTO items(id,source_id,url) VALUES($1,$2,$3)`, articleID, sourceID, "https://example.invalid/"+articleID)
	exec(`INSERT INTO eval_jev_shadow_campaigns(id,user_id,reference_run_id,candidate_run_id,start_at,end_at) VALUES($1,$2,$3,$4,$5,$6)`, campaignID, user, pinned, manual, today, today.AddDate(0, 0, 7))
	exec(`INSERT INTO eval_jev_shadow_samples(id,campaign_id,user_id,item_id,kind,logical_trigger,material_hash,attempt,reserved_at,status,reference,candidate)
		VALUES($1,$2,$3,$4,'facts','trigger','material',0,$5,'success','{}','{"request_attempted":true}')`, sampleID, campaignID, user, articleID, today.Add(2*time.Hour))
	exec(`INSERT INTO llm_usage_logs(user_id,idempotency_key,provider,model,requested_model,purpose,execution_scope,pricing_source,input_tokens,estimated_cost_usd,created_at)
		VALUES($1,$2,'jev','jev-1.16.0','jev-1.16.0','evaluation_lab','evaluation_lab','fixture',10,.004,$3)`, user, "jev-upgrade-shadow:"+sampleID, today.Add(3*time.Hour))
	validReferences := find(audit(), "data_integrity").Evidence.(evalLabAuditIntegrityEvidence)
	if validReferences.UnlinkedLabUsage != 0 || validReferences.GoldenLinkedUsage != 1 || validReferences.ShadowLinkedUsage != 1 || validReferences.ShadowReferenceInvalid != 0 {
		t.Fatalf("valid shadow and Golden usage were incorrectly classified: %+v", validReferences)
	}
	budget = find(audit(), "queue_and_budget").Evidence.(evalLabAuditBudgetEvidence)
	if budget.Shadow == nil || budget.Shadow.PeriodCalls != 1 || budget.Shadow.DailyCalls != 1 || budget.Shadow.PeriodKnownCostUSD != .004 || budget.Shadow.DailyReserved != 1 || budget.Shadow.DailyCallLimit == nil || *budget.Shadow.DailyCallLimit != 48 || budget.DailyProviderAttempts != 3 || budget.DailyKnownCostUSD != .03 {
		t.Fatalf("shadow usage must stay outside the run budget: %+v", budget)
	}
	window = EvalLabAuditWindow{From: today.AddDate(0, 0, -1), Until: today, AsOf: today.Add(4 * time.Hour)}
	budget = find(audit(), "queue_and_budget").Evidence.(evalLabAuditBudgetEvidence)
	if budget.Shadow.PeriodCalls != 0 || budget.Shadow.DailyCalls != 1 || budget.Shadow.DailyReserved != 1 {
		t.Fatalf("daily shadow budget must be independent of the historical window: %+v", budget.Shadow)
	}
	window = originalWindow
	exec(`INSERT INTO llm_usage_logs(user_id,idempotency_key,provider,model,requested_model,purpose,execution_scope,pricing_source,created_at)
		VALUES($1,$2,'jev','jev-1.16.0','jev-1.16.0','evaluation_lab','evaluation_lab','unknown',$3)`, user, "jev-upgrade-shadow:"+uuid.NewString(), today.Add(3*time.Hour))
	exec(`INSERT INTO llm_usage_logs(user_id,provider,model,purpose,execution_scope,created_at) VALUES($1,'jev','golden-model','evaluation_lab','evaluation_lab',$2)`, user, today.Add(3*time.Hour))
	invalidReferences := find(audit(), "data_integrity").Evidence.(evalLabAuditIntegrityEvidence)
	if invalidReferences.ShadowReferenceInvalid != 1 || invalidReferences.GoldenUnlinkedUsage != 1 || invalidReferences.UnlinkedLabUsage != 2 {
		t.Fatalf("missing shadow and Golden references must be distinguished: %+v", invalidReferences)
	}

	secondTarget := uuid.NewString()
	exec(`INSERT INTO eval_targets(id,user_id,name,provider,model_id,config,enabled,approved_at)
		VALUES($1,$2,'second approved','d1','second-golden-model','{}',true,$3)`, secondTarget, user, today.Add(time.Hour))
	exec(`UPDATE eval_schedules SET target_version_ids=ARRAY[$2::uuid,$3::uuid],case_limit=50 WHERE user_id=$1`, user, target, secondTarget)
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
	// A verified later baseline activation explains pre-approval history but
	// must never manufacture a historical comparison.
	exec(`UPDATE eval_baselines SET activated_at=$2 WHERE id=$1`, baseline, today.Add(3*time.Hour+30*time.Minute))
	expectComparison("collecting", "unknown", false)
	preapproval := find(audit(), "golden_coverage").Evidence.(evalLabAuditGoldenCoverageEvidence)
	if preapproval.PreapprovalFrozenRuns != 1 || preapproval.UnverifiedComparisonRuns != 0 || preapproval.ComparableFrozenRuns != 0 {
		t.Fatalf("pre-approval evidence must not imply comparison: %+v", preapproval)
	}
	exec(`UPDATE eval_baselines SET activated_at=$2 WHERE id=$1`, baseline, today.Add(time.Hour))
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

	// Known current series can collect initial samples independently of an old,
	// unverifiable fingerprint. A newly approved baseline leaves historical
	// comparison unverified until the detector records its application.
	knownDay := today.AddDate(0, 0, -1)
	exec(`INSERT INTO eval_daily_signals(user_id,signal_source,evaluation_type,provider,model_id,comparison_fingerprint,
		local_date,aggregated_at,config_unknown,valid_count,pass_count,review_count,sample_count,pass_rate)
		VALUES($1,'production','facts','jev','known-model','known-fingerprint',$2,$3,false,100,90,10,100,.90)`, user,
		knownDay.Format(time.DateOnly), today.Add(3*time.Hour))
	for day := today.AddDate(0, 0, -7); day.Before(today); day = day.AddDate(0, 0, 1) {
		exec(`INSERT INTO eval_daily_signals(user_id,signal_source,evaluation_type,provider,model_id,comparison_fingerprint,
			local_date,aggregated_at,aggregation_complete,config_unknown,valid_count,pass_count,review_count,sample_count,pass_rate)
			VALUES($1,'production','facts','jev','candidate-model','candidate-fingerprint',$2,$3,true,false,100,90,10,100,.90)`, user,
			day.Format(time.DateOnly), day.AddDate(0, 0, 1).Add(3*time.Hour))
	}
	transitions := NewEvaluationLabProductionRepo(pool)
	readTransitions := func() map[string]EvaluationBaselineTransition {
		t.Helper()
		rows, err := transitions.listProductionTransitionsAt(ctx, user, today.AddDate(0, 0, -7), today, window.AsOf)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]EvaluationBaselineTransition{}
		for _, row := range rows {
			m[row.ModelID] = row
		}
		return m
	}
	tr := readTransitions()
	if tr["known-model"].State != "collecting" || tr["known-model"].ObservationStatus != "observed" ||
		tr["candidate-model"].EligibleDays != 7 || tr["candidate-model"].State != "candidate_required" ||
		tr["known-model"].RequestedDateStatus != "provisional" || tr["local-model"].State != "historical_unknown" {
		t.Fatalf("transition states: %+v", tr)
	}
	extendedWindow := window
	extendedWindow.From = today.AddDate(0, 0, -7)
	extended, err := repo.AuditHealth(ctx, user, extendedWindow, false)
	if err != nil {
		t.Fatal(err)
	}
	readiness := find(extended, "detector_readiness").Evidence.(evalLabAuditDetectorEvidence)
	if readiness.CandidateRequiredSeries != 1 || readiness.PendingReviewSeries != 0 {
		t.Fatalf("eligible data needs a candidate, not review: %+v", readiness)
	}
	pendingCandidate := uuid.NewString()
	exec(`INSERT INTO eval_production_baselines(id,user_id,evaluation_type,provider,model_id,comparison_fingerprint,
		config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,status,created_at)
		VALUES($1,$2,'facts','jev','candidate-model','candidate-fingerprint',false,'fixed_condition',$3,$4,7,700,630,.90,'pending',$5)`,
		pendingCandidate, user, today.AddDate(0, 0, -7).Format(time.DateOnly), today.AddDate(0, 0, -1).Format(time.DateOnly), today.Add(3*time.Hour))
	tr = readTransitions()
	if tr["candidate-model"].State != "pending_review" || tr["candidate-model"].PendingID == nil || *tr["candidate-model"].PendingID != pendingCandidate {
		t.Fatalf("generated candidate should await approval: %+v", tr["candidate-model"])
	}
	extended, err = repo.AuditHealth(ctx, user, extendedWindow, false)
	if err != nil {
		t.Fatal(err)
	}
	readiness = find(extended, "detector_readiness").Evidence.(evalLabAuditDetectorEvidence)
	if readiness.CandidateRequiredSeries != 0 || readiness.PendingReviewSeries != 1 {
		t.Fatalf("candidate must be identified separately from collection: %+v", readiness)
	}
	prodBaseline := uuid.NewString()
	exec(`INSERT INTO eval_production_baselines(id,user_id,evaluation_type,provider,model_id,comparison_fingerprint,
		config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,status,created_at,activated_at)
		VALUES($1,$2,'facts','jev','known-model','known-fingerprint',false,'fixed_condition',$3,$4,7,700,630,.90,'active',$5,$5)`,
		prodBaseline, user, today.AddDate(0, 0, -8).Format(time.DateOnly), today.AddDate(0, 0, -2).Format(time.DateOnly), today.Add(3*time.Hour))
	tr = readTransitions()
	if tr["known-model"].State != "active" || !tr["known-model"].ApprovedBaseline || tr["known-model"].ComparisonStatus != "unknown" {
		t.Fatalf("approval retroactively became comparable: %+v", tr)
	}
	exec(`UPDATE eval_daily_signals SET baseline_id=$2 WHERE user_id=$1 AND model_id='known-model'`, user, prodBaseline)
	tr = readTransitions()
	if tr["known-model"].ComparisonStatus != "comparable" {
		t.Fatalf("recorded comparison missing: %+v", tr)
	}

	// Weighted overall coverage uses only the latest published v3.1 snapshot,
	// ignores duplicate series rows, and excludes unplanned pairs.
	cutoff := today.Add(3 * time.Hour)
	exec(`INSERT INTO eval_pair_day_snapshots(user_id,local_date,as_of) VALUES($1,$2,$3),($1,$2,$4)`,
		user, knownDay.Format(time.DateOnly), cutoff.Add(-time.Hour), cutoff)
	exec(`INSERT INTO eval_evaluator_pair_days_v31(user_id,local_date,as_of,evaluation_type,series_key,metrics,metric_definition_version)
		VALUES($1,$2,$3,'facts','overall','{"aggregation_level":"overall","planned_pairs":5,"valid_pairs":5,"unplanned_valid_pairs":0,"missing_both":0}','v3.1'),
		($1,$2,$4,'facts','overall','{"aggregation_level":"overall","planned_pairs":20,"valid_pairs":3,"unplanned_valid_pairs":100,"missing_both":5}','v3.1'),
		($1,$2,$4,'facts','a','{"aggregation_level":"series","planned_pairs":20,"valid_pairs":3,"unplanned_valid_pairs":100,"missing_both":5}','v3.1')`, user, knownDay.Format(time.DateOnly), cutoff.Add(-time.Hour), cutoff)
	exec(`INSERT INTO eval_evaluator_pair_days(user_id,local_date,as_of,evaluation_type,series_key,metrics)
 VALUES($1,$2,$3,'facts','overall','{"pair_coverage":1}')`, user, knownDay.Format(time.DateOnly), cutoff)
	// A second date with a different denominator must be weighted by planned
	// pairs, and a series/unassigned row must not be counted a second time.
	exec(`INSERT INTO eval_pair_day_snapshots(user_id,local_date,as_of) VALUES($1,$2,$3)`, user, today.Format(time.DateOnly), cutoff)
	exec(`INSERT INTO eval_evaluator_pair_days_v31(user_id,local_date,as_of,evaluation_type,series_key,metrics,metric_definition_version)
		VALUES($1,$2,$3,'facts','overall','{"aggregation_level":"overall","planned_pairs":80,"valid_pairs":77,"missing_a":2,"missing_b":2,"missing_both":1,"unassigned_planned_pairs":3}','v3.1'),
		($1,$2,$3,'facts','unassigned','{"aggregation_level":"unassigned","planned_pairs":3,"valid_pairs":0,"missing_a":2,"missing_b":2,"missing_both":1,"unassigned_planned_pairs":3}','v3.1'),
		($1,$2,$3,'faithfulness','overall','{"aggregation_level":"overall","planned_pairs":0,"valid_pairs":0,"unplanned_valid_pairs":1}','v3.1')`, user, today.Format(time.DateOnly), cutoff)
	detector := find(audit(), "detector_readiness").Evidence.(evalLabAuditDetectorEvidence)
	if len(detector.PairCoverageByKind) != 2 || detector.PairCoverageByKind[0].ObservedDays != 2 || detector.PairCoverageByKind[0].Coverage == nil ||
		*detector.PairCoverageByKind[0].Coverage != .8 || detector.PairCoverageByKind[0].PlannedPairs != 100 || detector.PairCoverageByKind[0].ValidPairs != 80 ||
		detector.PairCoverageByKind[0].MissingBoth != 6 || detector.PairCoverageByKind[0].UnassignedPlannedPairs != 3 || detector.PairCoverageByKind[0].UnplannedValidPairs != 100 ||
		detector.PairCoverageByKind[1].Coverage != nil || detector.PairCoverageByKind[1].UnplannedValidPairs != 1 {
		t.Fatalf("weighted pair coverage mixed definitions or duplicate series: %+v", detector)
	}

}

func TestEvalLabCurrentSeriesRetiresOldModelAndKeepsParallelFingerprints(t *testing.T) {
	ctx, r, user, _ := evaluationV3TestRepo(t)
	old := time.Date(2026, 12, 16, 0, 0, 0, 0, evaluationReportingZone)
	latest := old.AddDate(0, 0, 1)
	asOf := latest.AddDate(0, 0, 1).Add(9 * time.Hour)
	for _, fixture := range []struct {
		model, fp string
		day       time.Time
	}{{"old-model", "old", old}, {"new-model", "gate", latest}, {"new-model", "shadow", latest}} {
		_, err := r.db.Exec(ctx, `INSERT INTO eval_daily_signals(user_id,signal_source,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,local_date,aggregated_at,aggregation_complete,valid_count,pass_count,review_count,sample_count,pass_rate)
		VALUES($1,'production','faithfulness','jev',$2,$3,false,$4::date,$5,true,100,80,20,100,.8)`, user, fixture.model, fixture.fp, fixture.day.Format(time.DateOnly), fixture.day.AddDate(0, 0, 1).Add(3*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := r.listProductionTransitionsAt(ctx, user, old, latest, asOf)
	if err != nil {
		t.Fatal(err)
	}
	current := 0
	for _, row := range rows {
		if row.ModelID == "old-model" && (row.CurrentSeries || row.State != "retired") {
			t.Fatalf("old model still active: %+v", row)
		}
		if row.ModelID == "new-model" && row.CurrentSeries {
			current++
		}
	}
	if current != 2 {
		t.Fatalf("parallel current series omitted: %+v", rows)
	}
}
