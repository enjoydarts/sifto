package repository

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProductionBaselineDetectsPassRateCriterionAndRouteSteps(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open evaluation lab test database: %v", err)
	}
	t.Cleanup(pool.Close)
	userID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, userID, userID+"@eval-lab-production.test"); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, userID) })
	repo := NewEvaluationLabProductionRepo(pool)
	loc := time.FixedZone("JST", 9*60*60)
	firstDay := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	faithfulnessFingerprint := "unknown:faithfulness-test"
	seedSignal := func(day time.Time, passCount, lowCount, requested int) {
		t.Helper()
		criteria, _ := json.Marshal(map[string]any{"source_support": map[string]any{"count": 100, "threshold_count": 100, "low_count": lowCount, "low_rate": float64(lowCount) / 100}})
		valid := 100
		if _, err := pool.Exec(ctx, `INSERT INTO eval_daily_signals(
		 user_id,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,
		 valid_count,pass_count,review_count,error_count,pass_rate,criterion_distribution,sample_count,revision,
		 unique_routing_attempts,review_requested_count,direct_continue_count,review_dispatched_count,review_completed_count,followup_coverage,
		 escalation_requested_rate,escalation_dispatched_rate,escalation_completed_rate
		 ) VALUES($1,'production',$2,'Asia/Tokyo','faithfulness','jev','jev-test',$3,true,$4,$5,$6,0,$7,$8,$4,1,
		 $4,$9,$10,$9,$9,1.0,$11,$12,$13)`, userID, day, faithfulnessFingerprint, valid, passCount, valid-passCount, float64(passCount)/100, criteria, requested, valid-requested, float64(requested)/100, 1.0, 1.0); err != nil {
			t.Fatalf("insert model signal: %v", err)
		}
		routingCriteria := []byte(`{}`)
		if _, err := pool.Exec(ctx, `INSERT INTO eval_daily_signals(
		 user_id,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,
		 valid_count,pass_count,review_count,error_count,criterion_distribution,sample_count,revision,
		 unique_routing_attempts,review_requested_count,direct_continue_count,review_dispatched_count,review_completed_count,followup_coverage,
		 escalation_requested_rate,escalation_dispatched_rate,escalation_completed_rate
		 ) VALUES($1,'production',$2,'Asia/Tokyo','faithfulness','routing','routing-v1','unknown:routing',true,
		 0,0,0,0,$3,100,1,100,$4,100-$4,$4,$4,1.0,$5,1.0,1.0)`, userID, day, routingCriteria, requested, float64(requested)/100); err != nil {
			t.Fatalf("insert routing signal: %v", err)
		}
	}
	for offset := 0; offset < 7; offset++ {
		seedSignal(firstDay.AddDate(0, 0, offset), 89, 4, 35)
	}
	criteria := DefaultProductionBaselineCriteria()
	baselineID, err := repo.CreateBaselineCandidate(ctx, userID, "faithfulness", "jev", "jev-test", faithfulnessFingerprint, firstDay, firstDay.AddDate(0, 0, 6), &userID, criteria)
	if err != nil {
		t.Fatalf("create evaluator baseline candidate: %v", err)
	}
	if err := repo.ApproveBaseline(ctx, userID, baselineID, &userID, "reviewed historical production window"); err != nil {
		t.Fatalf("approve evaluator baseline: %v", err)
	}
	routeBaselineID, err := repo.CreateBaselineCandidate(ctx, userID, "faithfulness", "routing", "routing-v1", "unknown:routing", firstDay, firstDay.AddDate(0, 0, 6), &userID, criteria)
	if err != nil {
		t.Fatalf("create route baseline candidate: %v", err)
	}
	if err := repo.ApproveBaseline(ctx, userID, routeBaselineID, &userID, "reviewed route history"); err != nil {
		t.Fatalf("approve route baseline: %v", err)
	}
	observedDay := firstDay.AddDate(0, 0, 7)
	seedSignal(observedDay, 44, 31, 57)
	if err := repo.DetectChanges(ctx, userID, observedDay); err != nil {
		t.Fatalf("detect production changes: %v", err)
	}
	if err := repo.DetectChanges(ctx, userID, observedDay); err != nil {
		t.Fatalf("repeat production detection: %v", err)
	}
	points, err := repo.ListChangePoints(ctx, userID, observedDay, observedDay)
	if err != nil {
		t.Fatalf("list production changes: %v", err)
	}
	wanted := map[string]bool{"pass_rate_large_shift": false, "criterion_low_score_step": false, "escalation_requested_rate_large_shift": false}
	for _, point := range points {
		if _, ok := wanted[point.MetricKey]; ok {
			wanted[point.MetricKey] = true
			if point.ConfidenceStatus != "inconclusive" {
				t.Errorf("unknown historical configuration reported confidence %q", point.ConfidenceStatus)
			}
		}
	}
	for metric, found := range wanted {
		if !found {
			t.Errorf("missing change point %q in %#v", metric, points)
		}
	}
	var fixedChecks, criterionChecks, alertingChecks, retriedChecks int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE detector_kind='production_fixed'),
	 count(*) FILTER (WHERE detector_kind='production_criterion'),count(*) FILTER (WHERE first_alert_at IS NOT NULL),
	 count(*) FILTER (WHERE detector_kind='production_fixed' AND attempt=2)
	 FROM eval_detector_check_receipts WHERE user_id=$1::uuid AND target_day=$2::date AND status='success'`, userID, observedDay).Scan(&fixedChecks, &criterionChecks, &alertingChecks, &retriedChecks); err != nil {
		t.Fatalf("read detector check receipts: %v", err)
	}
	if fixedChecks != 2 || criterionChecks != 1 || alertingChecks < 1 || retriedChecks != 2 {
		t.Errorf("detector receipts fixed=%d criterion=%d first-alert=%d retried=%d, want 2/1/at-least-1/2", fixedChecks, criterionChecks, alertingChecks, retriedChecks)
	}
}
