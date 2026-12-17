package repository

import (
	"context"
	"time"
)

func (r *EvaluationLabProductionRepo) detectReviewWorkloadChanges(ctx context.Context, user string, day, cutoff time.Time) error {
	localDay := day.In(evaluationReportingZone)
	date := localDay.Format(time.DateOnly)
	if date >= cutoff.In(evaluationReportingZone).Format(time.DateOnly) {
		return nil
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sifto-production-eval:' || $1::text,0))`, user); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, productionWorkloadComparison+`,
		consecutive AS (
			SELECT current.*,previous.local_date AS start_day,previous.articles AS previous_articles,
				previous.logs AS previous_logs,previous.logs_per_100_articles AS previous_value,
				'production:review-workload:'||current.baseline_id::text AS series_key
			FROM reported current JOIN reported previous ON previous.kind=current.kind
				AND previous.local_date=current.local_date-1
			WHERE current.local_date=$3::date AND current.comparison_status='eligible'
				AND previous.comparison_status='eligible' AND current.shift=previous.shift
		), shifts AS (
			SELECT *,jsonb_build_object(
				'severity','warning','reason_code','review_workload_shift','provider',$5::text,
				'evaluation_type',kind,'metric_key',$7::text,'metric_unit','logs_per_100_articles',
				'baseline_id',baseline_id,'baseline_days',day_count,
				'baseline_summarized_articles',baseline_articles,'baseline_detailed_review_logs',baseline_logs,
				'baseline_logs_per_100_articles',baseline_value,'current_logs_per_100_articles',logs_per_100_articles,
				'delta_logs_per_100_articles',delta,'minimum_daily_articles',minimum_daily_articles,'threshold_logs_per_100_articles',10,
				'observed_local_date',local_date,'summarized_articles',articles,'detailed_review_logs',logs,'occurrence_count',1,
				'previous_local_date',start_day,'previous_summarized_articles',previous_articles,'previous_detailed_review_logs',previous_logs,
				'previous_logs_per_100_articles',previous_value,'observation_as_of',$4::timestamptz,'detection_delay_days',1,
				'investigation_factors',jsonb_build_array('configuration_change','article_composition','processing_failure')
			) AS evidence
			FROM consecutive WHERE shift
		), refreshed AS (
			UPDATE eval_change_points p SET evidence_snapshot=p.evidence_snapshot||jsonb_build_object(
				'last_observed_local_date',s.local_date,'last_observed_logs_per_100_articles',s.logs_per_100_articles,
				'occurrence_count',coalesce((p.evidence_snapshot->>'occurrence_count')::int,1)+1)
			FROM shifts s WHERE p.user_id=$1 AND p.series_key=s.series_key AND p.metric_key='review_workload_shift'
				AND NOT (p.evidence_snapshot ? 'recovery_local_date')
				AND coalesce(p.evidence_snapshot->>'last_observed_local_date',p.evidence_snapshot->>'observed_local_date')::date<s.local_date
		), recovered AS (
			UPDATE eval_change_points p SET state='resolved',
				state_updated_at=CASE WHEN p.state='resolved' THEN p.state_updated_at ELSE now() END,
				state_reason=CASE WHEN p.state='resolved' THEN p.state_reason ELSE 'two eligible days below the review workload shift threshold' END,
				evidence_snapshot=p.evidence_snapshot||jsonb_build_object('recovery_local_date',c.local_date)
			FROM consecutive c WHERE p.user_id=$1 AND p.series_key=c.series_key AND p.metric_key='review_workload_shift'
				AND NOT c.shift AND NOT (p.evidence_snapshot ? 'recovery_local_date')
				AND coalesce(p.evidence_snapshot->>'last_observed_local_date',p.evidence_snapshot->>'observed_local_date')::date<c.start_day
		)
		INSERT INTO eval_change_points(user_id,signal_source,series_key,metric_key,baseline_id,detector_version,
			algorithm,direction,suspected_start_day,sample_count,evidence_snapshot,dedupe_key)
		SELECT $1,'production',s.series_key,'review_workload_shift',s.baseline_id,$6,'step','up',s.start_day,
			s.articles,s.evidence,$1::uuid::text||':'||s.series_key||':'||s.start_day::text
		FROM shifts s WHERE NOT EXISTS (
			SELECT 1 FROM eval_change_points p WHERE p.user_id=$1 AND p.series_key=s.series_key
				AND p.metric_key='review_workload_shift' AND (
					p.state<>'resolved' OR p.suspected_start_day>=s.start_day
					OR NOT (p.evidence_snapshot ? 'recovery_local_date')
					OR (p.evidence_snapshot->>'recovery_local_date')::date>=s.start_day
				)
		)
		ON CONFLICT(dedupe_key) DO NOTHING`, user, localDay.AddDate(0, 0, -1).Format(time.DateOnly), date, cutoff,
		reviewWorkloadProvider, reviewWorkloadVersion, reviewWorkloadMetric, reviewWorkloadMinArticles)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
