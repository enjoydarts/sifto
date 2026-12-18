package repository

import (
	"context"
	"math"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func evaluationV3TestRepo(t *testing.T) (context.Context, *EvaluationLabProductionRepo, string, string) {
	t.Helper()
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	user, source := uuid.NewString(), uuid.NewString()
	if _, err = pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, user, user+"@eval-v3.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user); err != nil {
			t.Error(err)
		}
	})
	if _, err = pool.Exec(ctx, `INSERT INTO sources(id,user_id,url,type) VALUES($1,$2,$3,'rss')`, source, user, "https://example.test/"+source); err != nil {
		t.Fatal(err)
	}
	return ctx, NewEvaluationLabProductionRepo(pool), user, source
}

func TestEvalV3ProductionPairsFourCellsAndUnknownMaterial(t *testing.T) {
	ctx, repo, user, source := evaluationV3TestRepo(t)
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, evaluationReportingZone)
	decisionAt := day.Add(23 * time.Hour)
	cutoff := day.Add(27 * time.Hour)
	_, err := repo.db.Exec(ctx, `
		WITH inputs AS (
			INSERT INTO items(id,source_id,url) SELECT gen_random_uuid(),$1::uuid,'https://example.test/'||$1::text||'/'||n
			FROM generate_series(1,103) n RETURNING id,url
		), routes AS (
			INSERT INTO production_evaluation_routes(user_id,item_id,evaluation_type,trigger_id,attempt_index,routing_attempt_id,decision,decided_at)
			SELECT $2,id,'faithfulness','paired',0,id::text,'continue',$3 FROM inputs RETURNING item_id
		)
		INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,
			confidence_threshold,gate_policy_version,decision,comparison_fingerprint,eval_logical_trigger,eval_material_hash,eval_pair_planned,created_at,updated_at)
		SELECT a.id,'faithfulness',0,p.provider,'test','test',.75,.65,'test',
			CASE WHEN n<=70 OR (provider='d1' AND n BETWEEN 71 AND 80) OR (provider='jev' AND n BETWEEN 81 AND 95) THEN 'accepted' ELSE 'escalated' END,
			p.provider||'-config','paired',CASE WHEN n=103 AND p.provider='jev' THEN 'different' ELSE 'same' END,true,
			$3::timestamptz+CASE WHEN p.provider='jev' THEN interval '2 hours' ELSE interval '0' END,$3::timestamptz+interval '2 hours'
		FROM inputs a JOIN routes r ON a.id=r.item_id
		CROSS JOIN (VALUES ('d1'),('jev')) p(provider)
		CROSS JOIN LATERAL (SELECT regexp_replace(a.url, '^.*/','')::int) indexes(n)
		WHERE NOT (n=101 AND provider='d1') AND NOT (n=102 AND provider='jev')`, source, user, decisionAt)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := repo.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := writeProductionPairDays(ctx, tx, user, day.Format(time.DateOnly), cutoff); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	results, err := repo.ListProductionPairs(ctx, user, day, day)
	if err != nil || len(results) != 3 {
		t.Fatalf("read production pairs: %+v, %v", results, err)
	}
	var got ProductionEvaluatorPairDay
	for _, r := range results {
		switch r.AggregationLevel {
		case "overall":
			got = r
		case "series":
			if r.PlannedPairs != 101 || r.ValidPairs != 100 || r.ComparisonStatus != "comparable" {
				t.Fatalf("series %+v", r)
			}
		case "unassigned":
			if r.PlannedPairs != 2 || r.PairCoverage == nil || *r.PairCoverage != 0 {
				t.Fatalf("unassigned %+v", r)
			}
		}
	}
	if got.BothPass != 70 || got.AOnlyPass != 10 || got.BOnlyPass != 15 || got.BothReview != 5 ||
		got.MissingA != 1 || got.MissingB != 1 || got.UnverifiedMaterial != 1 || got.ValidPairs != 100 ||
		got.DisagreementRate == nil || *got.DisagreementRate != .25 || *got.APassRate != .80 || *got.BPassRate != .85 {
		t.Fatalf("unexpected pair metrics: %+v", got)
	}
}

func TestEvalV3AsOfRevisionAndHigherPassAtLowerCost(t *testing.T) {
	ctx, repo, user, source := evaluationV3TestRepo(t)
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, evaluationReportingZone)
	c1, c2 := day.Add(27*time.Hour), day.Add(28*time.Hour)
	_, err := repo.db.Exec(ctx, `
		WITH article AS (
			INSERT INTO items(source_id,url) VALUES($1,$2) RETURNING id
		)
		INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,confidence_threshold,
			minimum_confidence,dimensions_json,dimension_thresholds_json,gate_policy_version,decision,comparison_fingerprint,created_at,updated_at)
		SELECT id,'facts',0,'jev','test','test',.75,.65,.4,'{"support":{"score":0.7,"confidence":0.4}}','{"support":0.75}',
			'test','escalated','test-fingerprint',$3,$3 FROM article`, source, "https://example.test/"+source, day)
	if err != nil {
		t.Fatal(err)
	}
	write := func(cutoff time.Time) {
		t.Helper()
		tx, err := repo.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := writeProductionDaily(ctx, tx, user, day.Format(time.DateOnly), cutoff); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	write(c1)
	if _, err := repo.db.Exec(ctx, `UPDATE item_quality_evaluations q SET decision='accepted',updated_at=$2
		FROM items i WHERE i.id=q.item_id AND i.source_id=$1`, source, c2); err != nil {
		t.Fatal(err)
	}
	write(c2)
	// Additional identical computations do not move the original cutoff.
	write(c2.Add(time.Hour))
	tx, err := repo.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	initial, recorded, err := loadEvaluationReplayDay(ctx, tx, user, day.Format(time.DateOnly), c1)
	if err != nil || !recorded || len(initial) < 1 {
		t.Fatalf("initial replay = %+v, %v, %v", initial, recorded, err)
	}
	prior := initial[0]
	if prior.Metric != "pass_rate" || prior.Numerator != 0 || prior.Denominator != 1 || prior.Revision != 1 {
		t.Fatalf("initial revision incorporated future data: %+v", prior)
	}
	if initial[1].Metric != "low_confidence_rate" || initial[1].Numerator != 1 || initial[1].Denominator != 1 {
		t.Fatalf("valid confidence measurement was lost: %+v", initial)
	}
	updated, recorded, err := loadEvaluationReplayDay(ctx, tx, user, day.Format(time.DateOnly), c2)
	if err != nil || !recorded || len(updated) < 1 || updated[0].Numerator != 1 || updated[0].Revision != 2 {
		t.Fatalf("updated replay = %+v, %v, %v", updated, recorded, err)
	}
	again, _, err := loadEvaluationReplayDay(ctx, tx, user, day.Format(time.DateOnly), c1)
	if err != nil || !reflect.DeepEqual(again, initial) {
		t.Fatalf("repeated replay differs: %+v, %v", again, err)
	}

	var days []evaluationReplayDay
	for i := 0; i < 9; i++ {
		d := day.AddDate(0, 0, i)
		passes, cost := 60.0, 1.0
		if i >= 7 {
			passes, cost = 85, .8
		}
		days = append(days, evaluationReplayDay{Day: d, Available: d.Add(27 * time.Hour), Data: []evaluationReplayDatum{
			{Kind: "facts", Provider: "d1", Model: "test", Fingerprint: "test", Metric: "pass_rate", Numerator: passes, Denominator: 100},
			{Kind: "all", Provider: "all", Model: "all", Fingerprint: "test", Metric: "execution_day_estimated_cost_usd", Numerator: cost, Denominator: 100},
		}})
	}
	result := replayEvaluationDays(days, day.AddDate(0, 0, 6), day.AddDate(0, 0, 7),
		EvaluationReplayOptions{Minimum: 100, Rules: defaultProductionDetectorRules})
	if len(result) != 2 || result[1].Reason != "pass_rate_large_shift" || result[1].Direction != "up" ||
		result[0].AlertEpisodes != 0 || result[1].Baseline == nil || math.Abs(*result[1].Baseline-.6) > 1e-9 {
		t.Fatalf("cost decline suppressed a production PASS-step alert: %+v", result)
	}
}

func TestEvalV3DetectorSettingsKeepEnabledAndAuditChanges(t *testing.T) {
	ctx, repo, user, _ := evaluationV3TestRepo(t)
	initial, err := repo.ProductionMonitoringSettings(ctx, user)
	if err != nil || initial.Enabled || initial.ProductionDetectorRules != defaultProductionDetectorRules {
		t.Fatalf("default settings: %+v, %v", initial, err)
	}
	enabled := true
	allowance, threshold := .04, .28
	if _, err := repo.UpdateProductionMonitoringSettings(ctx, user, &enabled, nil, nil); err != nil {
		t.Fatal(err)
	}
	updated, err := repo.UpdateProductionMonitoringSettings(ctx, user, nil, &allowance, &threshold)
	if err != nil || !updated.Enabled || updated.Allowance != allowance || updated.Threshold != threshold {
		t.Fatalf("updated settings: %+v, %v", updated, err)
	}
	var changes int
	err = repo.db.QueryRow(ctx, `SELECT count(*) FROM eval_audit WHERE user_id=$1 AND action='production_monitor_setting_changed'
		AND details->>'algorithm_version'='cusum-v1'`, user).Scan(&changes)
	if err != nil || changes != 2 {
		t.Fatalf("settings changes=%d: %v", changes, err)
	}
}

func TestEvalV3RoutingTrackingGapDoesNotRequireBaseline(t *testing.T) {
	ctx, repo, user, _ := evaluationV3TestRepo(t)
	first := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	_, err := repo.db.Exec(ctx, `INSERT INTO eval_daily_signals(user_id,signal_source,local_date,evaluation_type,provider,model_id,
		comparison_fingerprint,config_unknown,unique_routing_attempts,review_requested_count,direct_continue_count,review_dispatched_count,
		review_completed_count,followup_coverage,escalation_requested_rate,sample_count)
		SELECT $1,'production',$2::date+n,'facts','routing','router','routing-fixture',false,100,30,70,
			CASE WHEN n<2 THEN 20 ELSE 30 END, CASE WHEN n<2 THEN 10 ELSE 30 END,
			CASE WHEN n<2 THEN 20.0/30 ELSE 1 END,.30,100 FROM generate_series(0,3) n`, user, first.Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := repo.DetectChanges(ctx, user, first.AddDate(0, 0, i)); err != nil {
			t.Fatal(err)
		}
		points, err := repo.ListChangePoints(ctx, user, first, first.AddDate(0, 0, 3))
		if err != nil || len(points) != 1 || points[0].MetricKey != "escalation_tracking_gap" {
			t.Fatalf("observation %d: %+v, %v", i, points, err)
		}
		want := "open"
		if i == 3 {
			want = "resolved"
		}
		if points[0].State != want || points[0].Evidence["severity"] != "warning" {
			t.Fatalf("observation %d: %+v", i, points[0])
		}
	}
}

func TestEvalV3ReplayKeepsFalseAlarmAndIncidentDelaySeparate(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, evaluationReportingZone)
	incident := start.AddDate(0, 0, 11).Add(10 * time.Hour)
	var days []evaluationReplayDay
	for i := 0; i <= 13; i++ {
		day := start.AddDate(0, 0, i)
		passes, cost := 88.0, 1.0
		switch {
		case i == 7, i >= 11:
			passes = 44
		}
		if i >= 12 {
			cost = 1.55
		}
		days = append(days, evaluationReplayDay{Day: day, Available: day.Add(27 * time.Hour), Data: []evaluationReplayDatum{
			{Kind: "faithfulness", Provider: "d1", Model: "test", Fingerprint: "test", Metric: "pass_rate", Numerator: passes, Denominator: 100},
			{Kind: "all", Provider: "all", Model: "all", Fingerprint: "test", Metric: "execution_day_estimated_cost_usd", Numerator: cost, Denominator: 100},
		}})
	}
	result := replayEvaluationDays(days, start.AddDate(0, 0, 6), start.AddDate(0, 0, 7), EvaluationReplayOptions{
		Minimum: 100, Rules: defaultProductionDetectorRules, IncidentAt: &incident,
	})
	pass := result[1]
	if pass.AlertEpisodes != 2 || pass.PreIncidentAlerts != 1 || pass.PreIncidentValidDays != 4 || pass.AlertsPer30ValidDays == nil || *pass.AlertsPer30ValidDays != 7.5 ||
		pass.FirstDetectedDay != "2026-11-08" || pass.RecoveryDay != "2026-11-10" || pass.DelayHours == nil || *pass.DelayHours != 17 ||
		pass.LeadBeforeCostHours == nil || *pass.LeadBeforeCostHours != 24 {
		t.Fatalf("unexpected replay summary: %+v", pass)
	}
}
