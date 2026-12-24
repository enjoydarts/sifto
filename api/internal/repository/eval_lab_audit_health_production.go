package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type evalLabAuditFreshnessEvidence struct {
	EvalLabAuditDateEvidence
	Cohort                     EvalLabAuditDateEvidence `json:"article_cohort"`
	ProvisionalDays            int                      `json:"provisional_days"`
	DisabledDays               int                      `json:"disabled_days"`
	LatestDueSignalObserved    bool                     `json:"latest_due_signal_observed"`
	LatestDueSignalEnabled     *bool                    `json:"latest_due_signal_enabled"`
	LatestDueSignalHasLogs     bool                     `json:"latest_due_signal_has_logs"`
	LatestMatureCohortObserved bool                     `json:"latest_mature_cohort_observed"`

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
	cohortDue := auditLatestMatureCohort(w.AsOf)
	e.EvalLabAuditDateEvidence = auditDateEvidence(w, due, auditNextDailySlot(w.AsOf))
	e.Cohort = auditDateEvidence(w, cohortDue, auditLocalDay(w.AsOf).AddDate(0, 0, 1))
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
		count(*) FILTER (WHERE mature),count(*) FILTER (WHERE mature AND cohort_observed),count(*) FILTER (WHERE NOT mature),
		count(*) FILTER (WHERE NOT due),count(*) FILTER (WHERE due AND NOT enabled),
		coalesce(bool_or(cutoff IS NOT NULL) FILTER (WHERE day=least($4::date,$3::date-1)),false),
		(bool_or(enabled) FILTER (WHERE day=least($4::date,$3::date-1))),
		coalesce(bool_or(retained_logs) FILTER (WHERE day=least($4::date,$3::date-1)),false),
		max(day) FILTER (WHERE mature AND cohort_observed)::text,
		coalesce(bool_or(cohort_observed) FILTER (WHERE day=least($6::date,$3::date-1)),false)
	FROM daily`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), due.Format(time.DateOnly), w.AsOf, cohortDue.Format(time.DateOnly)).
		Scan(&e.LatestSignalDay, &e.LatestSignalCutoff, &e.LatestSignalDueDay, &e.DueDays, &e.ObservedDays,
			&e.MissingWithRetainedLogs, &e.MissingWithoutRetainedLogs, &e.RecentMissingWithRetainedLogs, &e.SourceUncertainDays,
			&e.CohortMatureDays, &e.CohortObservedMatureDays, &e.CohortNotDueDays,
			&e.ProvisionalDays, &e.DisabledDays, &e.LatestDueSignalObserved, &e.LatestDueSignalEnabled,
			&e.LatestDueSignalHasLogs, &e.Cohort.LatestObservedDate, &e.LatestMatureCohortObserved)
	if err != nil {
		return "", "", nil, err
	}
	e.LatestObservedDate = e.LatestSignalDay
	switch {
	case cfg.ProductionConfigured && !cfg.ProductionEnabled:
		e.ObservationStatus = "disabled"
	case e.DueDays == 0:
		e.ObservationStatus = "not_due"
	case e.LatestDueSignalObserved:
		e.ObservationStatus = "observed"
	case e.LatestDueSignalEnabled != nil && !*e.LatestDueSignalEnabled:
		e.ObservationStatus = "disabled"
	case e.LatestDueSignalEnabled != nil && *e.LatestDueSignalEnabled && e.LatestDueSignalHasLogs:
		e.ObservationStatus = "missing"
	}
	switch {
	case cfg.ProductionConfigured && !cfg.ProductionEnabled:
		e.Cohort.ObservationStatus = "disabled"
	case e.CohortMatureDays == 0:
		e.Cohort.ObservationStatus = "not_due"
	case e.LatestMatureCohortObserved:
		e.Cohort.ObservationStatus = "observed"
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

type evalLabAuditPairKindCoverage struct {
	EvaluationType          string   `json:"evaluation_type"`
	ObservedDays            int      `json:"observed_days"`
	PlannedPairs            int      `json:"planned_pairs"`
	ValidPairs              int      `json:"valid_pairs"`
	UnplannedValidPairs     int      `json:"unplanned_valid_pairs"`
	UnknownPlanValidPairs   int      `json:"unknown_plan_valid_pairs"`
	MissingBoth             int      `json:"missing_both"`
	MissingA                int      `json:"missing_a"`
	MissingB                int      `json:"missing_b"`
	UnassignedPlannedPairs  int      `json:"unassigned_planned_pairs"`
	UnverifiedConfiguration int      `json:"unverified_configuration"`
	UnverifiedMaterial      int      `json:"unverified_material"`
	Coverage                *float64 `json:"pair_coverage"`
}

type evalLabAuditDetectorEvidence struct {
	ActiveCurrentSeries           int                            `json:"active_current_series"`
	CurrentApprovedBaselineSeries int                            `json:"current_approved_baseline_series"`
	CollectingSeries              int                            `json:"collecting_series"`
	CandidateRequiredSeries       int                            `json:"candidate_required_series"`
	PendingReviewSeries           int                            `json:"pending_review_series"`
	CurrentUnavailableSeries      int                            `json:"current_unavailable_series"`
	HistoricalUnknownSeries       int                            `json:"historical_unknown_series"`
	RetiredSeries                 int                            `json:"retired_series"`
	PairCoverageByKind            []evalLabAuditPairKindCoverage `json:"pair_coverage_by_kind"`
	PairMonitoringState           string                         `json:"pair_monitoring_state"`
	PairCurrentSeries             int                            `json:"pair_current_series"`
	PairComparableSeries          int                            `json:"pair_comparable_series"`
	PairReadySeries               int                            `json:"pair_ready_series"`
	PairCandidatePendingReview    int                            `json:"pair_candidate_pending_review"`
	PairCandidateActive           int                            `json:"pair_candidate_active"`
	PairCandidateRejected         int                            `json:"pair_candidate_rejected"`
	PairCandidateEligible         int                            `json:"pair_candidate_eligible"`
	LegacyPairCoverageDefinition  string                         `json:"legacy_pair_coverage_definition"`
	PairCoverageDefinition        string                         `json:"pair_coverage_definition"`

	ActiveBaselines             int                              `json:"active_baselines"`
	PendingBaselines            int                              `json:"pending_baselines"`
	KnownActiveBaselines        int                              `json:"known_active_baselines"`
	ObservedSeries              int                              `json:"observed_series"`
	BaselineAppliedSeries       int                              `json:"baseline_applied_series"`
	LatestBaselineAppliedDay    *string                          `json:"latest_baseline_applied_day"`
	ComparableObservedSeries    int                              `json:"comparable_observed_series"`
	LatestDetectorDay           *string                          `json:"latest_detector_day"`
	FixedExpectedChecks         int                              `json:"fixed_expected_checks"`
	FixedSuccessfulChecks       int                              `json:"fixed_successful_checks"`
	FixedSkippedChecks          int                              `json:"fixed_skipped_checks"`
	FixedFailedChecks           int                              `json:"fixed_failed_checks"`
	FixedMissingChecks          int                              `json:"fixed_missing_checks"`
	RollingExpectedChecks       int                              `json:"rolling_expected_checks"`
	RollingSuccessfulChecks     int                              `json:"rolling_successful_checks"`
	RollingSkippedChecks        int                              `json:"rolling_skipped_checks"`
	RollingFailedChecks         int                              `json:"rolling_failed_checks"`
	RollingMissingChecks        int                              `json:"rolling_missing_checks"`
	HybridExpectedChecks        int                              `json:"hybrid_expected_checks"`
	HybridSuccessfulChecks      int                              `json:"hybrid_successful_checks"`
	HybridSkippedChecks         int                              `json:"hybrid_skipped_checks"`
	HybridFailedChecks          int                              `json:"hybrid_failed_checks"`
	HybridMissingChecks         int                              `json:"hybrid_missing_checks"`
	LatestProductionReceipts    []evalLabAuditReceiptDetail      `json:"latest_production_receipts"`
	ProductionReceiptsTruncated bool                             `json:"production_receipts_truncated"`
	GoldenCheckReceipts         evalLabAuditCheckReceiptEvidence `json:"golden_check_receipts"`
	CostCheckReceipts           evalLabAuditCheckReceiptEvidence `json:"cost_check_receipts"`
	PairCheckReceipts           evalLabAuditCheckReceiptEvidence `json:"pair_check_receipts"`
	CUSUMAllowance              float64                          `json:"cusum_allowance"`
	CUSUMThreshold              float64                          `json:"cusum_threshold"`
	PairObservations            int                              `json:"pair_observations"`
	PairCoverageSamples         int                              `json:"pair_coverage_samples"`
	MeanObservedPairCoverage    *float64                         `json:"mean_observed_pair_coverage"`
	BaselineTransitions         int                              `json:"baseline_transitions"`
}

func evalLabAuditDetector(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditDetectorEvidence
	cfg, err := evalLabAuditProductionConfig(ctx, tx, user)
	if err != nil {
		return "", "", nil, err
	}
	fixedRuleVersion := evalDetectorRuleVersion("cusum-v1", cfg.CUSUMAllowance, cfg.CUSUMThreshold)
	criterionRuleVersion := evalDetectorRuleVersion("criterion-v1", cfg.CUSUMAllowance, cfg.CUSUMThreshold)
	if err := tx.QueryRow(ctx, `WITH eligible AS (
	 SELECT s.id,s.revision,b.id baseline_id,'production_fixed'::text detector_kind,s.local_date,$5::text rule_version
	 FROM eval_daily_signals s JOIN eval_production_baselines b ON b.user_id=s.user_id
	  AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
	  AND b.status='active'
	  AND b.metric_key=CASE WHEN s.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
	 WHERE s.user_id=$1::uuid AND s.signal_source='production' AND s.local_date >= $2::date AND s.local_date < $3::date
	  AND s.aggregated_at<=$4 AND s.local_date>b.period_end
	  AND ((s.provider='routing' AND s.escalation_requested_rate IS NOT NULL AND s.review_requested_count+s.direct_continue_count>=b.minimum_daily_count
	    AND (s.review_requested_count+s.direct_continue_count)::float8/nullif(s.unique_routing_attempts,0)>=.9)
	   OR (s.provider<>'routing' AND s.pass_rate IS NOT NULL AND s.valid_count>=b.minimum_daily_count))
	 UNION ALL
	 SELECT s.id,s.revision,b.id,'production_criterion'::text,s.local_date,$6::text FROM eval_daily_signals s JOIN eval_production_baselines b ON b.user_id=s.user_id
	  AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
	  AND b.status='active' AND b.metric_key='pass_rate'
	 WHERE s.user_id=$1::uuid AND s.signal_source='production' AND s.provider<>'routing' AND s.local_date >= $2::date AND s.local_date < $3::date
	  AND s.aggregated_at<=$4 AND s.local_date>b.period_end
	  AND s.pass_rate IS NOT NULL AND s.valid_count>=b.minimum_daily_count
	), latest AS (SELECT max(local_date) AS day FROM eligible), expected AS (
	 SELECT e.* FROM eligible e JOIN latest l ON e.local_date=l.day
	), matched AS (
	 SELECT e.detector_kind,r.status FROM expected e LEFT JOIN eval_detector_check_receipts r ON r.user_id=$1::uuid
	  AND r.detector_kind=e.detector_kind AND r.signal_day_id=e.id AND r.signal_revision=e.revision AND r.baseline_id=e.baseline_id
	  AND r.rule_version=e.rule_version
	  AND r.target_day >= $2::date AND r.target_day < $3::date
	  AND coalesce(r.first_success_at,r.completed_at)<=$4
	)
	SELECT count(*),count(*) FILTER(WHERE status='success'),count(*) FILTER(WHERE status='skipped'),count(*) FILTER(WHERE status='failed'),count(*) FILTER(WHERE status IS NULL)
	FROM matched`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf, fixedRuleVersion, criterionRuleVersion).
		Scan(&e.FixedExpectedChecks, &e.FixedSuccessfulChecks, &e.FixedSkippedChecks, &e.FixedFailedChecks, &e.FixedMissingChecks); err != nil {
		return "", "", nil, err
	}
	if err := tx.QueryRow(ctx, `WITH latest AS (
	 SELECT max(local_date) AS day FROM eval_daily_signals WHERE user_id=$1::uuid AND signal_source='production' AND provider<>'routing'
	  AND local_date >= $2::date AND local_date < $3::date AND aggregated_at<=$4
	), expected AS (
	 SELECT s.id,s.revision,s.baseline_id FROM eval_daily_signals s JOIN latest l ON s.local_date=l.day
	 WHERE s.user_id=$1::uuid AND s.signal_source='production' AND s.provider<>'routing' AND s.aggregated_at<=$4
	), kinds AS (SELECT unnest(ARRAY['production_rolling','production_hybrid']) AS detector_kind), matched AS (
	 SELECT k.detector_kind,r.status FROM expected e CROSS JOIN kinds k LEFT JOIN eval_detector_check_receipts r
	  ON r.user_id=$1::uuid AND r.detector_kind=k.detector_kind AND r.signal_day_id=e.id AND r.signal_revision=e.revision
	  AND r.baseline_id IS NOT DISTINCT FROM e.baseline_id AND r.rule_version='median-mad-v1'
	  AND r.target_day >= $2::date AND r.target_day < $3::date
	  AND coalesce(r.first_success_at,r.completed_at)<=$4
	)
	SELECT count(*) FILTER(WHERE detector_kind='production_rolling'),count(*) FILTER(WHERE detector_kind='production_rolling' AND status='success'),
	 count(*) FILTER(WHERE detector_kind='production_rolling' AND status='skipped'),count(*) FILTER(WHERE detector_kind='production_rolling' AND status='failed'),count(*) FILTER(WHERE detector_kind='production_rolling' AND status IS NULL),
	 count(*) FILTER(WHERE detector_kind='production_hybrid'),count(*) FILTER(WHERE detector_kind='production_hybrid' AND status='success'),
	 count(*) FILTER(WHERE detector_kind='production_hybrid' AND status='skipped'),count(*) FILTER(WHERE detector_kind='production_hybrid' AND status='failed'),count(*) FILTER(WHERE detector_kind='production_hybrid' AND status IS NULL)
	FROM matched`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).
		Scan(&e.RollingExpectedChecks, &e.RollingSuccessfulChecks, &e.RollingSkippedChecks, &e.RollingFailedChecks, &e.RollingMissingChecks,
			&e.HybridExpectedChecks, &e.HybridSuccessfulChecks, &e.HybridSkippedChecks, &e.HybridFailedChecks, &e.HybridMissingChecks); err != nil {
		return "", "", nil, err
	}
	e.LatestProductionReceipts, e.ProductionReceiptsTruncated, err = evalLabAuditProductionReceiptDetails(ctx, tx, user, w, cfg.CUSUMAllowance, cfg.CUSUMThreshold)
	if err != nil {
		return "", "", nil, err
	}
	e.GoldenCheckReceipts, err = evalLabAuditGoldenChecks(ctx, tx, user, w)
	if err != nil {
		return "", "", nil, err
	}
	e.CostCheckReceipts, err = evalLabAuditCostChecks(ctx, tx, user, w)
	if err != nil {
		return "", "", nil, err
	}
	e.PairCheckReceipts, err = evalLabAuditProductionPairChecks(ctx, tx, user, w)
	if err != nil {
		return "", "", nil, err
	}
	e.CUSUMAllowance, e.CUSUMThreshold = cfg.CUSUMAllowance, cfg.CUSUMThreshold
	err = tx.QueryRow(ctx, `
		WITH signal_series AS (
			SELECT DISTINCT ON (s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint) s.*
			FROM eval_daily_signals s WHERE s.user_id=$1 AND s.signal_source='production' AND s.local_date >= $2::date AND s.local_date < $3::date
				AND s.aggregated_at<=$4 AND s.aggregation_complete
			ORDER BY s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint,s.local_date DESC
		), matches AS (
			SELECT s.local_date,s.config_unknown,
				b.id IS NOT NULL AS approved,
                EXISTS (SELECT 1 FROM eval_production_baselines pending WHERE pending.user_id=s.user_id
                    AND (pending.evaluation_type,pending.provider,pending.model_id,pending.comparison_fingerprint)
                    =(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
                    AND pending.metric_key=CASE WHEN s.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
                    AND pending.status='pending' AND pending.baseline_kind='fixed_condition' AND NOT pending.config_unknown
                    AND pending.created_at<=$4) AS pending,
                (SELECT count(DISTINCT d.local_date)>=7 AND coalesce(sum(d.sample_count),0)>=700 FROM eval_daily_signals d WHERE d.user_id=s.user_id AND d.signal_source='production'
                    AND (d.evaluation_type,d.provider,d.model_id,d.comparison_fingerprint)
                    =(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
                    AND d.local_date >= $2::date AND d.local_date < $3::date
                    AND d.aggregation_complete AND NOT d.config_unknown AND d.aggregated_at<=$4
                    AND ((d.provider<>'routing' AND d.pass_rate IS NOT NULL AND d.valid_count>=100)
                    OR (d.provider='routing' AND d.escalation_requested_rate IS NOT NULL
                    AND d.review_requested_count+d.direct_continue_count>=100
                    AND (d.review_requested_count+d.direct_continue_count)::float8/nullif(d.unique_routing_attempts,0)>=.9))) AS eligible_candidate,
				b.id IS NOT NULL AND s.local_date>b.period_end AND NOT (`+evalLabAuditProductionSampleGateSQL+`) AS current_sample_gate_failed,
				EXISTS (SELECT 1 FROM eval_daily_signals observed WHERE observed.user_id=s.user_id AND observed.signal_source='production'
                    AND (observed.evaluation_type,observed.provider,observed.model_id,observed.comparison_fingerprint)=(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
                    AND observed.aggregation_complete AND NOT observed.config_unknown AND observed.aggregated_at<=$4
                    AND observed.local_date=(SELECT max(latest.local_date) FROM eval_daily_signals latest WHERE latest.user_id=s.user_id AND latest.signal_source='production'
                        AND (latest.evaluation_type,latest.provider)=(s.evaluation_type,s.provider) AND latest.aggregation_complete AND NOT latest.config_unknown AND latest.aggregated_at<=$4)) AS current_series,
				EXISTS (SELECT 1 FROM eval_production_baselines old WHERE old.user_id=s.user_id
					AND (old.evaluation_type,old.provider,old.model_id,old.comparison_fingerprint)=
						(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
					AND old.status='retired' AND old.baseline_kind='fixed_condition' AND NOT old.config_unknown) AS retired,
				h.id IS NOT NULL AS baseline_applied,h.id IS NOT NULL AND NOT s.config_unknown AND s.local_date>h.period_end
				AND (`+evalLabAuditProductionHistoricalSampleGateSQL+`) AS comparable
			FROM signal_series s LEFT JOIN eval_production_baselines b
				ON b.user_id=s.user_id AND (s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)=
					(b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)
				AND b.status='active' AND NOT b.config_unknown AND b.baseline_kind='fixed_condition'
				AND b.metric_key=CASE WHEN s.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
			LEFT JOIN eval_production_baselines h ON h.user_id=s.user_id AND h.id=s.baseline_id
				AND (h.evaluation_type,h.provider,h.model_id,h.comparison_fingerprint)=
					(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
				AND NOT h.config_unknown AND h.baseline_kind='fixed_condition'
		), pairs AS (
			SELECT CASE WHEN jsonb_typeof(metrics->'pair_coverage')='number' THEN (metrics->>'pair_coverage')::float8 END coverage
			FROM eval_evaluator_pair_days WHERE user_id=$1 AND local_date >= $2::date AND local_date < $3::date AND as_of<=$4
			AND metric_definition_version='v3' AND coalesce(metrics->>'aggregation_level','series')='series'
		)
		SELECT count(*) FILTER (WHERE status='active'),count(*) FILTER (WHERE status='pending'),
			count(*) FILTER (WHERE status='active' AND NOT config_unknown AND baseline_kind='fixed_condition'),
			(SELECT count(*) FROM matches),(SELECT count(*) FROM matches WHERE comparable),
			(SELECT count(*) FROM matches WHERE baseline_applied),(SELECT max(local_date)::text FROM matches WHERE baseline_applied),
			(SELECT count(*) FROM matches WHERE current_series AND NOT config_unknown),
			(SELECT count(*) FROM matches WHERE current_series AND NOT config_unknown AND approved),
			(SELECT count(*) FROM matches WHERE current_series AND NOT config_unknown AND NOT approved AND NOT retired),
            (SELECT count(*) FROM matches WHERE current_series AND NOT config_unknown AND NOT approved AND NOT retired AND NOT pending AND eligible_candidate),
            (SELECT count(*) FROM matches WHERE current_series AND NOT config_unknown AND NOT approved AND NOT retired AND pending),
			(SELECT count(*) FROM matches WHERE current_series AND NOT config_unknown AND ((NOT approved AND retired) OR current_sample_gate_failed)),
			(SELECT count(*) FROM matches WHERE config_unknown),
			(SELECT count(*) FROM matches WHERE NOT current_series AND NOT config_unknown),
			(SELECT max(last_signal_day)::text FROM eval_change_point_state WHERE user_id=$1 AND updated_at<=$4),
			(SELECT count(*) FROM pairs),(SELECT count(coverage) FROM pairs),(SELECT avg(coverage) FROM pairs),
			(SELECT count(*) FROM eval_audit WHERE user_id=$1 AND action IN ('production_baseline_approved','production_baseline_restored')
				AND created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo') AND created_at <= $4
				AND created_at < ($3::date::timestamp AT TIME ZONE 'Asia/Tokyo'))
		FROM eval_production_baselines WHERE user_id=$1`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).
		Scan(&e.ActiveBaselines, &e.PendingBaselines, &e.KnownActiveBaselines, &e.ObservedSeries, &e.ComparableObservedSeries, &e.BaselineAppliedSeries, &e.LatestBaselineAppliedDay,
			&e.ActiveCurrentSeries, &e.CurrentApprovedBaselineSeries, &e.CollectingSeries, &e.CandidateRequiredSeries, &e.PendingReviewSeries, &e.CurrentUnavailableSeries, &e.HistoricalUnknownSeries, &e.RetiredSeries,
			&e.LatestDetectorDay, &e.PairObservations, &e.PairCoverageSamples, &e.MeanObservedPairCoverage, &e.BaselineTransitions)
	if err != nil {
		return "", "", nil, err
	}
	e.PairCoverageDefinition = "weighted_v3.1_planned_pairs_by_kind"
	e.LegacyPairCoverageDefinition = "v3_unweighted_mean_of_observed_series_only"
	e.PairCoverageByKind = []evalLabAuditPairKindCoverage{}
	rows, err := tx.Query(ctx, `
		WITH latest AS (
			SELECT local_date,max(as_of) AS as_of FROM eval_pair_day_snapshots
			WHERE user_id=$1 AND local_date >= $2::date AND local_date < $3::date AND as_of<=$4 GROUP BY local_date
		)
		SELECT p.evaluation_type,count(DISTINCT p.local_date),sum((p.metrics->>'planned_pairs')::int),sum((p.metrics->>'valid_pairs')::int),
			coalesce(sum((p.metrics->>'unplanned_valid_pairs')::int),0),coalesce(sum((p.metrics->>'missing_both')::int),0),coalesce(sum((p.metrics->>'unknown_plan_valid_pairs')::int),0),
            coalesce(sum((p.metrics->>'missing_a')::int),0),coalesce(sum((p.metrics->>'missing_b')::int),0),
            coalesce(sum((p.metrics->>'unassigned_planned_pairs')::int),0),coalesce(sum((p.metrics->>'unverified_configuration')::int),0),coalesce(sum((p.metrics->>'unverified_material')::int),0)
		FROM eval_evaluator_pair_days_v31 p JOIN latest l USING(local_date,as_of)
		WHERE p.user_id=$1 AND p.metric_definition_version='v3.1' AND p.metrics->>'aggregation_level'='overall'
		GROUP BY p.evaluation_type ORDER BY p.evaluation_type
	`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf)
	if err != nil {
		return "", "", nil, err
	}
	e.PairCoverageByKind, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (evalLabAuditPairKindCoverage, error) {
		var c evalLabAuditPairKindCoverage
		err := row.Scan(&c.EvaluationType, &c.ObservedDays, &c.PlannedPairs, &c.ValidPairs, &c.UnplannedValidPairs, &c.MissingBoth, &c.UnknownPlanValidPairs, &c.MissingA, &c.MissingB, &c.UnassignedPlannedPairs, &c.UnverifiedConfiguration, &c.UnverifiedMaterial)
		c.Coverage = evaluationFraction(c.ValidPairs, c.PlannedPairs)
		return c, err
	})
	if err != nil {
		return "", "", nil, err
	}
	// A comparable observed pair is independent of its approved reference window.
	err = tx.QueryRow(ctx, `WITH latest AS (
        SELECT local_date,as_of FROM eval_pair_day_snapshots WHERE user_id=$1 AND local_date >= $2::date AND local_date < $3::date AND as_of<=$4 ORDER BY local_date DESC,as_of DESC LIMIT 1
    ), series AS (
        SELECT d.* FROM eval_evaluator_pair_days_v31 d JOIN latest USING(local_date,as_of) WHERE d.user_id=$1 AND d.metrics->>'aggregation_level'='series'
    ), reference AS (
        SELECT d.metrics->>'comparison_status'='comparable' AS comparable, EXISTS(
            SELECT 1 FROM eval_production_baselines a JOIN eval_production_baselines b ON a.user_id=b.user_id AND a.evaluation_type=b.evaluation_type
            WHERE a.user_id=d.user_id AND a.evaluation_type=d.evaluation_type AND a.provider='d1' AND b.provider='jev'
            AND a.status='active' AND b.status='active' AND a.baseline_kind='fixed_condition' AND b.baseline_kind='fixed_condition'
            AND a.metric_key='pass_rate' AND b.metric_key='pass_rate' AND NOT a.config_unknown AND NOT b.config_unknown
            AND a.activated_at<=$4 AND b.activated_at<=$4 AND a.approved_by IS NOT NULL AND b.approved_by IS NOT NULL
            AND (a.model_id,a.comparison_fingerprint)=(d.metrics->>'a_model',d.metrics->>'a_fingerprint')
            AND (b.model_id,b.comparison_fingerprint)=(d.metrics->>'b_model',d.metrics->>'b_fingerprint')
            AND d.local_date>greatest(a.period_end,b.period_end)
            AND (SELECT count(*) FROM eval_evaluator_pair_days_v31 p WHERE p.user_id=d.user_id AND p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key
              AND p.as_of=(SELECT max(s.as_of) FROM eval_pair_day_snapshots s WHERE s.user_id=p.user_id AND s.local_date=p.local_date AND s.as_of<=$4) AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND least(a.period_end,b.period_end) AND p.metrics->>'comparison_status'='comparable')>=7
        ) AS baseline_ready FROM series d
    ) SELECT count(*),count(*) FILTER(WHERE comparable),count(*) FILTER(WHERE comparable AND baseline_ready) FROM reference`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).Scan(&e.PairCurrentSeries, &e.PairComparableSeries, &e.PairReadySeries)
	if err != nil {
		return "", "", nil, err
	}
	e.PairCandidatePendingReview, e.PairCandidateActive, e.PairCandidateRejected, e.PairReadySeries, e.PairCandidateEligible, err = evalLabAuditPairCandidateCounts(ctx, tx, user, w)
	if err != nil {
		return "", "", nil, err
	}
	switch {
	case cfg.ProductionConfigured && !cfg.ProductionEnabled:
		e.PairMonitoringState = "disabled"
	case e.PairCurrentSeries == 0:
		e.PairMonitoringState = "unknown"
	case e.PairComparableSeries == 0:
		e.PairMonitoringState = "insufficient_data"
	case e.PairCandidatePendingReview > 0:
		e.PairMonitoringState = "pending_review"
	case e.PairCandidateEligible > e.PairCandidateActive+e.PairCandidatePendingReview+e.PairCandidateRejected:
		if e.PairCandidateRejected > 0 {
			e.PairMonitoringState = "rejected"
		} else {
			e.PairMonitoringState = "candidate_missing"
		}
	case e.PairReadySeries == 0:
		e.PairMonitoringState = "collecting"
	case e.PairReadySeries < e.PairCurrentSeries:
		e.PairMonitoringState = "degraded"
	default:
		e.PairMonitoringState = "ready"
	}
	switch {
	case cfg.ProductionConfigured && !cfg.ProductionEnabled:
		return "disabled", "production_monitoring_disabled", e, nil
	case !cfg.ProductionConfigured:
		return "unknown", "production_monitoring_unconfigured", e, nil
	case e.CurrentUnavailableSeries > 0:
		return "degraded", "matching_comparable_production_baseline_unavailable", e, nil
	case e.CandidateRequiredSeries > 0:
		return "collecting", "production_baseline_candidate_required", e, nil
	case e.PendingReviewSeries > 0:
		return "collecting", "production_baseline_pending_review", e, nil
	case e.CollectingSeries > 0:
		return "collecting", "known_production_series_collecting_or_pending_review", e, nil
	case e.ActiveCurrentSeries == 0 && e.HistoricalUnknownSeries > 0:
		return "unknown", "historical_configuration_unverified", e, nil
	case e.ActiveCurrentSeries == 0:
		return "unknown", "no_current_production_observations", e, nil
	case e.LatestDetectorDay == nil:
		return "unknown", "detector_artifact_unavailable", e, nil
	case e.FixedMissingChecks > 0 || e.FixedFailedChecks > 0 || e.RollingMissingChecks > 0 || e.RollingFailedChecks > 0 || e.HybridMissingChecks > 0 || e.HybridFailedChecks > 0:
		return "unknown", "production_detector_check_receipts_incomplete", e, nil
	case e.PairCheckReceipts.Failed > 0 || e.PairCheckReceipts.Missing > 0:
		return "unknown", "production_pair_detector_receipts_incomplete", e, nil
	case e.GoldenCheckReceipts.Failed > 0 || e.GoldenCheckReceipts.Missing > 0 || e.CostCheckReceipts.Failed > 0 || e.CostCheckReceipts.Missing > 0:
		return "unknown", "golden_or_cost_detector_receipts_incomplete", e, nil
	case e.PairMonitoringState == "pending_review" || e.PairMonitoringState == "collecting" || e.PairMonitoringState == "insufficient_data":
		return "collecting", "pair_detector_baseline_not_active_or_warming_up", e, nil
	case e.PairMonitoringState == "candidate_missing" || e.PairMonitoringState == "rejected" || e.PairMonitoringState == "degraded":
		return "unknown", "pair_detector_reference_unavailable", e, nil
	case e.PairCandidateActive > 0 && e.PairCheckReceipts.Expected == 0:
		return "unknown", "production_pair_detector_checks_not_enumerated", e, nil
	case e.FixedExpectedChecks == 0 || e.RollingExpectedChecks == 0 || e.GoldenCheckReceipts.Expected == 0 || e.CostCheckReceipts.Expected == 0:
		return "unknown", "detector_check_scope_not_observed", e, nil
	default:
		return "healthy", "all_observed_detector_checks_have_completion_evidence", e, nil
	}
}

// Match the production detector's sample and routing-decision coverage gates.
const evalLabAuditProductionSampleGateSQL = `
	CASE WHEN s.provider='routing' THEN s.escalation_requested_rate IS NOT NULL
		AND s.review_requested_count+s.direct_continue_count>=b.minimum_daily_count
		AND (s.review_requested_count+s.direct_continue_count)::float8/nullif(s.unique_routing_attempts,0)>=.9
	ELSE s.pass_rate IS NOT NULL AND s.valid_count>=b.minimum_daily_count END`

const evalLabAuditProductionHistoricalSampleGateSQL = `
	CASE WHEN s.provider='routing' THEN s.escalation_requested_rate IS NOT NULL
		AND s.review_requested_count+s.direct_continue_count>=h.minimum_daily_count
		AND (s.review_requested_count+s.direct_continue_count)::float8/nullif(s.unique_routing_attempts,0)>=.9
	ELSE s.pass_rate IS NOT NULL AND s.valid_count>=h.minimum_daily_count END`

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
	SELECT DISTINCT ON (evaluation_type,provider,model_id,comparison_fingerprint) *
	FROM eval_production_baselines WHERE user_id=$1
		AND metric_key=CASE WHEN provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
	ORDER BY evaluation_type,provider,model_id,comparison_fingerprint,(status='active') DESC,(status='pending') DESC,created_at DESC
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
		coalesce(s.observed,0) observed,CASE WHEN coalesce(s.config_unknown,b.config_unknown) THEN 'historical_unknown'
			WHEN b.id IS NOT NULL THEN b.status WHEN s.id IS NOT NULL THEN 'collecting' ELSE 'unavailable' END baseline_status,
		coalesce(b.day_count,0) baseline_days,
		coalesce(h.baseline_kind='fixed_condition' AND NOT h.config_unknown AND NOT s.config_unknown AND s.local_date>h.period_end
			AND (` + evalLabAuditProductionHistoricalSampleGateSQL + `),false) comparable,
		coalesce(s.valid_count,0) valid,b.minimum_daily_count,
		s.confidence_sample_count confidence,(SELECT count(*) FROM jsonb_object_keys(s.criterion_distribution)) criteria,
		s.review_requested_count+s.direct_continue_count routing_known,s.unique_routing_attempts routing_total,s.followup_coverage tracking,
		CASE WHEN coalesce(s.config_unknown,b.config_unknown) THEN 'historical_unknown'
			WHEN h.id IS NOT NULL AND s.local_date>h.period_end AND (` + evalLabAuditProductionHistoricalSampleGateSQL + `) THEN 'comparable'
			WHEN s.id IS NULL THEN 'unavailable' ELSE 'unknown' END comparison_status,
		coalesce(s.id IS NOT NULL AND NOT s.config_unknown AND NOT EXISTS (
			SELECT 1 FROM eval_daily_signals later WHERE later.user_id=s.user_id
			AND (later.evaluation_type,later.provider,later.model_id)=(s.evaluation_type,s.provider,s.model_id)
			AND later.aggregation_complete AND later.aggregated_at<=$4 AND later.local_date>s.local_date
			AND later.comparison_fingerprint<>s.comparison_fingerprint),false) current_series,
		coalesce(b.status='active' AND b.baseline_kind='fixed_condition' AND NOT b.config_unknown,false) approved_baseline
	FROM signal_series s FULL JOIN fixed_baselines b
		USING(evaluation_type,provider,model_id,comparison_fingerprint)
	LEFT JOIN eval_production_baselines h ON h.user_id=s.user_id AND h.id=s.baseline_id
		AND (h.evaluation_type,h.provider,h.model_id,h.comparison_fingerprint)=
			(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
	UNION ALL
	SELECT 'golden',t.evaluation_type,t.provider,t.model_id,r.fingerprint,r.scheduled_for::text,
		NULL,NULL,r.observed,CASE WHEN r.fingerprint IS NULL THEN 'historical_unknown'
			WHEN gb.status='retired' THEN 'retired'
			WHEN g.id IS NULL AND r.status='completed' AND r.plan->'full'='true' AND r.planned_count=50 AND r.valid_count>=45 AND r.coverage>=.9 THEN 'collecting'
			ELSE coalesce(g.status,'unavailable') END,coalesce(g.eligible_days,0),
		coalesce((` + auditGoldenComparisonStatusSQL + `)='comparable' AND r.status='completed'
		  AND r.plan->'full'='true' AND r.planned_count=50 AND r.valid_count>=45 AND r.coverage>=.9,false),
		r.valid_count,45,NULL,NULL,NULL,NULL,NULL,(` + auditGoldenComparisonStatusSQL + `),
		EXISTS (SELECT 1 FROM eval_schedules c WHERE c.user_id=r.user_id AND c.enabled
			AND c.dataset_version_id=r.dataset_version_id AND r.target_version_id=ANY(c.target_version_ids) AND t.enabled AND t.approved_at IS NOT NULL)
			AND NOT EXISTS (SELECT 1 FROM golden_days later WHERE later.dataset_version_id=r.dataset_version_id
				AND later.target_version_id=r.target_version_id AND later.scheduled_for>r.scheduled_for AND later.fingerprint IS DISTINCT FROM r.fingerprint),
		coalesce(g.status='active' AND g.approved_at IS NOT NULL AND gb.status='active' AND gb.retired_at IS NULL,false)
	FROM golden_series r JOIN eval_targets t ON t.id=r.target_version_id AND t.user_id=r.user_id
	LEFT JOIN LATERAL (SELECT * FROM eval_golden_series g WHERE g.user_id=r.user_id AND g.comparison_fingerprint=r.fingerprint
		ORDER BY (g.status='active') DESC,g.updated_at DESC,g.id DESC LIMIT 1) g ON true
	LEFT JOIN eval_baselines gb ON gb.id=g.baseline_id AND gb.user_id=g.user_id AND gb.comparison_fingerprint=g.comparison_fingerprint
	LEFT JOIN eval_baselines historical ON historical.id=r.baseline_id AND historical.user_id=r.user_id
		AND historical.comparison_fingerprint=r.fingerprint
	WHERE r.row_number=1
	UNION ALL
	SELECT 'golden',t.evaluation_type,t.provider,t.model_id,NULL,'',NULL,NULL,0,'unverified',0,false,
		0,45,NULL,NULL,NULL,NULL,NULL,'unknown',true,false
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
		count(*) FILTER (WHERE NOT comparable),
		count(*) FILTER (WHERE current_series),
		count(*) FILTER (WHERE current_series AND approved_baseline),
		count(*) FILTER (WHERE current_series AND comparable),
		count(*) FILTER (WHERE baseline_status='collecting'),
		count(*) FILTER (WHERE baseline_status='historical_unknown'),
		count(*) FILTER (WHERE baseline_status='retired'),
		count(*) FILTER (WHERE baseline_status IN ('unavailable','unverified'))
		FROM combined`, args...).
		Scan(&report.Coverage.ExpectedSeries, &report.Coverage.ComparableSeries, &report.Coverage.UnverifiedSeries, &report.Coverage.CurrentSeries, &report.Coverage.CurrentApprovedBaselineSeries,
			&report.Coverage.CurrentComparableSeries, &report.Coverage.CollectingSeries, &report.Coverage.HistoricalUnknownSeries,
			&report.Coverage.RetiredSeries, &report.Coverage.UnavailableSeries); err != nil || !include {
		return err
	}
	report.SeriesTruncated = report.Coverage.ExpectedSeries > evalLabAuditSeriesLimit
	rows, err := tx.Query(ctx, evalLabAuditSeriesSQL+`SELECT scope,evaluation_type,provider,model,fingerprint,latest_date,cutoff,revision,
		observed,baseline_status,baseline_days,comparable,valid,minimum_daily_count,confidence,criteria,routing_known,routing_total,tracking,comparison_status,current_series,approved_baseline
		FROM combined ORDER BY scope,evaluation_type,provider,model,fingerprint,latest_date DESC,baseline_status,comparable,valid LIMIT $5`,
		append(args, evalLabAuditSeriesLimit)...)
	if err != nil {
		return err
	}
	report.Series, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (EvalLabAuditSeries, error) {
		var s EvalLabAuditSeries
		err := row.Scan(&s.Scope, &s.EvaluationType, &s.Provider, &s.Model, &s.ComparisonFingerprint, &s.LatestDate, &s.AggregationCutoff, &s.Revision,
			&s.ObservedDays, &s.BaselineStatus, &s.BaselineDays, &s.Comparable, &s.ValidCount, &s.MinimumDailyCount, &s.ConfidenceSamples,
			&s.CriterionCount, &s.RoutingKnown, &s.RoutingTotal, &s.TrackingCoverage, &s.ComparisonStatus, &s.CurrentSeries, &s.ApprovedBaseline)
		return s, err
	})
	return err
}
