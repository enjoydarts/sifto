package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type evalLabAuditFreshnessEvidence struct {
	LatestSignalDay               *string    `json:"latest_signal_date"`
	LatestSignalCutoff            *time.Time `json:"latest_signal_cutoff"`
	LatestSignalDueDay            *string    `json:"latest_signal_due_date"`
	DueDays                       int        `json:"due_days"`
	ObservedDays                  int        `json:"observed_days"`
	MissingWithRetainedLogs       int        `json:"missing_with_retained_logs"`
	MissingWithoutRetainedLogs    int        `json:"missing_without_retained_logs"`
	RecentMissingWithRetainedLogs int        `json:"recent_missing_with_retained_logs"`
	SourceUncertainDays           int        `json:"historical_setting_unknown_days"`
	CohortMatureDays              int        `json:"article_cohort_mature_days"`
	CohortObservedMatureDays      int        `json:"article_cohort_observed_mature_days"`
	CohortNotDueDays              int        `json:"article_cohort_not_due_days"`
}

func evalLabAuditFreshness(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditFreshnessEvidence
	cfg, err := evalLabAuditProductionConfig(ctx, tx, user)
	if err != nil {
		return "", "", nil, err
	}
	due := auditLatestSignalDue(w.AsOf)
	err = tx.QueryRow(ctx, `
	WITH production_history AS MATERIALIZED (
		SELECT id,created_at,details->>'enabled'='true' AS enabled FROM eval_audit
		WHERE user_id=$1 AND action='production_monitor_setting_changed' AND created_at<=$5
	), days AS (
		SELECT d::date AS day, d AT TIME ZONE 'Asia/Tokyo' AS start_at,
			(d+interval '1 day') AT TIME ZONE 'Asia/Tokyo' AS end_at
		FROM generate_series($2::date::timestamp,($3::date-1)::timestamp,interval '1 day') d
	), signal AS (
		SELECT local_date,max(aggregated_at) AS cutoff FROM eval_daily_signals
		WHERE user_id=$1 AND local_date >= $2::date AND local_date < $3::date AND aggregation_complete AND aggregated_at<=$5
		GROUP BY local_date
	), daily AS (
		SELECT d.day,s.cutoff,
			(SELECT a.enabled FROM production_history a WHERE a.created_at<(d.end_at+interval '3 hours')
				ORDER BY a.created_at DESC,a.id DESC LIMIT 1) AS enabled,
			d.day<=$4::date AS due,
			CASE WHEN d.day<=$4::date AND s.cutoff IS NULL THEN
				EXISTS (SELECT 1 FROM sources src JOIN items i ON i.source_id=src.id
					JOIN item_quality_evaluations q ON q.item_id=i.id
					WHERE src.user_id=$1 AND q.created_at>=d.start_at AND q.created_at<d.end_at
						AND q.updated_at<=least(d.end_at+interval '3 hours',$5))
				OR EXISTS(SELECT 1 FROM production_evaluation_routes r WHERE r.user_id=$1
					AND r.decided_at>=d.start_at AND r.decided_at<d.end_at AND r.decided_at<=least(d.end_at+interval '3 hours',$5))
			END AS retained_logs,
			d.end_at+interval '24 hours'<=$5 AS mature,
			EXISTS(SELECT 1 FROM eval_article_task_cost_daily_snapshots c WHERE c.user_id=$1
				AND c.local_date=d.day AND c.captured_at<=$5 AND c.as_of>=d.end_at+interval '24 hours') AS cohort_observed
		FROM days d LEFT JOIN signal s ON s.local_date=d.day
	)
	SELECT max(day) FILTER (WHERE cutoff IS NOT NULL)::text,
		(array_agg(cutoff ORDER BY day DESC) FILTER (WHERE cutoff IS NOT NULL))[1],
		max(day) FILTER (WHERE due)::text,count(*) FILTER (WHERE due),count(cutoff),
		count(*) FILTER (WHERE due AND cutoff IS NULL AND retained_logs AND enabled),
		count(*) FILTER (WHERE due AND cutoff IS NULL AND NOT retained_logs AND enabled),
		count(*) FILTER (WHERE due AND cutoff IS NULL AND retained_logs AND enabled AND day BETWEEN $4::date-1 AND $4::date),
		count(*) FILTER (WHERE due AND enabled IS NULL),
		count(*) FILTER (WHERE mature),count(*) FILTER (WHERE mature AND cohort_observed),count(*) FILTER (WHERE NOT mature)
	FROM daily`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), due.Format(time.DateOnly), w.AsOf).
		Scan(&e.LatestSignalDay, &e.LatestSignalCutoff, &e.LatestSignalDueDay, &e.DueDays, &e.ObservedDays,
			&e.MissingWithRetainedLogs, &e.MissingWithoutRetainedLogs, &e.RecentMissingWithRetainedLogs, &e.SourceUncertainDays,
			&e.CohortMatureDays, &e.CohortObservedMatureDays, &e.CohortNotDueDays)
	if err != nil {
		return "", "", nil, err
	}
	switch {
	case e.RecentMissingWithRetainedLogs >= 2:
		return "critical", "two_recent_due_signals_missing_with_source_evidence", e, nil
	case e.MissingWithRetainedLogs > 0:
		return "warning", "due_signal_missing_with_source_evidence", e, nil
	case cfg.ProductionConfigured && !cfg.ProductionEnabled:
		return "disabled", "production_monitoring_disabled", e, nil
	case !cfg.ProductionConfigured:
		return "unknown", "production_monitoring_unconfigured", e, nil
	case e.DueDays == 0:
		return "not_due", "within_aggregation_grace", e, nil
	case e.SourceUncertainDays > 0 || e.MissingWithoutRetainedLogs > 0 || e.ObservedDays == 0:
		return "unknown", "historical_intake_or_configuration_unverified", e, nil
	default:
		return "healthy", "due_signal_artifacts_available", e, nil
	}
}

type evalLabAuditDetectorEvidence struct {
	ActiveBaselines          int      `json:"active_baselines"`
	PendingBaselines         int      `json:"pending_baselines"`
	KnownActiveBaselines     int      `json:"known_active_baselines"`
	ObservedSeries           int      `json:"observed_series"`
	BaselineAppliedSeries    int      `json:"baseline_applied_series"`
	LatestBaselineAppliedDay *string  `json:"latest_baseline_applied_day"`
	ComparableObservedSeries int      `json:"comparable_observed_series"`
	LatestDetectorDay        *string  `json:"latest_detector_day"`
	CUSUMAllowance           float64  `json:"cusum_allowance"`
	CUSUMThreshold           float64  `json:"cusum_threshold"`
	PairObservations         int      `json:"pair_observations"`
	PairCoverageSamples      int      `json:"pair_coverage_samples"`
	MeanObservedPairCoverage *float64 `json:"mean_observed_pair_coverage"`
	BaselineTransitions      int      `json:"baseline_transitions"`
}

func evalLabAuditDetector(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditDetectorEvidence
	cfg, err := evalLabAuditProductionConfig(ctx, tx, user)
	if err != nil {
		return "", "", nil, err
	}
	e.CUSUMAllowance, e.CUSUMThreshold = cfg.CUSUMAllowance, cfg.CUSUMThreshold
	err = tx.QueryRow(ctx, `
		WITH signal_series AS (
			SELECT DISTINCT ON (s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint) s.*
			FROM eval_daily_signals s WHERE s.user_id=$1 AND s.local_date >= $2::date AND s.local_date < $3::date
				AND s.aggregated_at<=$4 AND s.aggregation_complete
			ORDER BY s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint,s.local_date DESC
		), matches AS (
			SELECT s.local_date,s.baseline_id=b.id AS baseline_applied,b.id IS NOT NULL AND NOT s.config_unknown AND s.local_date>b.period_end
				AND (`+evalLabAuditProductionSampleGateSQL+`) AS comparable
			FROM signal_series s LEFT JOIN eval_production_baselines b
				ON b.user_id=s.user_id AND (s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)=
					(b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)
				AND b.status='active' AND NOT b.config_unknown AND b.baseline_kind='fixed_condition'
				AND b.metric_key=CASE WHEN s.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
		), pairs AS (
			SELECT CASE WHEN jsonb_typeof(metrics->'pair_coverage')='number' THEN (metrics->>'pair_coverage')::float8 END coverage
			FROM eval_evaluator_pair_days WHERE user_id=$1 AND local_date >= $2::date AND local_date < $3::date AND as_of<=$4
		)
		SELECT count(*) FILTER (WHERE status='active'),count(*) FILTER (WHERE status='pending'),
			count(*) FILTER (WHERE status='active' AND NOT config_unknown AND baseline_kind='fixed_condition'),
			(SELECT count(*) FROM matches),(SELECT count(*) FROM matches WHERE comparable),
			(SELECT count(*) FROM matches WHERE baseline_applied),(SELECT max(local_date)::text FROM matches WHERE baseline_applied),
			(SELECT max(last_signal_day)::text FROM eval_change_point_state WHERE user_id=$1 AND updated_at<=$4),
			(SELECT count(*) FROM pairs),(SELECT count(coverage) FROM pairs),(SELECT avg(coverage) FROM pairs),
			(SELECT count(*) FROM eval_audit WHERE user_id=$1 AND action IN ('production_baseline_approved','production_baseline_restored')
				AND created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo') AND created_at <= $4
				AND created_at < ($3::date::timestamp AT TIME ZONE 'Asia/Tokyo'))
		FROM eval_production_baselines WHERE user_id=$1`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).
		Scan(&e.ActiveBaselines, &e.PendingBaselines, &e.KnownActiveBaselines, &e.ObservedSeries, &e.ComparableObservedSeries, &e.BaselineAppliedSeries, &e.LatestBaselineAppliedDay,
			&e.LatestDetectorDay, &e.PairObservations, &e.PairCoverageSamples, &e.MeanObservedPairCoverage, &e.BaselineTransitions)
	if err != nil {
		return "", "", nil, err
	}
	switch {
	case cfg.ProductionConfigured && !cfg.ProductionEnabled:
		return "disabled", "production_monitoring_disabled", e, nil
	case !cfg.ProductionConfigured:
		return "unknown", "production_monitoring_unconfigured", e, nil
	case e.KnownActiveBaselines == 0 || e.ComparableObservedSeries < e.ObservedSeries:
		return "degraded", "matching_comparable_production_baseline_unavailable", e, nil
	case e.LatestDetectorDay == nil:
		return "unknown", "detector_artifact_unavailable", e, nil
	default:
		return "unknown", "detector_artifact_does_not_verify_all_scheduled_checks", e, nil
	}
}

// Match the production detector's sample and routing-decision coverage gates.
const evalLabAuditProductionSampleGateSQL = `
	CASE WHEN s.provider='routing' THEN s.escalation_requested_rate IS NOT NULL
		AND s.review_requested_count+s.direct_continue_count>=b.minimum_daily_count
		AND (s.review_requested_count+s.direct_continue_count)::float8/nullif(s.unique_routing_attempts,0)>=.9
	ELSE s.pass_rate IS NOT NULL AND s.valid_count>=b.minimum_daily_count END`

const evalLabAuditSeriesSQL = `
WITH signal_days AS (
	SELECT s.*,count(*) OVER(PARTITION BY s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint) AS observed
	FROM eval_daily_signals s
	WHERE s.user_id=$1 AND s.local_date >= $2::date AND s.local_date < $3::date
		AND s.aggregated_at<=$4 AND s.aggregation_complete
), signal_series AS (
	SELECT DISTINCT ON (evaluation_type,provider,model_id,comparison_fingerprint) *
	FROM signal_days ORDER BY evaluation_type,provider,model_id,comparison_fingerprint,local_date DESC
), fixed_baselines AS (
	SELECT * FROM eval_production_baselines WHERE user_id=$1 AND status='active'
		AND metric_key=CASE WHEN provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
), golden_days AS (
	SELECT r.*,r.plan->'manifest'->>'comparison_fingerprint' AS fingerprint
	FROM eval_runs r WHERE r.user_id=$1 AND r.run_mode='pinned_daily' AND r.rolling_version_id IS NULL
		AND r.scheduled_for >= $2::date AND r.scheduled_for < $3::date AND r.created_at<=$4
), golden_series AS (
	SELECT r.*,count(*) OVER(PARTITION BY dataset_version_id,target_version_id,fingerprint) AS observed,
		row_number() OVER(PARTITION BY dataset_version_id,target_version_id,fingerprint ORDER BY scheduled_for DESC, id DESC) AS row_number
	FROM golden_days r
), combined AS (
	SELECT 'production' scope,coalesce(s.evaluation_type,b.evaluation_type) evaluation_type,
		coalesce(s.provider,b.provider) provider,coalesce(s.model_id,b.model_id) model,
		CASE WHEN NOT coalesce(s.config_unknown,b.config_unknown) THEN coalesce(s.comparison_fingerprint,b.comparison_fingerprint) END fingerprint,
		coalesce(s.local_date::text,'') latest_date,s.aggregated_at cutoff,s.revision,
		coalesce(s.observed,0) observed,coalesce(b.status,'unavailable') baseline_status,coalesce(b.day_count,0) baseline_days,
		coalesce(b.baseline_kind='fixed_condition' AND NOT b.config_unknown AND NOT s.config_unknown AND s.local_date>b.period_end
			AND (` + evalLabAuditProductionSampleGateSQL + `),false) comparable,
		coalesce(s.valid_count,0) valid,b.minimum_daily_count,
		s.confidence_sample_count confidence,(SELECT count(*) FROM jsonb_object_keys(s.criterion_distribution)) criteria,
		s.review_requested_count+s.direct_continue_count routing_known,s.unique_routing_attempts routing_total,s.followup_coverage tracking,NULL::text comparison_status
	FROM signal_series s FULL JOIN fixed_baselines b
		USING(evaluation_type,provider,model_id,comparison_fingerprint)
	UNION ALL
	SELECT 'golden',t.evaluation_type,t.provider,t.model_id,r.fingerprint,r.scheduled_for::text,
		NULL,NULL,r.observed,coalesce(g.status,'unavailable'),coalesce(g.eligible_days,0),
		coalesce((` + auditGoldenComparisonStatusSQL + `)='comparable' AND r.status='completed'
		  AND r.plan->'full'='true' AND r.planned_count=50 AND r.valid_count>=45 AND r.coverage>=.9,false),
		r.valid_count,45,NULL,NULL,NULL,NULL,NULL,(` + auditGoldenComparisonStatusSQL + `)
	FROM golden_series r JOIN eval_targets t ON t.id=r.target_version_id AND t.user_id=r.user_id
	LEFT JOIN LATERAL (SELECT * FROM eval_golden_series g WHERE g.user_id=r.user_id AND g.comparison_fingerprint=r.fingerprint
		ORDER BY (g.status='active') DESC,g.updated_at DESC,g.id DESC LIMIT 1) g ON true
	LEFT JOIN eval_baselines historical ON historical.id=r.baseline_id AND historical.user_id=r.user_id
		AND historical.comparison_fingerprint=r.fingerprint
	WHERE r.row_number=1
	UNION ALL
	SELECT 'golden',t.evaluation_type,t.provider,t.model_id,NULL,'',NULL,NULL,0,'unverified',0,false,
		0,45,NULL,NULL,NULL,NULL,NULL,'unknown'
	FROM eval_schedules c
	JOIN eval_targets t ON t.user_id=c.user_id AND t.id=ANY(c.target_version_ids)
	JOIN eval_dataset_versions v ON v.id=c.dataset_version_id AND v.status='published'
	JOIN eval_datasets d ON d.id=v.dataset_id AND d.user_id=c.user_id
	WHERE c.user_id=$1 AND c.enabled AND t.enabled AND t.approved_at IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM golden_days r WHERE r.dataset_version_id=c.dataset_version_id AND r.target_version_id=t.id)
)
`

func evalLabAuditLoadSeries(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow, include bool, report *EvalLabAuditHealthReport) error {
	args := []any{user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf}
	if err := tx.QueryRow(ctx, evalLabAuditSeriesSQL+`SELECT count(*),count(*) FILTER (WHERE comparable),
		count(*) FILTER (WHERE NOT comparable) FROM combined`, args...).
		Scan(&report.Coverage.ExpectedSeries, &report.Coverage.ComparableSeries, &report.Coverage.UnverifiedSeries); err != nil || !include {
		return err
	}
	report.SeriesTruncated = report.Coverage.ExpectedSeries > evalLabAuditSeriesLimit
	rows, err := tx.Query(ctx, evalLabAuditSeriesSQL+`SELECT scope,evaluation_type,provider,model,fingerprint,latest_date,cutoff,revision,
		observed,baseline_status,baseline_days,comparable,valid,minimum_daily_count,confidence,criteria,routing_known,routing_total,tracking,comparison_status
		FROM combined ORDER BY scope,evaluation_type,provider,model,fingerprint,latest_date DESC,baseline_status,comparable,valid LIMIT $5`,
		append(args, evalLabAuditSeriesLimit)...)
	if err != nil {
		return err
	}
	report.Series, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (EvalLabAuditSeries, error) {
		var s EvalLabAuditSeries
		err := row.Scan(&s.Scope, &s.EvaluationType, &s.Provider, &s.Model, &s.ComparisonFingerprint, &s.LatestDate, &s.AggregationCutoff, &s.Revision,
			&s.ObservedDays, &s.BaselineStatus, &s.BaselineDays, &s.Comparable, &s.ValidCount, &s.MinimumDailyCount, &s.ConfidenceSamples,
			&s.CriterionCount, &s.RoutingKnown, &s.RoutingTotal, &s.TrackingCoverage, &s.ComparisonStatus)
		return s, err
	})
	return err
}
