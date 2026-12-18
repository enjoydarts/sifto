package repository

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type evalLabAuditBudgetEvidence struct {
	BudgetDay              string     `json:"budget_day"`
	DailyProviderAttempts  int        `json:"daily_provider_attempts"`
	DailyInFlightCalls     int        `json:"daily_in_flight_calls"`
	DailyCallsRemaining    *int       `json:"daily_calls_remaining"`
	DailyCallLimitReached  *bool      `json:"daily_call_limit_reached"`
	DailyBudgetAccounted   float64    `json:"daily_budget_accounted_usd"`
	DailyCostRemaining     *float64   `json:"daily_cost_remaining_usd"`
	Queued                 int        `json:"queued"`
	Running                int        `json:"running"`
	OldestQueuedAt         *time.Time `json:"oldest_queued_at"`
	OldestRunningAt        *time.Time `json:"oldest_running_at"`
	OldestAttemptExpiresAt *time.Time `json:"oldest_attempt_expires_at"`
	ExpiredAttempts        int        `json:"expired_attempts"`
	ProviderAttempts       int        `json:"provider_attempts"`
	UnknownPriceAttempts   int        `json:"finished_unpriced_provider_attempts"`
	ReservedUSD            float64    `json:"gross_reservations_usd"`
	KnownCostUSD           *float64   `json:"known_cost_usd"`
	BudgetAccountedUSD     float64    `json:"budget_accounted_usd"`
	SkippedDueToBudget     int        `json:"skipped_due_to_budget"`
	PeakDailyAccountedUSD  float64    `json:"peak_daily_accounted_usd"`
	PeakDailyCalls         int        `json:"peak_daily_provider_attempts"`
	PeakGroupAccountedUSD  float64    `json:"peak_group_accounted_usd"`
	CurrentDailyLimitUSD   *float64   `json:"current_daily_limit_usd"`
	CurrentCallLimit       *int       `json:"current_daily_call_limit"`
	CurrentGroupLimitUSD   *float64   `json:"current_group_limit_usd"`
	PeakDailyLimitRatio    *float64   `json:"peak_daily_against_current_limit_ratio"`
	PeakCallLimitRatio     *float64   `json:"peak_calls_against_current_limit_ratio"`
	PeakGroupLimitRatio    *float64   `json:"peak_group_against_current_limit_ratio"`
}

func evalLabAuditBudget(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditBudgetEvidence
	day := w.AsOf.In(evaluationReportingZone).Format(time.DateOnly)
	e.BudgetDay = day
	err := tx.QueryRow(ctx, `
	WITH reserved AS (
		SELECT a.*,r.experiment_group_id FROM eval_attempts a JOIN eval_runs r ON r.id=a.run_id AND r.user_id=a.user_id
		WHERE a.user_id=$1 AND a.reserved_day >= $2::date AND a.reserved_day < $3::date AND a.started_at<=$4
	), days AS (
		SELECT count(*) FILTER (WHERE provider_attempted) calls,sum(greatest(reserved_usd,coalesce(cost_usd,0))) accounted
		FROM reserved GROUP BY reserved_day
	), groups AS (
		SELECT sum(greatest(a.reserved_usd,coalesce(a.cost_usd,0))) accounted FROM eval_attempts a
		JOIN eval_runs r ON r.id=a.run_id AND r.user_id=a.user_id
		WHERE r.user_id=$1 AND a.started_at<=$4 AND r.experiment_group_id IN (SELECT experiment_group_id FROM reserved)
		GROUP BY r.experiment_group_id
	), queue AS (
		SELECT count(*) FILTER (WHERE status='queued') queued,count(*) FILTER (WHERE status='running') running,
			min(created_at) FILTER (WHERE status='queued') queued_at,min(started_at) FILTER (WHERE status='running') running_at
		FROM eval_runs WHERE user_id=$1 AND status IN ('queued','running') AND created_at<=$4
	), expiry AS (
		SELECT min(a.started_at)+interval '5 minutes' expires_at,
			   count(*) FILTER (WHERE a.started_at<$4::timestamptz-interval '5 minutes') expired
		FROM eval_attempts a JOIN eval_runs r ON r.id=a.run_id AND r.user_id=a.user_id
		WHERE a.user_id=$1 AND a.finished_at IS NULL AND a.started_at<=$4 AND r.status IN ('queued','running')
	), daily AS (
		SELECT count(*) FILTER(WHERE a.provider_attempted) calls,
			count(*) FILTER(WHERE a.provider_attempted AND a.finished_at IS NULL AND r.status IN ('queued','running')) in_flight,
			coalesce(sum(greatest(a.reserved_usd,coalesce(a.cost_usd,0))),0)::float8 accounted
		FROM eval_attempts a JOIN eval_runs r ON r.id=a.run_id AND r.user_id=a.user_id
		WHERE a.user_id=$1 AND a.reserved_day=$5::date AND a.started_at<=$4
	)
	SELECT (SELECT queued FROM queue),(SELECT running FROM queue),(SELECT queued_at FROM queue),(SELECT running_at FROM queue),
		(SELECT expires_at FROM expiry),(SELECT expired FROM expiry),
		count(*) FILTER (WHERE provider_attempted),count(*) FILTER (WHERE provider_attempted AND finished_at IS NOT NULL AND cost_usd IS NULL),
		coalesce(sum(reserved_usd),0)::float8,sum(cost_usd)::float8,coalesce(sum(greatest(reserved_usd,coalesce(cost_usd,0))),0)::float8,
		(SELECT count(*) FROM eval_runs r JOIN eval_run_results x ON x.run_id=r.id
			WHERE r.user_id=$1 AND x.error_code='budget_exhausted' AND x.finished_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND x.finished_at<least(($3::date::timestamp AT TIME ZONE 'Asia/Tokyo'),$4)),
		(SELECT coalesce(max(accounted),0)::float8 FROM days),(SELECT coalesce(max(calls),0) FROM days),
		(SELECT coalesce(max(accounted),0)::float8 FROM groups),
		(SELECT daily_cost_limit::float8 FROM eval_schedules WHERE user_id=$1),
		(SELECT call_limit FROM eval_schedules WHERE user_id=$1),
		(SELECT group_cost_limit::float8 FROM eval_schedules WHERE user_id=$1),
		(SELECT calls FROM daily),(SELECT in_flight FROM daily),(SELECT accounted FROM daily)
	FROM reserved`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf, day).
		Scan(&e.Queued, &e.Running, &e.OldestQueuedAt, &e.OldestRunningAt, &e.OldestAttemptExpiresAt, &e.ExpiredAttempts,
			&e.ProviderAttempts, &e.UnknownPriceAttempts, &e.ReservedUSD, &e.KnownCostUSD, &e.BudgetAccountedUSD, &e.SkippedDueToBudget,
			&e.PeakDailyAccountedUSD, &e.PeakDailyCalls, &e.PeakGroupAccountedUSD, &e.CurrentDailyLimitUSD, &e.CurrentCallLimit, &e.CurrentGroupLimitUSD,
			&e.DailyProviderAttempts, &e.DailyInFlightCalls, &e.DailyBudgetAccounted)
	if err != nil {
		return "", "", nil, err
	}
	if e.CurrentDailyLimitUSD != nil {
		value := e.PeakDailyAccountedUSD / *e.CurrentDailyLimitUSD
		e.PeakDailyLimitRatio = &value
	}
	if e.CurrentCallLimit != nil {
		e.PeakCallLimitRatio = evaluationFraction(e.PeakDailyCalls, *e.CurrentCallLimit)
		remaining := max(0, *e.CurrentCallLimit-e.DailyProviderAttempts)
		reached := e.DailyProviderAttempts >= *e.CurrentCallLimit
		e.DailyCallsRemaining = &remaining
		e.DailyCallLimitReached = &reached
	}
	if e.CurrentGroupLimitUSD != nil {
		value := e.PeakGroupAccountedUSD / *e.CurrentGroupLimitUSD
		e.PeakGroupLimitRatio = &value
	}
	if e.CurrentDailyLimitUSD != nil {
		remaining := max(0, *e.CurrentDailyLimitUSD-e.DailyBudgetAccounted)
		e.DailyCostRemaining = &remaining
	}
	switch {
	case e.ExpiredAttempts > 0:
		return "warning", "provider_attempt_past_recovery_deadline", e, nil
	case e.SkippedDueToBudget > 0:
		return "warning", "budget_guard_skipped_cases", e, nil
	case e.UnknownPriceAttempts > 0:
		return "unknown", "provider_attempt_price_unavailable", e, nil
	case e.ProviderAttempts == 0 && e.Queued+e.Running == 0:
		return "not_applicable", "no_lab_queue_or_attempts_observed", e, nil
	default:
		return "healthy", "no_expired_attempts_or_budget_skips_observed", e, nil
	}
}

type evalLabAuditReplayEvidence struct {
	Source              string    `json:"source"`
	RuleVersion         string    `json:"rule_version"`
	From                string    `json:"from"`
	To                  string    `json:"to"`
	AsOf                time.Time `json:"report_as_of"`
	SavedAt             time.Time `json:"saved_at"`
	RecordedDays        *int      `json:"recorded_days"`
	ReconstructedDays   *int      `json:"reconstructed_days"`
	NoObservationDays   *int      `json:"no_observation_days"`
	ObservationCoverage *float64  `json:"observation_coverage"`
}

func evalLabAuditReplay(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditReplayEvidence
	err := tx.QueryRow(ctx, `SELECT coalesce(summary->>'source',''),coalesce(summary->>'rule_version',''),period_start::text,
		period_end::text,as_of,created_at,
		CASE WHEN jsonb_typeof(summary->'recorded_days')='number' THEN (summary->>'recorded_days')::int END,
		CASE WHEN jsonb_typeof(summary->'reconstructed_days')='number' THEN (summary->>'reconstructed_days')::int END,
		CASE WHEN jsonb_typeof(summary->'no_observation_days')='number' THEN (summary->>'no_observation_days')::int END
		FROM eval_backtest_reports WHERE user_id=$1 AND created_at<=$2 ORDER BY created_at DESC,id DESC LIMIT 1`, user, w.AsOf).
		Scan(&e.Source, &e.RuleVersion, &e.From, &e.To, &e.AsOf, &e.SavedAt, &e.RecordedDays, &e.ReconstructedDays, &e.NoObservationDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return "unknown", "no_saved_backtest_report", nil, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	if !slices.Contains(replaySources, e.Source) && e.Source != "mock" {
		e.Source = "unknown"
	}
	if e.RuleVersion != "cusum-v1" {
		e.RuleVersion = "unknown"
	}
	if e.RecordedDays != nil && e.ReconstructedDays != nil && e.NoObservationDays != nil {
		observed := *e.RecordedDays + *e.ReconstructedDays
		e.ObservationCoverage = evaluationFraction(observed, observed+*e.NoObservationDays)
	}
	switch e.Source {
	case "mock", "unknown", "no_observations":
		return "unknown", "saved_backtest_without_verifiable_operational_observations", e, nil
	default:
		if e.ObservationCoverage == nil {
			return "unknown", "saved_backtest_coverage_unavailable", e, nil
		}
		return "healthy", "saved_backtest_evidence_available", e, nil
	}
}

type evalLabAuditIntegrityEvidence struct {
	TerminalRuns                 int `json:"terminal_runs_checked"`
	RunReferencesInvalid         int `json:"run_references_invalid"`
	TerminalCountsInvalid        int `json:"terminal_counts_invalid"`
	TerminalStateInvalid         int `json:"terminal_state_invalid"`
	BaselineReferencesInvalid    int `json:"baseline_references_invalid"`
	DuplicateDailySlots          int `json:"duplicate_daily_slots"`
	UsageScopeInvalid            int `json:"usage_scope_invalid"`
	UnlinkedLabUsage             int `json:"unlinked_lab_usage"`
	MissingResultHashes          int `json:"results_missing_manifest_hashes"`
	MissingComparisonFingerprint int `json:"missing_comparison_fingerprint"`
}

func evalLabAuditIntegrity(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	var e evalLabAuditIntegrityEvidence
	err := tx.QueryRow(ctx, `
	WITH runs AS (
		SELECT r.*,r.plan->'manifest'->>'comparison_fingerprint' AS fingerprint,
			r.status IN ('completed','partial','failed','canceled') AS terminal,
			(d.id IS NULL OR t.id IS NULL) AS bad_reference,
			r.baseline_id IS NOT NULL AND (b.id IS NULL OR b.comparison_fingerprint IS DISTINCT FROM r.plan->'manifest'->>'comparison_fingerprint')
				AS bad_baseline
		FROM eval_runs r
		LEFT JOIN eval_targets t ON t.id=r.target_version_id AND t.user_id=r.user_id
		LEFT JOIN eval_dataset_versions v ON v.id=r.dataset_version_id
		LEFT JOIN eval_datasets d ON d.id=v.dataset_id AND d.user_id=r.user_id
		LEFT JOIN eval_baselines b ON b.id=r.baseline_id AND b.user_id=r.user_id
		WHERE r.user_id=$1 AND r.scheduled_for >= $2::date AND r.scheduled_for < $3::date AND r.created_at<=$4
	), results AS (
		SELECT r.id,count(x.run_id) AS total,count(*) FILTER (WHERE x.status IN ('pending','running')) AS open,
			count(*) FILTER (WHERE x.status='pass') AS pass,count(*) FILTER (WHERE x.status='review') AS review,
			count(*) FILTER (WHERE x.status='error') AS errors,count(*) FILTER (WHERE x.status='skipped') AS skipped,
			count(*) FILTER (WHERE x.status IN ('pass','review') AND EXISTS (
				SELECT 1 FROM unnest(ARRAY['semantic_input_hash','prompt_hash','rubric_hash','format_hash',
					'decision_rules_hash','execution_config_hash','request_hash','comparison_fingerprint']) key
				WHERE nullif(x.manifest->>key,'') IS NULL)) AS missing_hashes,
			bool_or(i.dataset_version_id IS DISTINCT FROM r.dataset_version_id) FILTER (WHERE x.run_id IS NOT NULL) AS bad_case_reference
		FROM runs r LEFT JOIN eval_run_results x ON x.run_id=r.id
		LEFT JOIN eval_dataset_items i ON i.id=x.dataset_item_id WHERE r.terminal GROUP BY r.id
	), duplicates AS (
		SELECT count(*) FROM runs WHERE run_mode='pinned_daily'
		GROUP BY scheduled_for,dataset_version_id,target_version_id HAVING count(*)>1
	), usage AS (
		SELECT count(*) FILTER (WHERE u.eval_run_id IS NOT NULL AND (u.execution_scope<>'evaluation_lab'
			OR NOT EXISTS (SELECT 1 FROM eval_runs r WHERE r.id=u.eval_run_id AND r.user_id=u.user_id))) AS invalid_scope,
			count(*) FILTER (WHERE execution_scope='evaluation_lab' AND (eval_run_id IS NULL OR eval_case_key IS NULL)) AS unlinked
		FROM llm_usage_logs u WHERE u.user_id=$1 AND u.created_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
			AND u.created_at<least(($3::date::timestamp AT TIME ZONE 'Asia/Tokyo'),$4)
			AND (u.execution_scope='evaluation_lab' OR u.eval_run_id IS NOT NULL)
	)
	SELECT count(*) FILTER (WHERE r.terminal),count(*) FILTER (WHERE r.bad_reference OR x.bad_case_reference),
		count(*) FILTER (WHERE r.terminal AND r.status<>'canceled' AND (r.planned_count<>x.total OR r.valid_count<>r.pass_count+r.review_count
			OR (r.pass_count,r.review_count,r.error_count,r.skipped_count)<>(x.pass,x.review,x.errors,x.skipped))),
		count(*) FILTER (WHERE r.terminal AND (r.finished_at IS NULL OR x.open>0)),
		count(*) FILTER (WHERE r.bad_baseline),(SELECT count(*) FROM duplicates),
		(SELECT invalid_scope FROM usage),(SELECT unlinked FROM usage),count(*) FILTER (WHERE nullif(r.fingerprint,'') IS NULL),coalesce(sum(x.missing_hashes),0)
	FROM runs r LEFT JOIN results x ON x.id=r.id`, user, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly), w.AsOf).
		Scan(&e.TerminalRuns, &e.RunReferencesInvalid, &e.TerminalCountsInvalid, &e.TerminalStateInvalid, &e.BaselineReferencesInvalid,
			&e.DuplicateDailySlots, &e.UsageScopeInvalid, &e.UnlinkedLabUsage, &e.MissingComparisonFingerprint, &e.MissingResultHashes)
	if err != nil {
		return "", "", nil, err
	}
	switch {
	case e.RunReferencesInvalid+e.TerminalCountsInvalid+e.TerminalStateInvalid+e.BaselineReferencesInvalid+e.DuplicateDailySlots+e.UsageScopeInvalid > 0:
		return "degraded", "evaluation_integrity_mismatch", e, nil
	case e.MissingComparisonFingerprint+e.MissingResultHashes+e.UnlinkedLabUsage > 0:
		return "unknown", "missing_integrity_evidence", e, nil
	case e.TerminalRuns == 0:
		return "unknown", "no_terminal_runs_to_verify", e, nil
	default:
		return "healthy", "observed_terminal_run_invariants_hold", e, nil
	}
}
