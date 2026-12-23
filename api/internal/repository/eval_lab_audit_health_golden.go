package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type evalLabAuditExecutionEvidence struct {
	EvalLabAuditDateEvidence
	ExecutionThroughDate string `json:"execution_through_date"`
	PeriodExpectedRuns   int    `json:"period_verified_expected_runs"`
	PeriodCompletedRuns  int    `json:"period_completed_runs"`
	PeriodObservedRuns   int    `json:"period_observed_pinned_runs"`
	LatestDayExpected    int    `json:"latest_due_day_expected_runs"`
	LatestDayMissing     int    `json:"latest_due_day_missing_runs"`
	LatestDayUnknown     bool   `json:"latest_due_day_configuration_unknown"`
	LatestDayDisabled    bool   `json:"latest_due_day_disabled"`
	LatestDayCompleted   int    `json:"latest_due_day_completed_runs"`

	ExpectedRuns      int `json:"verified_expected_runs"`
	UnknownDays       int `json:"schedule_unknown_days"`
	DisabledDays      int `json:"disabled_days"`
	NotDueDays        int `json:"not_due_days"`
	ObservedRuns      int `json:"observed_pinned_runs"`
	StartedRuns       int `json:"started_runs"`
	CompletedRuns     int `json:"completed_runs"`
	PartialRuns       int `json:"partial_runs"`
	FailedRuns        int `json:"failed_runs"`
	CanceledRuns      int `json:"canceled_runs"`
	UnfinishedRuns    int `json:"unfinished_runs"`
	OverdueUnfinished int `json:"overdue_unfinished_runs"`
	MissingRuns       int `json:"missing_verified_runs"`
	DuplicateRuns     int `json:"duplicate_runs"`
}

func evalLabAuditExecution(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditExecutionEvidence
	due := auditLatestGoldenDue(w.AsOf)
	e.EvalLabAuditDateEvidence = auditDateEvidence(w, due, auditNextDailySlot(w.AsOf))
	// Current operational freshness also covers today's slot, even when the
	// requested reporting period ends yesterday. Older ranges remain unchanged.
	executionUntil := w.Until
	today := auditLocalDay(w.AsOf)
	if executionUntil.Equal(today) {
		executionUntil = today.AddDate(0, 0, 1)
	}
	e.ExecutionThroughDate = executionUntil.AddDate(0, 0, -1).Format(time.DateOnly)
	err := tx.QueryRow(ctx, `
	WITH schedule_history AS MATERIALIZED (
		SELECT id,created_at,details->'schedule' AS schedule FROM eval_audit
		WHERE user_id=$1 AND action='schedule_saved' AND created_at<=$4
	), days AS (
		SELECT day::date, (day + interval '3 hours') AT TIME ZONE 'Asia/Tokyo' AS slot
		FROM generate_series($2::date::timestamp,($3::date-1)::timestamp,interval '1 day') day
	), configuration AS (
		SELECT d.*,h.schedule,h.schedule->>'enabled'='true' AS enabled,
		       h.schedule->>'dataset_version_id' AS dataset_id,
		       $4::timestamptz >= d.slot+interval '1 hour' AS due
		FROM days d LEFT JOIN LATERAL (
			SELECT a.schedule FROM schedule_history a WHERE a.created_at<d.slot
			ORDER BY a.created_at DESC,a.id DESC LIMIT 1
		) h ON true
	), expected AS (
		SELECT c.day,c.dataset_id,target.id
		FROM configuration c CROSS JOIN LATERAL jsonb_array_elements_text(
			CASE WHEN jsonb_typeof(c.schedule->'target_version_ids')='array'
			THEN c.schedule->'target_version_ids' ELSE '[]'::jsonb END) target(id)
		WHERE c.enabled AND c.due AND c.dataset_id IS NOT NULL
	), actual AS (
		SELECT r.scheduled_for,r.dataset_version_id,r.target_version_id,r.status,r.started_at,c.due
		FROM eval_runs r JOIN configuration c ON c.day=r.scheduled_for
		WHERE r.user_id=$1 AND r.run_mode='pinned_daily' AND r.created_at<=$4
	), keys AS (
		SELECT scheduled_for,dataset_version_id::text,target_version_id::text,count(*) AS n
		FROM actual GROUP BY 1,2,3
	)
	SELECT
		(SELECT count(*) FROM expected),
		(SELECT count(*) FROM configuration WHERE due AND (enabled IS NULL OR enabled AND (
			dataset_id IS NULL OR coalesce(jsonb_array_length(CASE WHEN jsonb_typeof(schedule->'target_version_ids')='array'
				THEN schedule->'target_version_ids' ELSE '[]'::jsonb END),0)=0))),
		(SELECT count(*) FROM configuration WHERE due AND NOT enabled),
		(SELECT count(*) FROM configuration WHERE NOT due),
		count(*), count(started_at),
		count(*) FILTER (WHERE status='completed'),
		count(*) FILTER (WHERE status='partial'),
		count(*) FILTER (WHERE status='failed'),
		count(*) FILTER (WHERE status='canceled'),
		count(*) FILTER (WHERE status IN ('queued','running')),
		count(*) FILTER (WHERE due AND status IN ('queued','running')),
		(SELECT count(*) FROM expected e LEFT JOIN keys k ON
			(k.scheduled_for,k.dataset_version_id,k.target_version_id)=(e.day,e.dataset_id,e.id) WHERE k.n IS NULL),
		(SELECT coalesce(sum(n-1),0) FROM keys WHERE n>1),
		max(scheduled_for)::text,
		(SELECT count(*) FROM expected WHERE day=least($5::date,$3::date-1)),
		(SELECT count(*) FROM expected e LEFT JOIN keys k ON
			(k.scheduled_for,k.dataset_version_id,k.target_version_id)=(e.day,e.dataset_id,e.id)
			WHERE e.day=least($5::date,$3::date-1) AND k.n IS NULL),
		coalesce((SELECT enabled IS NULL OR enabled AND (dataset_id IS NULL OR
			coalesce(jsonb_array_length(CASE WHEN jsonb_typeof(schedule->'target_version_ids')='array'
				THEN schedule->'target_version_ids' ELSE '[]'::jsonb END),0)=0)
			FROM configuration WHERE day=least($5::date,$3::date-1)),true),
		coalesce((SELECT NOT enabled FROM configuration WHERE day=least($5::date,$3::date-1)),false),
		count(*) FILTER (WHERE scheduled_for=least($5::date,$3::date-1) AND status='completed'),
        (SELECT count(*) FROM expected WHERE day < $6::date),
        count(*) FILTER (WHERE scheduled_for < $6::date AND status='completed'),
        count(*) FILTER (WHERE scheduled_for < $6::date)
	FROM actual`, user, w.From.Format(time.DateOnly), executionUntil.Format(time.DateOnly), w.AsOf, due.Format(time.DateOnly), w.Until.Format(time.DateOnly)).Scan(
		&e.ExpectedRuns, &e.UnknownDays, &e.DisabledDays, &e.NotDueDays, &e.ObservedRuns, &e.StartedRuns, &e.CompletedRuns,
		&e.PartialRuns, &e.FailedRuns, &e.CanceledRuns, &e.UnfinishedRuns, &e.OverdueUnfinished, &e.MissingRuns, &e.DuplicateRuns,
		&e.LatestObservedDate, &e.LatestDayExpected, &e.LatestDayMissing, &e.LatestDayUnknown, &e.LatestDayDisabled, &e.LatestDayCompleted, &e.PeriodExpectedRuns, &e.PeriodCompletedRuns, &e.PeriodObservedRuns)
	if err != nil {
		return "", "", nil, err
	}
	switch {
	case due.Before(w.From):
		e.ObservationStatus = "not_due"
	case e.LatestDayDisabled:
		e.ObservationStatus = "disabled"
	case e.LatestDayMissing > 0:
		e.ObservationStatus = "missing"
	case e.LatestDayUnknown:
		e.ObservationStatus = "unknown"
	case e.LatestDayExpected > 0 && e.LatestDayCompleted >= e.LatestDayExpected:
		e.ObservationStatus = "observed"
	case e.LatestDayExpected > 0:
		e.ObservationStatus = "provisional"
	}
	switch {
	case e.MissingRuns+e.FailedRuns+e.OverdueUnfinished > 0:
		return "critical", "pinned_daily_missing_failed_or_overdue", e, nil
	case e.PartialRuns+e.CanceledRuns+e.DuplicateRuns > 0:
		return "warning", "pinned_daily_partial_canceled_or_duplicate", e, nil
	case e.UnknownDays > 0:
		return "unknown", "historical_schedule_state_unavailable", e, nil
	case e.ExpectedRuns > 0:
		return "healthy", "verified_pinned_daily_slots_completed", e, nil
	case e.DisabledDays > 0:
		return "disabled", "schedule_disabled", e, nil
	default:
		return "not_due", "within_scheduling_grace", e, nil
	}
}

// A historical comparison requires the recorded comparison result and its
// original tenant-owned baseline. Approval of a newer baseline cannot supply it.
const auditGoldenComparisonStatusSQL = `
	CASE
		WHEN historical.id IS NULL THEN 'unknown'
		WHEN r.aggregate_metrics->'baseline_comparison'->>'status' IN ('comparable','insufficient_data')
			THEN r.aggregate_metrics->'baseline_comparison'->>'status'
		ELSE 'unknown'
	END`

type evalLabAuditGoldenCoverageEvidence struct {
	Planned                          int      `json:"planned"`
	Valid                            int      `json:"valid"`
	Pass                             int      `json:"pass"`
	Review                           int      `json:"review"`
	Error                            int      `json:"error"`
	Skipped                          int      `json:"skipped"`
	Pending                          int      `json:"pending_or_running"`
	Coverage                         *float64 `json:"coverage"`
	FrozenRuns                       int      `json:"frozen_runs"`
	UnderMinimumFrozenRuns           int      `json:"under_minimum_frozen_runs"`
	EligibleFrozenRuns               int      `json:"eligible_frozen_runs"`
	ApprovedBaselineReadyRuns        int      `json:"current_matching_approved_baseline_runs"`
	InsufficientComparisonRuns       int      `json:"insufficient_comparison_runs"`
	UnknownComparisonRuns            int      `json:"unknown_comparison_runs"`
	PreapprovalFrozenRuns            int      `json:"preapproval_frozen_runs"`
	UnverifiedComparisonRuns         int      `json:"unverified_comparison_runs"`
	ComparableFrozenRuns             int      `json:"comparable_frozen_runs"`
	EligibleRollingRuns              int      `json:"eligible_rolling_runs"`
	RollingRuns                      int      `json:"rolling_runs"`
	CollectingFrozenRuns             int      `json:"collecting_frozen_runs"`
	RetiredOrUnavailableBaselineRuns int      `json:"retired_or_unavailable_baseline_runs"`
}

func evalLabAuditGoldenCoverage(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditGoldenCoverageEvidence
	err := tx.QueryRow(ctx, `
	WITH runs AS (
		SELECT r.*,
			(r.run_mode='pinned_daily' AND r.rolling_version_id IS NULL) AS frozen,
			(r.status='completed' AND r.plan->'full'='true' AND r.planned_count=50 AND r.valid_count>=45 AND r.coverage>=.9)
				AS frozen_ready,
			EXISTS (SELECT 1 FROM eval_golden_series g JOIN eval_baselines b ON b.id=g.baseline_id AND b.user_id=g.user_id
				WHERE g.user_id=r.user_id AND g.comparison_fingerprint=r.plan->'manifest'->>'comparison_fingerprint'
				AND g.status='active' AND g.approved_at IS NOT NULL AND b.status='active' AND b.retired_at IS NULL
				AND b.comparison_fingerprint=g.comparison_fingerprint) AS approved_baseline_ready,
			EXISTS (SELECT 1 FROM eval_golden_series g WHERE g.user_id=r.user_id
				AND g.comparison_fingerprint=r.plan->'manifest'->>'comparison_fingerprint'
				AND (g.approved_at IS NOT NULL OR g.status='retired')) AS previously_approved,
			r.baseline_id IS NULL AND r.finished_at IS NOT NULL AND EXISTS (
                SELECT 1 FROM eval_baselines b WHERE b.user_id=r.user_id
                AND b.comparison_fingerprint=r.plan->'manifest'->>'comparison_fingerprint'
                AND b.status IN ('active','retired') AND b.activated_at IS NOT NULL AND b.activated_at<= $4
                GROUP BY b.comparison_fingerprint HAVING min(b.activated_at)>r.finished_at
            ) AND NOT EXISTS (
                SELECT 1 FROM eval_audit a JOIN eval_baselines b ON b.user_id=a.user_id AND b.id::text=a.details->>'baseline_id'
                WHERE a.user_id=r.user_id AND b.comparison_fingerprint=r.plan->'manifest'->>'comparison_fingerprint'
                AND a.created_at<=$4 AND (a.action='golden_series_restored' OR
                    (a.action='golden_series_approved' AND a.created_at<=r.finished_at))
            ) AS preapproval,
            (`+auditGoldenComparisonStatusSQL+`) AS comparison_status
		FROM eval_runs r LEFT JOIN eval_baselines historical ON historical.id=r.baseline_id AND historical.user_id=r.user_id
			AND historical.comparison_fingerprint=r.plan->'manifest'->>'comparison_fingerprint'
		WHERE r.user_id=$1 AND r.scheduled_for >= $2::date AND r.scheduled_for < $3::date
			AND r.created_at<=$4 AND (r.run_mode='pinned_daily' OR r.rolling_version_id IS NOT NULL)
	)
	SELECT coalesce(sum(planned_count),0),coalesce(sum(valid_count),0),coalesce(sum(pass_count),0),
		   coalesce(sum(review_count),0),coalesce(sum(error_count),0),coalesce(sum(skipped_count),0),
		   (SELECT count(*) FROM runs r JOIN eval_run_results x ON x.run_id=r.id WHERE x.status IN ('pending','running')),
		   sum(valid_count)::float8/nullif(sum(planned_count),0),
		   count(*) FILTER (WHERE frozen),count(*) FILTER (WHERE frozen AND status IN ('completed','partial','failed','canceled') AND frozen_ready IS NOT TRUE),
		   count(*) FILTER (WHERE frozen AND frozen_ready),
		   count(*) FILTER (WHERE frozen AND frozen_ready AND approved_baseline_ready),
		   count(*) FILTER (WHERE frozen AND frozen_ready AND comparison_status='comparable'),
		   count(*) FILTER (WHERE frozen AND frozen_ready AND comparison_status='insufficient_data'),
		   count(*) FILTER (WHERE frozen AND frozen_ready AND comparison_status='unknown'),
		   count(*) FILTER (WHERE rolling_version_id IS NOT NULL AND status='completed' AND coverage>=.9 AND valid_count>=36),
		   count(*) FILTER (WHERE rolling_version_id IS NOT NULL),
		   count(*) FILTER (WHERE frozen AND frozen_ready AND NOT approved_baseline_ready AND NOT previously_approved),
		   count(*) FILTER (WHERE frozen AND frozen_ready AND NOT approved_baseline_ready AND previously_approved),
           count(*) FILTER (WHERE frozen AND frozen_ready AND comparison_status='unknown' AND preapproval),
           count(*) FILTER (WHERE frozen AND frozen_ready AND comparison_status='unknown' AND NOT preapproval)
	FROM runs`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).
		Scan(&e.Planned, &e.Valid, &e.Pass, &e.Review, &e.Error, &e.Skipped, &e.Pending, &e.Coverage, &e.FrozenRuns,
			&e.UnderMinimumFrozenRuns, &e.EligibleFrozenRuns, &e.ApprovedBaselineReadyRuns, &e.ComparableFrozenRuns,
			&e.InsufficientComparisonRuns, &e.UnknownComparisonRuns, &e.EligibleRollingRuns, &e.RollingRuns, &e.CollectingFrozenRuns, &e.RetiredOrUnavailableBaselineRuns, &e.PreapprovalFrozenRuns, &e.UnverifiedComparisonRuns)
	if err != nil {
		return "", "", nil, err
	}
	switch {
	case e.FrozenRuns == 0:
		return "unknown", "no_frozen_runs", e, nil
	case e.UnderMinimumFrozenRuns > 0:
		return "degraded", "frozen_coverage_below_gate", e, nil
	case e.EligibleFrozenRuns == 0:
		return "unknown", "frozen_runs_unfinished", e, nil
	case e.InsufficientComparisonRuns > 0:
		return "degraded", "golden_historical_comparison_insufficient", e, nil
	case e.RetiredOrUnavailableBaselineRuns > 0:
		return "degraded", "approved_matching_golden_baseline_unavailable", e, nil
	case e.CollectingFrozenRuns > 0:
		return "collecting", "golden_baseline_collecting_or_pending_review", e, nil
	case e.UnverifiedComparisonRuns > 0:
		return "unknown", "golden_historical_comparison_unverified", e, nil
	case e.PreapprovalFrozenRuns > 0 && e.ComparableFrozenRuns == 0:
		return "collecting", "golden_preapproval_history", e, nil
	default:
		return "healthy", "golden_coverage_and_baseline_match", e, nil
	}
}
