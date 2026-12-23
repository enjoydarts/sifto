package repository

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const evalLabAuditSeriesLimit = 100

type EvalLabAuditHealthRepo struct{ db *pgxpool.Pool }

func NewEvalLabAuditHealthRepo(db *pgxpool.Pool) *EvalLabAuditHealthRepo {
	return &EvalLabAuditHealthRepo{db: db}
}

type EvalLabAuditCheck struct {
	DegradationKind string   `json:"degradation_kind,omitempty"`
	Key             string   `json:"key"`
	Status          string   `json:"status"`
	ReasonCodes     []string `json:"reason_codes"`
	Evidence        any      `json:"evidence,omitempty"`
	DetailTool      string   `json:"detail_tool"`
}

type EvalLabAuditCoverage struct {
	CurrentSeries                 int `json:"current_series"`
	CurrentApprovedBaselineSeries int `json:"current_approved_baseline_series"`
	CurrentComparableSeries       int `json:"current_comparable_series"`
	CollectingSeries              int `json:"collecting_series"`
	HistoricalUnknownSeries       int `json:"historical_unknown_series"`
	RetiredSeries                 int `json:"retired_series"`
	UnavailableSeries             int `json:"unavailable_series"`
	ExpectedSeries                int `json:"expected_series"`
	ComparableSeries              int `json:"comparable_series"`
	UnverifiedSeries              int `json:"unverified_series"`
}

type EvalLabAuditSeries struct {
	CurrentSeries         bool       `json:"current_series"`
	ApprovedBaseline      bool       `json:"approved_baseline"`
	Scope                 string     `json:"scope"`
	EvaluationType        string     `json:"evaluation_type"`
	Provider              string     `json:"provider"`
	Model                 string     `json:"model"`
	ComparisonFingerprint *string    `json:"comparison_fingerprint"`
	LatestDate            string     `json:"latest_date"`
	AggregationCutoff     *time.Time `json:"aggregation_cutoff,omitempty"`
	Revision              *int       `json:"revision,omitempty"`
	ObservedDays          int        `json:"observed_days"`
	BaselineStatus        string     `json:"baseline_status"`
	BaselineDays          int        `json:"baseline_days"`
	ComparisonStatus      *string    `json:"comparison_status,omitempty"`
	Comparable            bool       `json:"comparable"`
	ValidCount            int        `json:"valid_count"`
	MinimumDailyCount     *int       `json:"minimum_daily_count,omitempty"`
	ConfidenceSamples     *int       `json:"confidence_samples,omitempty"`
	CriterionCount        *int       `json:"criterion_count,omitempty"`
	RoutingKnown          *int       `json:"routing_known,omitempty"`
	RoutingTotal          *int       `json:"routing_total,omitempty"`
	TrackingCoverage      *float64   `json:"tracking_coverage,omitempty"`
}

type EvalLabAuditHealthReport struct {
	Checks           []EvalLabAuditCheck   `json:"checks"`
	Coverage         *EvalLabAuditCoverage `json:"coverage"`
	Series           []EvalLabAuditSeries  `json:"series,omitempty"`
	SeriesTruncated  bool                  `json:"series_truncated"`
	Limitations      []string              `json:"limitations"`
	RollingReadiness map[string]any        `json:"rolling_readiness,omitempty"`
}

func evalLabAuditCheck(key, tool, status, reason string, evidence any) EvalLabAuditCheck {
	check := EvalLabAuditCheck{Key: key, DetailTool: tool, Status: status, ReasonCodes: []string{reason}, Evidence: evidence}
	switch status {
	case "collecting":
		check.DegradationKind = "initial_readiness"
	case "critical", "warning", "degraded", "missing":
		check.DegradationKind = "operational_incident"
	}
	return check
}

type evalLabAuditHealthSection func(context.Context, pgx.Tx, string, EvalLabAuditWindow) (string, string, any, error)

func (r *EvalLabAuditHealthRepo) AuditHealth(ctx context.Context, user string, w EvalLabAuditWindow, includeSeries bool) (EvalLabAuditHealthReport, error) {
	var report EvalLabAuditHealthReport
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return report, err
	}
	defer tx.Rollback(ctx)
	report.Limitations = []string{
		"job_execution_covers_observed_tenant_work_only",
		"job_expired_runs_are_stale_observation_receipts_not_inngest_run_lease_expirations",
		"job_error_code_counts_can_overlap_generic_and_detail_codes",
		"historical_configuration_requires_retained_audit_evidence",
		"series_scope_is_observed_scheduled_or_has_a_retained_production_baseline",
		"current_production_series_is_latest_observed_configuration_per_model",
		"current_snapshot_does_not_reconstruct_historical_state",
		"pair_coverage_legacy_observed_mean_is_not_population_coverage",
	}
	report.Series = []EvalLabAuditSeries{}
	sections := []struct {
		key, tool string
		read      evalLabAuditHealthSection
	}{
		{"production_config", "get_eval_datasets", evalLabAuditConfig},
		{"golden_execution", "get_eval_run_history", evalLabAuditExecution},
		{"golden_coverage", "get_eval_golden_series", evalLabAuditGoldenCoverage},
		{"production_freshness", "get_eval_leading_signals", evalLabAuditFreshness},
		{"detector_readiness", "get_eval_baseline_transitions", evalLabAuditDetector},
		{"queue_and_budget", "get_eval_run_history", evalLabAuditBudget},
		{"replay_readiness", "get_eval_backtests", evalLabAuditReplay},
		{"data_integrity", "get_eval_lab_job_history", evalLabAuditIntegrity},
		{"job_execution", "get_eval_lab_job_history", evalLabAuditJobExecution},
	}
	var sourcesRead int
	for _, section := range sections {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return report, err
		}
		status, reason, evidence, err := section.read(ctx, sp, user, w)
		if err != nil {
			_ = sp.Rollback(ctx)
			report.Checks = append(report.Checks, evalLabAuditCheck(section.key, section.tool, "unknown", "source_unavailable", nil))
			continue
		}
		if err := sp.Commit(ctx); err != nil {
			return report, err
		}
		sourcesRead++
		check := evalLabAuditCheck(section.key, section.tool, status, reason, evidence)
		if section.key == "job_execution" {
			if jobEvidence, ok := evidence.(evalLabJobHealthEvidence); ok && jobEvidence.ExpiredObservations > 0 && reason != "job_observation_expired" {
				check.ReasonCodes = append(check.ReasonCodes, "job_observation_expired")
			}
		}
		report.Checks = append(report.Checks, check)
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return report, err
	}
	report.Coverage = &EvalLabAuditCoverage{}
	if err := evalLabAuditLoadSeries(ctx, sp, user, w, includeSeries, &report); err != nil {
		_ = sp.Rollback(ctx)
		report.Coverage = nil
		report.Series = []EvalLabAuditSeries{}
		report.SeriesTruncated = false
		report.Limitations = append(report.Limitations, "series_coverage_unavailable")
	} else if err := sp.Commit(ctx); err != nil {
		return report, err
	}
	if sourcesRead == 0 && report.Coverage == nil {
		return report, errors.New("evaluation lab health sources unavailable")
	}
	shadowTx, err := tx.Begin(ctx)
	if err != nil {
		return report, err
	}
	if report.RollingReadiness, err = rollingShadowReadiness(ctx, shadowTx, user, w); err != nil {
		_ = shadowTx.Rollback(ctx)
		report.RollingReadiness = map[string]any{"shadow": true, "status": "source_unavailable"}
	} else if err := shadowTx.Commit(ctx); err != nil {
		return report, err
	}
	return report, tx.Commit(ctx)
}

func auditLocalDay(t time.Time) time.Time {
	t = t.In(evaluationReportingZone)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, evaluationReportingZone)
}

func auditLatestSignalDue(asOf time.Time) time.Time {
	today := auditLocalDay(asOf)
	if asOf.Before(today.Add(4 * time.Hour)) {
		return today.AddDate(0, 0, -2)
	}
	return today.AddDate(0, 0, -1)
}

// Audit calendar dates describe different observation clocks. A scheduled slot
// opens at 03:00 JST; a daily report is due after the one-hour grace.
type EvalLabAuditDateEvidence struct {
	LatestRequestedDate string    `json:"latest_requested_date"`
	RequestedDateStatus string    `json:"requested_date_status"`
	LatestDueDate       string    `json:"latest_due_date"`
	LatestObservedDate  *string   `json:"latest_observed_date"`
	NextExpectedAt      time.Time `json:"next_expected_at"`
	ObservationStatus   string    `json:"observation_status"`
}

func auditDateEvidence(w EvalLabAuditWindow, due time.Time, next time.Time) EvalLabAuditDateEvidence {
	requested := w.Until.AddDate(0, 0, -1)
	requestedStatus := "due"
	if requested.After(due) {
		requestedStatus = "not_due"
	}
	if requested.Equal(auditLocalDay(w.AsOf)) && requested.After(due) {
		requestedStatus = "provisional"
	}
	return EvalLabAuditDateEvidence{
		RequestedDateStatus: requestedStatus,
		LatestRequestedDate: w.Until.AddDate(0, 0, -1).Format(time.DateOnly),
		LatestDueDate:       due.Format(time.DateOnly),
		NextExpectedAt:      next,
		ObservationStatus:   "unknown",
	}
}

func auditNextDailySlot(asOf time.Time) time.Time {
	slot := auditLocalDay(asOf).Add(3 * time.Hour)
	if !asOf.Before(slot) {
		slot = slot.AddDate(0, 0, 1)
	}
	return slot
}

func auditLatestGoldenDue(asOf time.Time) time.Time {
	return auditLatestSignalDue(asOf).AddDate(0, 0, 1)
}

func auditLatestMatureCohort(asOf time.Time) time.Time {
	return auditLocalDay(asOf).AddDate(0, 0, -2)
}

type evalLabAuditConfigEvidence struct {
	ProductionConfigured bool                  `json:"production_configured"`
	ProductionEnabled    bool                  `json:"production_enabled"`
	CUSUMAllowance       float64               `json:"cusum_allowance"`
	CUSUMThreshold       float64               `json:"cusum_threshold"`
	Schedule             *evalLabAuditSchedule `json:"schedule"`
	TargetCount          int                   `json:"target_count"`
	EligibleTargets      int                   `json:"eligible_targets"`
}

type evalLabAuditSchedule struct {
	Enabled        bool                 `json:"enabled"`
	Cron           string               `json:"cron"`
	Timezone       string               `json:"timezone"`
	CaseLimit      int                  `json:"case_limit"`
	CallLimit      int                  `json:"call_limit"`
	GroupLimitUSD  float64              `json:"group_cost_limit_usd"`
	DailyLimitUSD  float64              `json:"daily_cost_limit_usd"`
	DatasetVersion *int                 `json:"dataset_version"`
	DatasetStatus  *string              `json:"dataset_status"`
	ContentHash    *string              `json:"content_hash"`
	ReviewedCases  int                  `json:"reviewed_cases"`
	DatasetCases   int                  `json:"dataset_cases"`
	Targets        []evalLabAuditTarget `json:"targets"`
}

type evalLabAuditTarget struct {
	Provider   string     `json:"provider"`
	Model      string     `json:"model"`
	Enabled    bool       `json:"enabled"`
	ApprovedAt *time.Time `json:"approved_at"`
}

func evalLabAuditProductionConfig(ctx context.Context, tx pgx.Tx, user string) (evalLabAuditConfigEvidence, error) {
	var e evalLabAuditConfigEvidence
	e.CUSUMAllowance, e.CUSUMThreshold = defaultProductionDetectorRules.Allowance, defaultProductionDetectorRules.Threshold
	err := tx.QueryRow(ctx, `SELECT enabled,cusum_allowance,cusum_threshold FROM eval_lab_production_settings WHERE user_id=$1`, user).
		Scan(&e.ProductionEnabled, &e.CUSUMAllowance, &e.CUSUMThreshold)
	e.ProductionConfigured = err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return e, err
}

func evalLabAuditConfig(ctx context.Context, tx pgx.Tx, user string, _ EvalLabAuditWindow) (string, string, any, error) {
	e, err := evalLabAuditProductionConfig(ctx, tx, user)
	if err != nil {
		return "", "", nil, err
	}
	s := evalLabAuditSchedule{Targets: []evalLabAuditTarget{}}
	err = tx.QueryRow(ctx, `SELECT s.enabled,s.cron,s.timezone,s.case_limit,s.call_limit,s.group_cost_limit::float8,
		s.daily_cost_limit::float8,v.version,v.status,v.content_hash,
		(SELECT count(*) FROM eval_dataset_items x WHERE x.dataset_version_id=v.id AND x.reviewed_at IS NOT NULL),
		(SELECT count(*) FROM eval_dataset_items x WHERE x.dataset_version_id=v.id),cardinality(s.target_version_ids)
		FROM eval_schedules s
		LEFT JOIN eval_dataset_versions v ON v.id=s.dataset_version_id AND EXISTS (
			SELECT 1 FROM eval_datasets d WHERE d.id=v.dataset_id AND d.user_id=s.user_id)
		WHERE s.user_id=$1`, user).Scan(&s.Enabled, &s.Cron, &s.Timezone, &s.CaseLimit, &s.CallLimit, &s.GroupLimitUSD,
		&s.DailyLimitUSD, &s.DatasetVersion, &s.DatasetStatus, &s.ContentHash, &s.ReviewedCases, &s.DatasetCases, &e.TargetCount)
	if errors.Is(err, pgx.ErrNoRows) {
		if !e.ProductionConfigured {
			return "unknown", "monitoring_not_configured", e, nil
		}
		return "degraded", "golden_schedule_unconfigured", e, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	e.Schedule = &s
	rows, err := tx.Query(ctx, `SELECT t.provider,t.model_id,t.enabled,t.approved_at FROM eval_schedules s
		JOIN eval_targets t ON t.user_id=s.user_id AND t.id=ANY(s.target_version_ids)
		WHERE s.user_id=$1 ORDER BY t.provider,t.model_id,t.id LIMIT 8`, user)
	if err != nil {
		return "", "", nil, err
	}
	s.Targets, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (evalLabAuditTarget, error) {
		var t evalLabAuditTarget
		err := row.Scan(&t.Provider, &t.Model, &t.Enabled, &t.ApprovedAt)
		return t, err
	})
	if err != nil {
		return "", "", nil, err
	}
	for _, t := range s.Targets {
		if t.Enabled && t.ApprovedAt != nil {
			e.EligibleTargets++
		}
	}
	switch {
	case !s.Enabled && !e.ProductionEnabled:
		return "disabled", "monitoring_disabled", e, nil
	case s.Enabled && (s.DatasetStatus == nil || *s.DatasetStatus != "published" || s.ContentHash == nil || s.DatasetCases != 50 ||
		s.ReviewedCases != s.DatasetCases || e.EligibleTargets == 0 || e.EligibleTargets != e.TargetCount):
		return "degraded", "golden_schedule_ineligible", e, nil
	case s.Enabled && s.DatasetCases*e.EligibleTargets > s.CaseLimit:
		return "degraded", "golden_schedule_case_limit_below_planned_cases", e, nil
	case !s.Enabled || !e.ProductionEnabled:
		return "degraded", "monitoring_partially_disabled", e, nil
	default:
		return "healthy", "monitoring_configured", e, nil
	}
}
