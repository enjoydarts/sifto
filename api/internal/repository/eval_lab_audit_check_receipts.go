package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type evalLabAuditCheckReceiptEvidence struct {
	Expected  int     `json:"expected"`
	Success   int     `json:"success"`
	Skipped   int     `json:"skipped"`
	Failed    int     `json:"failed"`
	Missing   int     `json:"missing_or_unverified"`
	LatestDay *string `json:"latest_day,omitempty"`
}

type evalLabAuditReceiptDetail struct {
	DetectorKind string     `json:"detector_kind"`
	TargetDay    string     `json:"target_day"`
	SeriesKey    *string    `json:"series_key"`
	SignalDayID  *string    `json:"signal_day_id"`
	Revision     int        `json:"signal_revision"`
	BaselineID   *string    `json:"baseline_id"`
	RuleVersion  string     `json:"rule_version"`
	Status       string     `json:"status"`
	Reason       *string    `json:"reason"`
	Attempt      *int       `json:"attempt"`
	StartedAt    *time.Time `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at"`
	AlertEmitted bool       `json:"alert_emitted"`
}

func evalLabAuditProductionReceiptDetails(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow, allowance, threshold float64) ([]evalLabAuditReceiptDetail, bool, error) {
	rows, err := tx.Query(ctx, `WITH eligible AS (
	 SELECT s.id,s.revision,b.id baseline_id,s.local_date,'production_fixed'::text detector_kind,$5::text rule_version
	 FROM eval_daily_signals s JOIN eval_production_baselines b ON b.user_id=s.user_id
	  AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
	  AND b.status='active' AND b.metric_key=CASE WHEN s.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
	 WHERE s.user_id=$1::uuid AND s.signal_source='production' AND s.local_date >= $2::date AND s.local_date < $3::date
	  AND s.aggregated_at<=$4 AND s.local_date>b.period_end
	  AND ((s.provider='routing' AND s.escalation_requested_rate IS NOT NULL AND s.review_requested_count+s.direct_continue_count>=b.minimum_daily_count
	    AND (s.review_requested_count+s.direct_continue_count)::float8/nullif(s.unique_routing_attempts,0)>=.9)
	   OR (s.provider<>'routing' AND s.pass_rate IS NOT NULL AND s.valid_count>=b.minimum_daily_count))
	 UNION ALL
	 SELECT s.id,s.revision,b.id,s.local_date,'production_criterion',$6::text FROM eval_daily_signals s JOIN eval_production_baselines b ON b.user_id=s.user_id
	  AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
	  AND b.status='active' AND b.metric_key='pass_rate'
	 WHERE s.user_id=$1::uuid AND s.signal_source='production' AND s.provider<>'routing' AND s.local_date >= $2::date AND s.local_date < $3::date
	  AND s.aggregated_at<=$4 AND s.local_date>b.period_end AND s.pass_rate IS NOT NULL AND s.valid_count>=b.minimum_daily_count
	), latest AS (SELECT max(local_date) AS day FROM eligible), expected AS (
	 SELECT e.* FROM eligible e JOIN latest l ON l.day=e.local_date
	), details AS (
	 SELECT e.detector_kind,e.local_date::text target_day,r.series_key,e.id::text signal_id,e.revision,e.baseline_id::text,
	  e.rule_version,coalesce(r.status,'missing') status,coalesce(r.reason,'receipt_not_found') reason,
	  CASE WHEN r.completed_at<=$4 THEN r.attempt END attempt,CASE WHEN r.completed_at<=$4 THEN r.started_at END started_at,
	  coalesce(r.first_success_at,r.completed_at) completed_at,
	  (r.first_alert_at IS NOT NULL AND r.first_alert_at<=$4) alert_emitted
	 FROM expected e LEFT JOIN eval_detector_check_receipts r ON r.user_id=$1::uuid AND r.detector_kind=e.detector_kind
	  AND r.signal_day_id=e.id AND r.signal_revision=e.revision AND r.baseline_id=e.baseline_id AND r.rule_version=e.rule_version
		  AND r.target_day=e.local_date AND coalesce(r.first_success_at,r.completed_at)<=$4
	)
	SELECT detector_kind,target_day,series_key,signal_id,revision,baseline_id,rule_version,status,reason,attempt,started_at,completed_at,alert_emitted
	FROM details ORDER BY detector_kind,series_key,signal_id LIMIT 101`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf,
		evalDetectorRuleVersion("cusum-v1", allowance, threshold), evalDetectorRuleVersion("criterion-v1", allowance, threshold))
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	details := make([]evalLabAuditReceiptDetail, 0, 101)
	for rows.Next() {
		var item evalLabAuditReceiptDetail
		if err := rows.Scan(&item.DetectorKind, &item.TargetDay, &item.SeriesKey, &item.SignalDayID, &item.Revision, &item.BaselineID, &item.RuleVersion, &item.Status, &item.Reason, &item.Attempt, &item.StartedAt, &item.CompletedAt, &item.AlertEmitted); err != nil {
			return nil, false, err
		}
		details = append(details, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	truncated := len(details) > 100
	if truncated {
		details = details[:100]
	}
	return details, truncated, nil
}

func evalLabAuditGoldenChecks(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (evalLabAuditCheckReceiptEvidence, error) {
	var e evalLabAuditCheckReceiptEvidence
	due := auditLatestGoldenDue(w.AsOf)
	pairExpected, err := evalLabAuditGoldenPairExpected(ctx, tx, user, due, w.AsOf)
	if err != nil {
		return e, err
	}
	err = tx.QueryRow(ctx, `WITH eligible AS (
	 SELECT id,scheduled_for,experiment_group_id,plan->'manifest'->>'provider' AS provider,aggregate_metrics FROM eval_runs WHERE user_id=$1::uuid AND created_at<=$3
	  AND run_mode='pinned_daily' AND rolling_version_id IS NULL AND status IN ('completed','partial','failed') AND finished_at<=$3
	  AND coalesce((plan->>'full')::boolean,false) AND planned_count=50
	  AND scheduled_for=$2::date
	), latest AS (SELECT max(scheduled_for) AS day FROM eligible), runs AS (
	 SELECT e.* FROM eligible e JOIN latest l ON e.scheduled_for=l.day
	), pair_groups AS (
	 SELECT DISTINCT ON (experiment_group_id) * FROM runs ORDER BY experiment_group_id,(provider='d1') DESC NULLS LAST,id
	), expected AS (
	 SELECT r.id,r.aggregate_metrics,k.kind FROM runs r CROSS JOIN LATERAL unnest(ARRAY[
	  'golden_coverage','golden_fixed','golden_criterion','golden_rolling','golden_hybrid']::text[]) k(kind)
	 UNION ALL
	 SELECT r.id,r.aggregate_metrics,k.kind FROM pair_groups r CROSS JOIN LATERAL unnest(ARRAY['golden_pair','golden_pair_safety']::text[]) k(kind)
	  WHERE $4::boolean
	), checks AS (
	 SELECT kind,aggregate_metrics->'detector_checks'->kind AS value,
	  aggregate_metrics->'detector_checks'->kind->>'status' AS status,
	  aggregate_metrics->'detector_checks'->kind->>'reason' AS reason,
	  aggregate_metrics->'detector_checks'->>'pair_completed_at' AS pair_completed_at FROM expected
	), classified AS (
	 SELECT *,CASE WHEN kind IN ('golden_pair','golden_pair_safety') AND (pair_completed_at IS NULL OR pair_completed_at::timestamptz>$3::timestamptz) THEN false
	  WHEN status='success' THEN true
	  WHEN status='skipped' AND ((kind IN ('golden_fixed','golden_criterion') AND reason IN ('baseline_missing','insufficient_data'))
	   OR (kind='golden_rolling' AND reason IN ('insufficient_history','ineligible','configuration_unknown'))
	   OR (kind='golden_hybrid' AND reason='fixed_or_rolling_not_ready')
	   OR (kind='golden_pair' AND reason IN ('insufficient_data','rolling_descriptive','insufficient_baseline'))) THEN true
	  ELSE false END AS verified FROM checks
	)
	SELECT (SELECT count(*) FROM expected),count(*) FILTER(WHERE status='success' AND verified),count(*) FILTER(WHERE status='skipped' AND verified),
	 count(*) FILTER(WHERE status='failed'),count(*) FILTER(WHERE NOT verified AND status IS DISTINCT FROM 'failed'),(SELECT max(scheduled_for)::text FROM runs) FROM classified`,
		user, due.Format(time.DateOnly), w.AsOf, pairExpected).
		Scan(&e.Expected, &e.Success, &e.Skipped, &e.Failed, &e.Missing, &e.LatestDay)
	return e, err
}

func evalLabAuditCostChecks(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (evalLabAuditCheckReceiptEvidence, error) {
	var e evalLabAuditCheckReceiptEvidence
	matureDay := auditLatestMatureCohort(w.AsOf)
	err := tx.QueryRow(ctx, `WITH purposes AS (
	 SELECT DISTINCT purpose FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid AND status IN ('active','pending_review')
	), snapshots AS (
	 SELECT s.* FROM eval_article_task_cost_daily_snapshots s WHERE s.user_id=$1::uuid AND s.is_current AND s.local_date=$2::date AND s.as_of<=$3
	), checks AS (
	 SELECT s.metric_values->'detector_checks'->k.metric AS value,
	  s.metric_values->'detector_checks'->k.metric->>'status' AS status,
	  s.metric_values->'detector_checks'->k.metric->>'reason' AS reason
	 FROM purposes p CROSS JOIN unnest($4::text[]) k(metric) LEFT JOIN snapshots s ON s.purpose=p.purpose
	), classified AS (
	 SELECT *,status='success' OR (status='skipped' AND nullif(reason,'') IS NOT NULL) AS verified FROM checks
	)
	SELECT (SELECT count(*) FROM checks),count(*) FILTER(WHERE status='success'),count(*) FILTER(WHERE status='skipped' AND verified),
	 count(*) FILTER(WHERE status='failed'),count(*) FILTER(WHERE NOT coalesce(verified,false) AND status IS DISTINCT FROM 'failed'),$2::text
	FROM classified`, user, matureDay.Format(time.DateOnly), w.AsOf, articleTaskMetrics).
		Scan(&e.Expected, &e.Success, &e.Skipped, &e.Failed, &e.Missing, &e.LatestDay)
	return e, err
}

func evalLabAuditGoldenPairExpected(ctx context.Context, tx pgx.Tx, user string, due, asOf time.Time) (bool, error) {
	var expected bool
	slot := time.Date(due.Year(), due.Month(), due.Day(), 3, 0, 0, 0, evaluationReportingZone)
	err := tx.QueryRow(ctx, `WITH latest AS (
	 SELECT details->'schedule' AS schedule FROM eval_audit WHERE user_id=$1::uuid AND action='schedule_saved' AND created_at<$2 AND created_at<=$3
	 ORDER BY created_at DESC,id DESC LIMIT 1
	), targets AS (
	 SELECT t.provider FROM latest l CROSS JOIN LATERAL jsonb_array_elements_text(
	  CASE WHEN jsonb_typeof(l.schedule->'target_version_ids')='array' THEN l.schedule->'target_version_ids' ELSE '[]'::jsonb END) ids(id)
	 JOIN eval_targets t ON t.user_id=$1::uuid AND t.id=ids.id::uuid
	)
	SELECT coalesce(bool_or(provider='d1'),false) AND coalesce(bool_or(provider='jev'),false) FROM targets`, user, slot, asOf).Scan(&expected)
	return expected, err
}

func evalLabAuditProductionPairChecks(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (evalLabAuditCheckReceiptEvidence, error) {
	var e evalLabAuditCheckReceiptEvidence
	err := tx.QueryRow(ctx, `WITH day AS (
	 SELECT max(local_date) AS day FROM eval_pair_day_snapshots WHERE user_id=$1::uuid AND local_date >= $2::date AND local_date < $3::date AND as_of<=$4
	), latest AS (
	 SELECT local_date,max(as_of) AS as_of FROM eval_pair_day_snapshots WHERE user_id=$1::uuid AND local_date <= (SELECT day FROM day) AND as_of<=$4 GROUP BY local_date
	), pair_days AS (
	 SELECT p.* FROM eval_evaluator_pair_days_v31 p JOIN latest l USING(local_date,as_of) WHERE p.user_id=$1::uuid
	), eligible AS (
	 SELECT d.evaluation_type,d.series_key,a.id::text a_id,b.id::text b_id,pb.id::text pair_baseline_id,
	  ('production-pair:v3.1:'||d.evaluation_type||':'||d.series_key||':'||a.id::text||':'||b.id::text) receipt_series
	 FROM pair_days d JOIN pair_days y ON y.user_id=d.user_id AND y.evaluation_type=d.evaluation_type AND y.series_key=d.series_key AND y.local_date=d.local_date-1
	 JOIN eval_production_baselines a ON a.user_id=d.user_id AND a.status='active' AND a.activated_at<=$4 AND a.approved_by IS NOT NULL AND a.baseline_kind='fixed_condition' AND a.metric_key='pass_rate' AND NOT a.config_unknown
	  AND a.evaluation_type=d.evaluation_type AND a.provider='d1' AND a.model_id=d.metrics->>'a_model' AND a.comparison_fingerprint=d.metrics->>'a_fingerprint'
	 JOIN eval_production_baselines b ON b.user_id=d.user_id AND b.status='active' AND b.activated_at<=$4 AND b.approved_by IS NOT NULL AND b.baseline_kind='fixed_condition' AND b.metric_key='pass_rate' AND NOT b.config_unknown
	  AND b.evaluation_type=d.evaluation_type AND b.provider='jev' AND b.model_id=d.metrics->>'b_model' AND b.comparison_fingerprint=d.metrics->>'b_fingerprint'
	 LEFT JOIN eval_production_pair_baselines pb ON pb.user_id=d.user_id AND pb.evaluation_type=d.evaluation_type AND pb.series_key=d.series_key
	  AND pb.a_baseline_id=a.id AND pb.b_baseline_id=b.id AND pb.status='active' AND pb.reviewed_at<=$4
	 CROSS JOIN LATERAL (SELECT count(*) days FROM pair_days p WHERE p.user_id=d.user_id AND p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key
	  AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND least(a.period_end,b.period_end) AND p.metrics->>'comparison_status'='comparable') ref
	 WHERE d.local_date=(SELECT day FROM day) AND ((ref.days>=7 AND d.local_date-1>greatest(a.period_end,b.period_end)) OR (pb.id IS NOT NULL AND d.local_date-1>pb.period_end))
	  AND d.metrics->>'comparison_status'='comparable' AND y.metrics->>'comparison_status'='comparable'
	), matched AS (
	 SELECT e.*,r.status FROM eligible e LEFT JOIN eval_detector_check_receipts r ON r.user_id=$1::uuid AND r.detector_kind='production_pair'
	  AND r.series_key=e.receipt_series AND r.baseline_id IS NOT DISTINCT FROM e.pair_baseline_id::uuid AND r.signal_day_id IS NULL
	  AND r.rule_version='paired-v3.1' AND r.target_day=(SELECT day FROM day)
	  AND coalesce(r.first_success_at,r.completed_at)<=$4
	)
	SELECT count(*),count(*) FILTER(WHERE status='success'),count(*) FILTER(WHERE status='skipped'),count(*) FILTER(WHERE status='failed'),count(*) FILTER(WHERE status IS NULL),
	 (SELECT day::text FROM day) FROM matched`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).
		Scan(&e.Expected, &e.Success, &e.Skipped, &e.Failed, &e.Missing, &e.LatestDay)
	return e, err
}

func evalLabAuditPairCandidateCounts(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (pending, active, rejected, ready, eligible int, err error) {
	err = tx.QueryRow(ctx, `WITH latest AS (
	 SELECT local_date,max(as_of) as_of FROM eval_pair_day_snapshots WHERE user_id=$1::uuid
	  AND local_date >= $2::date AND local_date < $3::date AND as_of<=$4 GROUP BY local_date ORDER BY local_date DESC LIMIT 1
	), current_day AS (SELECT local_date FROM latest), pair_days AS (
	 SELECT p.* FROM eval_evaluator_pair_days_v31 p JOIN eval_pair_day_snapshots s ON s.user_id=p.user_id AND s.local_date=p.local_date AND s.as_of=p.as_of
	 WHERE p.user_id=$1::uuid AND p.as_of<=$4 AND p.local_date<=(SELECT local_date FROM current_day)
	  AND p.as_of=(SELECT max(s2.as_of) FROM eval_pair_day_snapshots s2 WHERE s2.user_id=p.user_id AND s2.local_date=p.local_date AND s2.as_of<=$4)
	), current AS (
	 SELECT d.* FROM pair_days d JOIN latest l USING(local_date,as_of) WHERE d.metrics->>'aggregation_level'='series'
	), ready AS (
	 SELECT d.evaluation_type,d.series_key,a.id a_id,b.id b_id,
	  (SELECT count(*) FROM pair_days p WHERE p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND least(a.period_end,b.period_end) AND p.metrics->>'comparison_status'='comparable')>=7 legacy_ready,
	  (SELECT count(*) FROM pair_days p WHERE p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND (SELECT local_date FROM current_day) AND p.metrics->>'comparison_status'='comparable')>=7
	   AND coalesce((SELECT sum((p.metrics->>'valid_pairs')::int) FROM pair_days p WHERE p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND (SELECT local_date FROM current_day) AND p.metrics->>'comparison_status'='comparable'),0)>=700 candidate_ready
	 FROM current d
	 JOIN eval_production_baselines a ON a.user_id=d.user_id AND a.status='active' AND a.activated_at<=$4 AND a.approved_by IS NOT NULL
	  AND a.provider='d1' AND a.metric_key='pass_rate' AND a.baseline_kind='fixed_condition' AND NOT a.config_unknown
	  AND a.evaluation_type=d.evaluation_type AND a.model_id=d.metrics->>'a_model' AND a.comparison_fingerprint=d.metrics->>'a_fingerprint'
	 JOIN eval_production_baselines b ON b.user_id=d.user_id AND b.status='active' AND b.activated_at<=$4 AND b.approved_by IS NOT NULL
	  AND b.provider='jev' AND b.metric_key='pass_rate' AND b.baseline_kind='fixed_condition' AND NOT b.config_unknown
	  AND b.evaluation_type=d.evaluation_type AND b.model_id=d.metrics->>'b_model' AND b.comparison_fingerprint=d.metrics->>'b_fingerprint'
	 WHERE d.metrics->>'comparison_status'='comparable'
	), attached AS (
	 SELECT r.*,pb.status FROM ready r LEFT JOIN eval_production_pair_baselines pb ON pb.user_id=$1::uuid AND pb.evaluation_type=r.evaluation_type
	  AND pb.series_key=r.series_key AND pb.a_baseline_id=r.a_id AND pb.b_baseline_id=r.b_id
	  AND pb.created_at<=$4 AND (pb.status='pending_review' OR pb.reviewed_at<=$4)
	)
	SELECT count(DISTINCT (evaluation_type,series_key)) FILTER(WHERE status='pending_review'),count(DISTINCT (evaluation_type,series_key)) FILTER(WHERE status='active'),
	 count(DISTINCT (evaluation_type,series_key)) FILTER(WHERE status='rejected'),
	 count(DISTINCT (evaluation_type,series_key)) FILTER(WHERE legacy_ready OR status='active'),
	 count(DISTINCT (evaluation_type,series_key)) FILTER(WHERE candidate_ready AND NOT legacy_ready) FROM attached`,
		user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).Scan(&pending, &active, &rejected, &ready, &eligible)
	return pending, active, rejected, ready, eligible, err
}
