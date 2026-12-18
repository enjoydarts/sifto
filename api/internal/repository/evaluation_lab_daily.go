package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var evaluationReportingZone = time.FixedZone("Asia/Tokyo", 9*60*60)

// Both nightly persistence and the read-only replay use the same reduction.
// Updated records that were unavailable at the cutoff must not appear in a replay.
const productionDailyRowsSQL = `
	WITH evaluations AS (
		SELECT q.*,
			COALESCE(q.comparison_fingerprint,'unknown:'||md5(q.kind||':'||q.provider||':'||q.model||':'||q.gate_policy_version)) AS series
		FROM item_quality_evaluations q JOIN items i ON i.id=q.item_id JOIN sources s ON s.id=i.source_id
		WHERE s.user_id=$1::uuid
		  AND q.created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
		  AND q.created_at < (($2::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		  AND q.updated_at <= $3::timestamptz
	), outcomes AS (
		SELECT kind,provider,model,series,
			bool_or(comparison_fingerprint IS NULL) AS config_unknown,
			jsonb_build_object('dataset_version_id',NULL,'dataset_hash',NULL,'gate_policy_version',min(gate_policy_version),
				'requested_model',min(requested_model),'prompt_hash',min(prompt_hash),'rubric_hash',min(rubric_hash),
				'format_hash',min(format_hash),'decision_rules_hash',min(decision_rules_hash),'execution_config_hash',min(execution_config_hash),
				'hash_schema_version',CASE WHEN bool_or(comparison_fingerprint IS NULL) THEN NULL ELSE 'sha256-canonical-json-v1' END) AS configuration,
			count(*) FILTER (WHERE decision IN ('accepted','escalated'))::int AS valid_count,
			count(*) FILTER (WHERE decision='accepted')::int AS pass_count,
			count(*) FILTER (WHERE decision='escalated')::int AS review_count,
			count(*) FILTER (WHERE decision='error')::int AS error_count,
			count(*) FILTER (WHERE escalation_reason IN ('low_score','low_dimension_score','low_confidence','critical_dimension_low'))::int AS low_score_count,
			count(*) FILTER (WHERE decision IN ('accepted','escalated') AND minimum_confidence BETWEEN 0 AND 1
				AND jsonb_path_exists(dimensions_json,'$.*.confidence ? (@.type() == "number")'))::int AS confidence_count,
			count(*) FILTER (WHERE decision IN ('accepted','escalated') AND minimum_confidence BETWEEN 0 AND 1
				AND jsonb_path_exists(dimensions_json,'$.*.confidence ? (@.type() == "number")')
				AND minimum_confidence < confidence_threshold)::int AS low_confidence_count,
			avg(estimated_cost_usd) FILTER (WHERE decision IN ('accepted','escalated')) AS avg_cost
		FROM evaluations GROUP BY 1,2,3,4
	), samples AS (
		SELECT e.kind,e.provider,e.model,e.series,k.key,
			CASE WHEN jsonb_typeof(e.dimensions_json->k.key->'score')='number'
				THEN (e.dimensions_json->k.key->>'score')::float8 END AS score,
			CASE WHEN jsonb_typeof(e.dimension_thresholds_json->k.key)='number'
				THEN (e.dimension_thresholds_json->>k.key)::float8 END AS threshold
		FROM evaluations e
		CROSS JOIN LATERAL jsonb_object_keys(e.dimensions_json || e.dimension_thresholds_json) k(key)
		WHERE e.decision IN ('accepted','escalated')
	), stats AS (
		SELECT kind,provider,model,series,key,
			count(score) FILTER (WHERE score BETWEEN 0 AND 1)::int AS n,
			count(score) FILTER (WHERE score NOT BETWEEN 0 AND 1)::int AS invalid,
			avg(score) FILTER (WHERE score BETWEEN 0 AND 1) AS mean_score,
			stddev_pop(score) FILTER (WHERE score BETWEEN 0 AND 1) AS stddev,
			percentile_cont(ARRAY[0.10,0.25,0.50,0.75,0.90]) WITHIN GROUP (ORDER BY score)
				FILTER (WHERE score BETWEEN 0 AND 1) AS p,
			count(*) FILTER (WHERE threshold BETWEEN 0 AND 1 AND score BETWEEN 0 AND 1)::int AS threshold_count,
			count(*) FILTER (WHERE threshold BETWEEN 0 AND 1 AND score BETWEEN 0 AND 1 AND score < threshold)::int AS low_count,
			CASE WHEN min(threshold)=max(threshold) THEN min(threshold) END AS threshold,
			ARRAY[
				count(*) FILTER (WHERE score>=0 AND score<.1),count(*) FILTER (WHERE score>=.1 AND score<.2),
				count(*) FILTER (WHERE score>=.2 AND score<.3),count(*) FILTER (WHERE score>=.3 AND score<.4),
				count(*) FILTER (WHERE score>=.4 AND score<.5),count(*) FILTER (WHERE score>=.5 AND score<.6),
				count(*) FILTER (WHERE score>=.6 AND score<.7),count(*) FILTER (WHERE score>=.7 AND score<.8),
				count(*) FILTER (WHERE score>=.8 AND score<.9),count(*) FILTER (WHERE score>=.9 AND score<=1)
			] AS bins
		FROM samples GROUP BY 1,2,3,4,5
	), criteria AS (
		SELECT o.kind,o.provider,o.model,o.series,
			jsonb_object_agg(s.key,jsonb_build_object('criterion_id',s.key,'rubric_hash',o.configuration->'rubric_hash',
				'scale',CASE WHEN s.invalid=0 AND s.n>0 THEN '0..1' END,'count',s.n,'missing_count',greatest(o.valid_count-s.n,0),
				'missing_rate',greatest(o.valid_count-s.n,0)::float8/nullif(o.valid_count,0),
				'mean',s.mean_score,'p10',s.p[1],'p25',s.p[2],'median',s.p[3],'p75',s.p[4],'p90',s.p[5],
				'stddev',s.stddev,'iqr',s.p[4]-s.p[2],'histogram',CASE WHEN s.invalid=0 THEN s.bins END,
				'threshold',s.threshold,'threshold_count',s.threshold_count,'low_count',s.low_count,
				'low_rate',s.low_count::float8/nullif(s.threshold_count,0))) AS criterion_distribution
		FROM outcomes o JOIN stats s USING (kind,provider,model,series) GROUP BY 1,2,3,4
	), evaluator_reasons AS (
		SELECT kind,provider,model,series,jsonb_object_agg(reason,n) AS reasons
		FROM (SELECT kind,provider,model,series,coalesce(escalation_reason,'unknown') AS reason,count(*) AS n
			FROM evaluations WHERE decision<>'accepted' GROUP BY 1,2,3,4,5) e GROUP BY 1,2,3,4
	), route_events AS (
		SELECT r.*,coalesce(r.routing_config_hash,'unknown:routing') AS series
		FROM production_evaluation_routes r WHERE r.user_id=$1::uuid
		  AND r.decided_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
		  AND r.decided_at < (($2::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		  AND r.decided_at <= $3::timestamptz
	), routes AS (
		SELECT evaluation_type AS kind,series,bool_or(routing_config_hash IS NULL) AS config_unknown,
			count(*)::int AS route_total,
			count(*) FILTER (WHERE decision='review_requested')::int AS requested,
			count(*) FILTER (WHERE decision='continue')::int AS continued,
			count(*) FILTER (WHERE decision='error')::int AS route_errors,
			count(*) FILTER (WHERE decision='unknown')::int AS route_unknown,
			count(*) FILTER (WHERE decision='review_requested' AND dispatched_at <= $3::timestamptz)::int AS dispatched,
			count(*) FILTER (WHERE decision='review_requested' AND completed_at <= $3::timestamptz AND completion_status='completed')::int AS completed
		FROM route_events GROUP BY 1,2
	), route_reasons AS (
		SELECT kind,series,jsonb_object_agg(reason,n) AS reasons
		FROM (SELECT evaluation_type AS kind,series,coalesce(decision_reason,'unknown') AS reason,count(*) AS n
			FROM route_events WHERE decision='review_requested' GROUP BY 1,2,3) r GROUP BY 1,2
	), production_rows AS (
		SELECT o.*,coalesce(c.criterion_distribution,'{}'::jsonb) AS criterion_distribution,
			coalesce(er.reasons,'{}'::jsonb) AS reasons,0 AS route_total,0 AS requested,0 AS continued,
			0 AS route_errors,0 AS route_unknown,0 AS dispatched,0 AS completed
		FROM outcomes o LEFT JOIN criteria c USING (kind,provider,model,series)
		LEFT JOIN evaluator_reasons er USING (kind,provider,model,series)
		UNION ALL
		SELECT r.kind,'routing','routing-v1',r.series,r.config_unknown,
			jsonb_build_object('routing_config_hash',CASE WHEN r.config_unknown THEN NULL ELSE r.series END),
			0,0,0,0,0,0,0,NULL::float8,'{}'::jsonb,coalesce(rr.reasons,'{}'::jsonb),
			r.route_total,r.requested,r.continued,r.route_errors,r.route_unknown,r.dispatched,r.completed
		FROM routes r LEFT JOIN route_reasons rr USING (kind,series)
	)`

func (r *EvaluationLabProductionRepo) AggregateDay(ctx context.Context, userID string, day time.Time) error {
	return r.aggregateDayAsOf(ctx, userID, day, time.Now(), false)
}

func (r *EvaluationLabProductionRepo) aggregateDayAsOf(ctx context.Context, userID string, day, cutoff time.Time, allowLegacyPairReaggregation bool) error {
	localDay := day.In(evaluationReportingZone).Format(time.DateOnly)
	if localDay >= cutoff.In(evaluationReportingZone).Format(time.DateOnly) {
		return fmt.Errorf("production aggregation requires a completed JST date")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sifto-production-eval:' || $1::text,0))`, userID); err != nil {
		return err
	}
	if err = writeProductionDaily(ctx, tx, userID, localDay, cutoff); err != nil {
		return err
	}
	// The periodic late-arrival window continues to refresh v3.1 days.
	// Historical v3 publications require an explicit administrator backfill.
	var legacyOnly bool
	if !allowLegacyPairReaggregation {
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eval_evaluator_pair_days WHERE user_id=$1 AND local_date=$2::date AND metric_definition_version='v3')
        AND NOT EXISTS(SELECT 1 FROM eval_pair_day_snapshots WHERE user_id=$1 AND local_date=$2::date)`, userID, localDay).Scan(&legacyOnly)
		if err != nil {
			return err
		}
	}
	if !legacyOnly {
		if err = writeProductionPairDays(ctx, tx, userID, localDay, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func writeProductionDaily(ctx context.Context, tx pgx.Tx, userID, localDay string, cutoff time.Time) error {
	_, err := tx.Exec(ctx, productionDailyRowsSQL+`
		INSERT INTO eval_daily_signals(
			user_id,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,configuration,
			valid_count,pass_count,review_count,error_count,pass_rate,low_score_count,low_score_rate,criterion_distribution,
			unique_routing_attempts,review_requested_count,direct_continue_count,routing_error_count,routing_unknown_count,
			review_dispatched_count,review_completed_count,escalation_requested_rate,escalation_dispatched_rate,escalation_completed_rate,
			followup_coverage,avg_cost_usd,sample_count,aggregated_at,confidence_sample_count,low_confidence_count,decision_reasons
		)
		SELECT $1::uuid,'production',$2::date,'Asia/Tokyo',kind,provider,model,series,config_unknown,configuration,
			valid_count,pass_count,review_count,error_count,pass_count::float8/nullif(valid_count,0),
			low_score_count,low_score_count::float8/nullif(valid_count,0),criterion_distribution,
			route_total,requested,continued,route_errors,route_unknown,dispatched,completed,
			requested::float8/nullif(requested+continued,0),dispatched::float8/nullif(requested,0),
			completed::float8/nullif(dispatched,0),dispatched::float8/nullif(requested,0),avg_cost,
			CASE WHEN provider='routing' THEN route_total ELSE valid_count END,$3,confidence_count,low_confidence_count,reasons
		FROM production_rows
		ON CONFLICT(user_id,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint)
		DO UPDATE SET valid_count=EXCLUDED.valid_count,pass_count=EXCLUDED.pass_count,review_count=EXCLUDED.review_count,
			error_count=EXCLUDED.error_count,pass_rate=EXCLUDED.pass_rate,low_score_count=EXCLUDED.low_score_count,
			low_score_rate=EXCLUDED.low_score_rate,criterion_distribution=EXCLUDED.criterion_distribution,
			configuration=EXCLUDED.configuration,unique_routing_attempts=EXCLUDED.unique_routing_attempts,review_requested_count=EXCLUDED.review_requested_count,
			direct_continue_count=EXCLUDED.direct_continue_count,routing_error_count=EXCLUDED.routing_error_count,routing_unknown_count=EXCLUDED.routing_unknown_count,
			review_dispatched_count=EXCLUDED.review_dispatched_count,review_completed_count=EXCLUDED.review_completed_count,
			escalation_requested_rate=EXCLUDED.escalation_requested_rate,escalation_dispatched_rate=EXCLUDED.escalation_dispatched_rate,
			escalation_completed_rate=EXCLUDED.escalation_completed_rate,followup_coverage=EXCLUDED.followup_coverage,
			avg_cost_usd=EXCLUDED.avg_cost_usd,sample_count=EXCLUDED.sample_count,aggregated_at=EXCLUDED.aggregated_at,
			confidence_sample_count=EXCLUDED.confidence_sample_count,low_confidence_count=EXCLUDED.low_confidence_count,
			decision_reasons=EXCLUDED.decision_reasons
		WHERE eval_daily_signals.aggregated_at<=EXCLUDED.aggregated_at`, userID, localDay, cutoff)
	return err
}

const productionRoutingCoverage = `SELECT id,local_date,unique_routing_attempts,review_requested_count,review_dispatched_count,review_completed_count,
		(review_requested_count+direct_continue_count)::float8/unique_routing_attempts AS decision_coverage,followup_coverage,
		'production:routing-coverage:'||md5(evaluation_type||':'||comparison_fingerprint) AS series_key
	FROM eval_daily_signals WHERE user_id=$1 AND local_date BETWEEN $2::date-1 AND $2::date
		AND provider='routing' AND aggregation_complete AND unique_routing_attempts>=100`

func detectEscalationTrackingGaps(ctx context.Context, tx pgx.Tx, userID, day string) error {
	const insufficient = `(decision_coverage<.9 OR (review_requested_count>=10 AND coalesce(followup_coverage,0)<.9)
		OR review_dispatched_count>review_requested_count OR review_completed_count>review_dispatched_count)`
	_, err := tx.Exec(ctx, `WITH observations AS (`+productionRoutingCoverage+`), gaps AS (
		SELECT *,jsonb_build_object('severity','warning','reason_code','escalation_tracking_gap','observed_local_date',local_date,
			'decision_coverage',decision_coverage,'followup_coverage',followup_coverage,'requested_count',review_requested_count,
			'dispatched_count',review_dispatched_count,'completed_count',review_completed_count) AS evidence
		FROM observations WHERE local_date=$2::date AND `+insufficient+`
	), updated AS (
		UPDATE eval_change_points c SET evidence_snapshot=c.evidence_snapshot||g.evidence,post_rate=g.decision_coverage,
			sample_count=g.unique_routing_attempts,data_gap=true FROM gaps g
		WHERE c.user_id=$1 AND c.series_key=g.series_key AND c.metric_key='escalation_tracking_gap' AND c.state<>'resolved'
		  AND (c.evidence_snapshot->>'observed_local_date')::date<=g.local_date RETURNING c.series_key
	)
	INSERT INTO eval_change_points(user_id,series_key,signal_source,metric_key,detector_version,algorithm,direction,suspected_start_day,
		signal_day_id,pre_rate,post_rate,sample_count,evidence_snapshot,data_gap,confidence_status,dedupe_key)
	SELECT $1,g.series_key,'production','escalation_tracking_gap','routing-coverage-v1','coverage','down',g.local_date,g.id,.9,
		g.decision_coverage,g.unique_routing_attempts,g.evidence,true,'inconclusive',$1::text||':'||g.series_key||':'||g.local_date::text
	FROM gaps g WHERE NOT EXISTS (SELECT 1 FROM updated u WHERE u.series_key=g.series_key)
	AND NOT EXISTS (SELECT 1 FROM eval_change_points c WHERE c.user_id=$1 AND c.series_key=g.series_key
	 AND c.metric_key='escalation_tracking_gap' AND c.state<>'resolved')
	ON CONFLICT(dedupe_key) DO NOTHING`, userID, day)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH observations AS (`+productionRoutingCoverage+`), healthy AS (
		SELECT series_key FROM observations WHERE NOT `+insufficient+` GROUP BY series_key HAVING count(DISTINCT local_date)=2
	)
	UPDATE eval_change_points c SET state='resolved',state_updated_at=now(),state_reason='two days with sufficient routing coverage',
		evidence_snapshot=c.evidence_snapshot||jsonb_build_object('recovery_local_date',$2::text)
	FROM healthy h WHERE c.user_id=$1 AND c.series_key=h.series_key AND c.metric_key='escalation_tracking_gap' AND c.state<>'resolved'
	AND (c.evidence_snapshot->>'observed_local_date')::date<$2::date-1`, userID, day)
	return err
}
