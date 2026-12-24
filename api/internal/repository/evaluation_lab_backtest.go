package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/rollingbaseline"
	"github.com/jackc/pgx/v5"
)

type EvaluationReplayOptions struct {
	BaselineStart string                  `json:"baseline_start"`
	BaselineEnd   string                  `json:"baseline_end"`
	PeriodStart   string                  `json:"period_start"`
	PeriodEnd     string                  `json:"period_end"`
	AsOf          time.Time               `json:"as_of"`
	IncidentAt    *time.Time              `json:"incident_at,omitempty"`
	Timezone      string                  `json:"timezone"`
	CutoffHour    int                     `json:"cutoff_hour"`
	RuleVersion   string                  `json:"rule_version"`
	Minimum       int                     `json:"minimum_daily_count"`
	Rules         ProductionDetectorRules `json:"rules"`
	Study         bool                    `json:"study,omitempty"`
	QuietWindows  []EvaluationQuietWindow `json:"quiet_windows,omitempty"`
	IncidentEnd   *time.Time              `json:"incident_end,omitempty"`
	RollingConfig *rollingbaseline.Config `json:"rolling_config,omitempty"`
	GitCommit     string                  `json:"git_commit,omitempty"`
}

type EvaluationBacktestSummary struct {
	EvaluationReplayOptions
	Source              string                         `json:"source"`
	RecordedDays        int                            `json:"recorded_days"`
	ReconstructedDays   int                            `json:"reconstructed_days"`
	NoObservationDays   int                            `json:"no_observation_days"`
	Metrics             []EvaluationBacktestMetric     `json:"metrics"`
	Limitations         []string                       `json:"limitations"`
	SchemaVersion       int                            `json:"schema_version,omitempty"`
	StudyID             string                         `json:"study_id,omitempty"`
	SnapshotHash        string                         `json:"snapshot_hash,omitempty"`
	GoldenObservations  int                            `json:"golden_observations,omitempty"`
	RollingAlgorithm    string                         `json:"rolling_algorithm,omitempty"`
	DetectorComparisons []EvaluationDetectorComparison `json:"detector_comparisons,omitempty"`
}

type EvaluationBacktestMetric struct {
	Scope                   string     `json:"scope"`
	SeriesKey               string     `json:"series_key"`
	Kind                    string     `json:"evaluation_type"`
	Provider                string     `json:"provider"`
	Model                   string     `json:"model_id"`
	Fingerprint             string     `json:"comparison_fingerprint"`
	Metric                  string     `json:"metric"`
	Unit                    string     `json:"unit"`
	ComparisonStatus        string     `json:"comparison_status"`
	BaselineDays            int        `json:"baseline_days"`
	BaselineCount           int        `json:"baseline_count"`
	Baseline                *float64   `json:"baseline"`
	ValidDays               int        `json:"valid_days"`
	MissingDays             int        `json:"missing_days"`
	MissingRate             *float64   `json:"missing_rate"`
	LatestNumerator         *float64   `json:"latest_numerator"`
	LatestDenominator       int        `json:"latest_denominator"`
	LatestCoverage          *float64   `json:"latest_coverage"`
	LatestRevision          int        `json:"latest_revision"`
	FirstCandidateDay       string     `json:"first_candidate_day,omitempty"`
	FirstDetectedDay        string     `json:"first_detected_day,omitempty"`
	FirstPossibleAlert      *time.Time `json:"first_possible_alert,omitempty"`
	FirstAlertAfterIncident *time.Time `json:"first_alert_after_incident,omitempty"`
	Direction               string     `json:"direction,omitempty"`
	Reason                  string     `json:"reason,omitempty"`
	DelayHours              *float64   `json:"detection_delay_hours"`
	LeadBeforeCostHours     *float64   `json:"lead_before_cost_hours"`
	AlertEpisodes           int        `json:"alert_episodes"`
	PreIncidentValidDays    int        `json:"pre_incident_valid_days"`
	PreIncidentAlerts       int        `json:"pre_incident_alerts"`
	AlertsPer30ValidDays    *float64   `json:"pre_incident_alerts_per_30_valid_days"`
	RecoveryDay             string     `json:"recovery_day,omitempty"`
	FirstIncidentDays       int        `json:"first_incident_days"`
}

type evaluationReplayDatum struct {
	Scope       string
	Kind        string
	Provider    string
	Model       string
	Fingerprint string
	Metric      string
	Numerator   float64
	Denominator int
	Coverage    *float64
	Unknown     bool
	Incomplete  bool
	Revision    int
}

type evaluationReplayDay struct {
	Day       time.Time
	Available time.Time
	Data      []evaluationReplayDatum
}

var replayLimitations = []string{
	"Snapshots and retained rows are bounded by each daily cutoff. Overwritten historical rows and arrivals without a timestamp cannot be recovered.",
	"Historical unknown configurations are diagnostic; no historical Golden evaluation is generated.",
}

func (o *EvaluationReplayOptions) validate() ([4]time.Time, error) {
	var days [4]time.Time
	for i, raw := range []string{o.BaselineStart, o.BaselineEnd, o.PeriodStart, o.PeriodEnd} {
		d, err := time.ParseInLocation(time.DateOnly, raw, evaluationReportingZone)
		if err != nil {
			return days, fmt.Errorf("invalid replay date %q", raw)
		}
		days[i] = d
	}
	if days[1].Before(days[0]) || !days[2].After(days[1]) || days[3].Before(days[2]) ||
		days[3].Sub(days[0]) > 366*24*time.Hour {
		return days, fmt.Errorf("specify non-overlapping baseline and comparison periods within 366 days")
	}
	if o.Timezone != "Asia/Tokyo" || o.RuleVersion != "cusum-v1" || o.CutoffHour < 0 || o.CutoffHour > 23 ||
		o.AsOf.IsZero() || o.AsOf.After(time.Now()) || !o.AsOf.After(days[0]) || o.AsOf.Before(days[1].AddDate(0, 0, 1).Add(time.Duration(o.CutoffHour)*time.Hour)) ||
		o.Minimum < 1 || o.Minimum > 10000 ||
		!(o.Rules.Allowance > 0 && o.Rules.Allowance < 1) || !(o.Rules.Threshold > 0 && o.Rules.Threshold <= 10) {
		return days, fmt.Errorf("invalid replay settings or baseline cutoff; use Asia/Tokyo and cusum-v1")
	}
	if err := validateStudyOptions(*o, days); err != nil {
		return days, err
	}
	return days, nil
}

// ReplayEvaluationLab is strictly read-only. A historical revision is preferred;
// when none existed, explicitly label reconstruction from still-available logs.
func (r *EvaluationLabProductionRepo) ReplayEvaluationLab(ctx context.Context, user string, options EvaluationReplayOptions) (EvaluationBacktestSummary, error) {
	dates, err := options.validate()
	if err != nil {
		return EvaluationBacktestSummary{}, err
	}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return EvaluationBacktestSummary{}, err
	}
	defer tx.Rollback(ctx)
	result := EvaluationBacktestSummary{
		EvaluationReplayOptions: options, Metrics: []EvaluationBacktestMetric{},
		Limitations: slices.Clone(replayLimitations),
	}
	var days []evaluationReplayDay
	for day := dates[0]; !day.After(dates[3]); day = day.AddDate(0, 0, 1) {
		cutoff := day.AddDate(0, 0, 1).Add(time.Duration(options.CutoffHour) * time.Hour)
		if cutoff.After(options.AsOf) {
			continue
		}
		daily, recorded, err := loadEvaluationReplayDay(ctx, tx, user, day.Format(time.DateOnly), cutoff)
		if err != nil {
			return EvaluationBacktestSummary{}, fmt.Errorf("replay %s: %w", day.Format(time.DateOnly), err)
		}
		switch {
		case recorded:
			result.RecordedDays++
		case len(daily) != 0:
			result.ReconstructedDays++
		default:
			result.NoObservationDays++
		}
		days = append(days, evaluationReplayDay{Day: day, Available: cutoff, Data: daily})
	}
	switch {
	case result.RecordedDays > 0 && result.ReconstructedDays > 0:
		result.Source = "mixed_revision_and_reconstruction"
	case result.RecordedDays > 0:
		result.Source = "recorded_daily_revisions"
	case result.ReconstructedDays > 0:
		result.Source = "as_of_log_reconstruction"
	default:
		result.Source = "no_observations"
	}
	result.Metrics = replayEvaluationDays(days, dates[1], dates[2], options)
	if options.Study {
		result.SchemaVersion = 2
		result.RollingAlgorithm = rollingbaseline.AlgorithmVersion
		studyDays := make([]evaluationReplayDay, len(days))
		copy(studyDays, days)
		for i := range studyDays {
			golden, err := loadGoldenReplayDay(ctx, tx, user, studyDays[i].Day.Format(time.DateOnly), studyDays[i].Available)
			if err != nil {
				return EvaluationBacktestSummary{}, err
			}
			result.GoldenObservations += len(golden)
			studyDays[i].Data = append(slices.Clone(studyDays[i].Data), golden...)
			slices.SortFunc(studyDays[i].Data, func(a, b evaluationReplayDatum) int {
				return strings.Compare(strings.Join([]string{a.Scope, a.Kind, a.Provider, a.Model, a.Fingerprint, a.Metric}, "|"), strings.Join([]string{b.Scope, b.Kind, b.Provider, b.Model, b.Fingerprint, b.Metric}, "|"))
			})
		}
		result.DetectorComparisons = replayDetectorStudy(studyDays, dates[1], dates[2], options)
		snapshot, err := json.Marshal(studyDays)
		if err != nil {
			return EvaluationBacktestSummary{}, err
		}
		snapshotDigest := sha256.Sum256(snapshot)
		result.SnapshotHash = hex.EncodeToString(snapshotDigest[:])
		encoded, err := json.Marshal(struct {
			Options      EvaluationReplayOptions
			SnapshotHash string
			Rows         []EvaluationDetectorComparison
		}{options, result.SnapshotHash, result.DetectorComparisons})
		if err != nil {
			return EvaluationBacktestSummary{}, err
		}
		digest := sha256.Sum256(encoded)
		result.StudyID = hex.EncodeToString(digest[:])
	}
	return result, tx.Commit(ctx)
}

type replaySignal struct {
	Kind          string `json:"evaluation_type"`
	Provider      string `json:"provider"`
	Model         string `json:"model_id"`
	Fingerprint   string `json:"comparison_fingerprint"`
	Unknown       bool   `json:"config_unknown"`
	Complete      *bool  `json:"aggregation_complete"`
	Revision      int    `json:"revision"`
	Pass          int    `json:"pass_count"`
	Valid         int    `json:"valid_count"`
	Routes        int    `json:"unique_routing_attempts"`
	Requested     int    `json:"review_requested_count"`
	Continued     int    `json:"direct_continue_count"`
	ConfidenceN   int    `json:"confidence_sample_count"`
	ConfidenceLow int    `json:"low_confidence_count"`
	Criteria      map[string]struct {
		ThresholdN int `json:"threshold_count"`
		Low        int `json:"low_count"`
	} `json:"criterion_distribution"`
}

func loadEvaluationReplayDay(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) ([]evaluationReplayDatum, bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT v.snapshot
		FROM eval_daily_signals s CROSS JOIN LATERAL (
			SELECT snapshot FROM (
				SELECT s.aggregated_at AS cutoff, s.revision, to_jsonb(s) AS snapshot
				UNION ALL SELECT r.aggregation_cutoff,r.revision,r.snapshot
				FROM eval_daily_signal_revisions r WHERE r.signal_day_id=s.id
			) revisions WHERE revisions.cutoff <= $3::timestamptz
			ORDER BY revisions.cutoff DESC, revisions.revision DESC LIMIT 1
		) v
		WHERE s.user_id=$1 AND s.local_date=$2::date AND s.signal_source='production'`, user, day, cutoff)
	if err != nil {
		return nil, false, err
	}
	read := func(row pgx.CollectableRow) (replaySignal, error) {
		var s replaySignal
		err := row.Scan(&s)
		return s, err
	}
	signals, err := pgx.CollectRows(rows, read)
	if err != nil {
		return nil, false, err
	}
	recorded := len(signals) > 0
	if !recorded {
		rows, err = tx.Query(ctx, productionDailyRowsSQL+`
			SELECT jsonb_build_object('evaluation_type',kind,'provider',provider,'model_id',model,'comparison_fingerprint',series,
				'config_unknown',config_unknown,'pass_count',pass_count,'valid_count',valid_count,
				'unique_routing_attempts',route_total,'review_requested_count',requested,'direct_continue_count',continued,
				'confidence_sample_count',confidence_count,'low_confidence_count',low_confidence_count,
				'criterion_distribution',criterion_distribution)
			FROM production_rows`, user, day, cutoff)
		if err != nil {
			return nil, false, err
		}
		signals, err = pgx.CollectRows(rows, read)
		if err != nil {
			return nil, false, err
		}
	}
	var daily []evaluationReplayDatum
	for _, signal := range signals {
		add := func(metric string, numerator, denominator int, coverage *float64) {
			if denominator > 0 {
				daily = append(daily, evaluationReplayDatum{
					Kind: signal.Kind, Provider: signal.Provider, Model: signal.Model, Fingerprint: signal.Fingerprint,
					Metric: metric, Numerator: float64(numerator), Denominator: denominator,
					Coverage: coverage, Unknown: signal.Unknown, Incomplete: signal.Complete != nil && !*signal.Complete, Revision: signal.Revision,
				})
			}
		}
		if signal.Provider == "routing" {
			n := signal.Requested + signal.Continued
			add("escalation_requested_rate", signal.Requested, n, evaluationFraction(n, signal.Routes))
			continue
		}
		add("pass_rate", signal.Pass, signal.Valid, nil)
		add("low_confidence_rate", signal.ConfidenceLow, signal.ConfidenceN, evaluationFraction(signal.ConfidenceN, signal.Valid))
		for name, c := range signal.Criteria {
			add("criterion_low_rate:"+name, c.Low, c.ThresholdN, evaluationFraction(c.ThresholdN, signal.Valid))
		}
	}
	// Total execution-day cost is a comparison series, not an article-cohort estimate.
	var knownCost *float64
	var priced, all int
	if err := tx.QueryRow(ctx, `
		SELECT sum(estimated_cost_usd) FILTER(WHERE estimated_cost_usd>=0 AND pricing_source<>'' AND pricing_source NOT LIKE 'unknown%'),
			count(*) FILTER(WHERE estimated_cost_usd>=0 AND pricing_source<>'' AND pricing_source NOT LIKE 'unknown%'),count(*)
		FROM llm_usage_logs WHERE user_id=$1 AND execution_scope='production'
		AND created_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
		AND created_at<(($2::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo') AND created_at<=$3::timestamptz`,
		user, day, cutoff).Scan(&knownCost, &priced, &all); err != nil {
		return nil, false, err
	}
	if knownCost != nil && all > 0 {
		daily = append(daily, evaluationReplayDatum{
			Kind: "all", Provider: "all", Model: "all", Metric: "execution_day_estimated_cost_usd",
			Fingerprint: "recorded_estimates_v1", Numerator: *knownCost, Denominator: all,
			Coverage: evaluationFraction(priced, all),
		})
	}
	return daily, recorded, nil
}

type replaySample struct {
	day       time.Time
	available time.Time
	value     evaluationReplayDatum
}

func replaySeriesKey(data evaluationReplayDatum) string {
	key := strings.Join([]string{data.Kind, data.Provider, data.Model, data.Fingerprint, data.Metric}, "|")
	if data.Scope == "golden" {
		return "golden|" + key
	}
	return key
}

func replayEvaluationDays(days []evaluationReplayDay, baselineEnd, comparisonStart time.Time, o EvaluationReplayOptions) []EvaluationBacktestMetric {
	groups := make(map[string][]replaySample)
	totalComparisonDays := 0
	for _, day := range days {
		if !day.Day.Before(comparisonStart) {
			totalComparisonDays++
		}
		for _, data := range day.Data {
			key := replaySeriesKey(data)
			groups[key] = append(groups[key], replaySample{day.Day, day.Available, data})
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]EvaluationBacktestMetric, 0, len(keys))
	for _, key := range keys {
		samples := groups[key]
		first := samples[0].value
		scope := first.Scope
		if scope == "" {
			scope = "production"
		}
		m := EvaluationBacktestMetric{Scope: scope, SeriesKey: key, Kind: first.Kind, Provider: first.Provider,
			Model: first.Model, Fingerprint: first.Fingerprint, Metric: first.Metric, Unit: "ratio", ComparisonStatus: "baseline_missing"}
		isCost := first.Metric == "execution_day_estimated_cost_usd"
		if isCost {
			m.Unit = "USD/day"
		}
		minimum := o.Minimum
		if scope == "golden" {
			minimum = 45
		}
		if strings.HasPrefix(first.Metric, "criterion_low_rate:") && minimum > 40 {
			minimum = 40
		}
		eligible := func(v evaluationReplayDatum) bool {
			if o.Study && v.Incomplete {
				return false
			}
			if v.Denominator < minimum {
				return false
			}
			if v.Coverage == nil {
				return true
			}
			floor := .90
			if isCost {
				floor = .95
			}
			return *v.Coverage >= floor
		}
		var baselineValues []float64
		var baselineSum float64
		for _, sample := range samples {
			if !sample.day.After(baselineEnd) && eligible(sample.value) {
				baselineValues = append(baselineValues, sample.value.Numerator)
				baselineSum += sample.value.Numerator
				m.BaselineCount += sample.value.Denominator
			}
		}
		m.BaselineDays = len(baselineValues)
		if m.BaselineDays >= 7 {
			baseline := baselineSum / float64(m.BaselineCount)
			if isCost {
				slices.Sort(baselineValues)
				baseline = (baselineValues[(len(baselineValues)-1)/2] + baselineValues[len(baselineValues)/2]) / 2
			}
			m.Baseline = &baseline
			if first.Unknown {
				m.ComparisonStatus = "historical_configuration_unknown"
			} else {
				m.ComparisonStatus = "comparable"
			}
			if isCost && baseline == 0 {
				m.ComparisonStatus = "zero_baseline"
			}
		}
		replayEvaluationMetric(&m, samples, comparisonStart, totalComparisonDays, eligible, o)
		out = append(out, m)
	}
	var costAlert *time.Time
	for _, metric := range out {
		if metric.Unit == "USD/day" {
			costAlert = replayReferenceAlert(metric, o.IncidentAt)
		}
	}
	for i := range out {
		metric := &out[i]
		if alert := replayReferenceAlert(*metric, o.IncidentAt); costAlert != nil && alert != nil && metric.Unit != "USD/day" && metric.ComparisonStatus == "comparable" {
			hours := costAlert.Sub(*alert).Hours()
			metric.LeadBeforeCostHours = &hours
		}
	}
	return out
}

func replayReferenceAlert(metric EvaluationBacktestMetric, incident *time.Time) *time.Time {
	if incident != nil {
		return metric.FirstAlertAfterIncident
	}
	return metric.FirstPossibleAlert
}

func replayEvaluationMetric(m *EvaluationBacktestMetric, samples []replaySample, after time.Time, total int, eligible func(evaluationReplayDatum) bool, o EvaluationReplayOptions) {
	var observations []productionObservation
	var previousDay time.Time
	var previousDelta float64
	var incidentOpen bool
	for _, s := range samples {
		if s.day.Before(after) || !eligible(s.value) {
			continue
		}
		m.ValidDays++
		m.LatestNumerator, m.LatestDenominator, m.LatestCoverage, m.LatestRevision =
			&s.value.Numerator, s.value.Denominator, s.value.Coverage, s.value.Revision
		preIncident := o.IncidentAt != nil && s.available.Before(*o.IncidentAt)
		if preIncident {
			m.PreIncidentValidDays++
		}
		if m.Baseline == nil || m.ComparisonStatus == "zero_baseline" {
			continue
		}
		v := s.value.Numerator / float64(s.value.Denominator)
		cost := m.Unit == "USD/day"
		if cost {
			v = s.value.Numerator
		}
		delta := v - *m.Baseline
		consecutive := previousDay.AddDate(0, 0, 1).Equal(s.day)
		recoveryLimit := .10
		var reason, direction string
		if cost {
			delta /= *m.Baseline
			recoveryLimit = .30
			switch {
			case math.Abs(delta) >= .50-1e-10:
				reason = "execution_day_cost_step"
			case consecutive && math.Abs(delta) >= .30-1e-10 && math.Abs(previousDelta) >= .30-1e-10 && delta*previousDelta > 0:
				reason = "execution_day_cost_shift"
			}
			if reason != "" {
				direction = "up"
				if delta < 0 {
					direction = "down"
				}
			}
		} else {
			observations = append(observations, productionObservation{Day: s.day, Rate: v})
			window := replayProductionWithRules(observations, *m.Baseline, o.Rules)
			reason, direction = classifyProductionObservation(delta, window, o.Rules)
			switch {
			case m.Metric == "escalation_requested_rate" && direction != "up":
				reason = ""
			case m.Metric != "pass_rate" && strings.HasSuffix(reason, "_cusum"):
				reason = ""
			}
			if !incidentOpen && reason != "" && m.FirstCandidateDay == "" {
				start := s.day
				switch reason {
				case "pass_rate_shift":
					start = s.day.AddDate(0, 0, -1)
				case "pass_rate_cusum":
					if direction == "up" && window.UpStart != nil {
						start = *window.UpStart
					} else if direction == "down" && window.DownStart != nil {
						start = *window.DownStart
					}
				}
				m.FirstCandidateDay = start.Format(time.DateOnly)
			}
		}
		if reason != "" && !incidentOpen {
			incidentOpen = true
			m.AlertEpisodes++
			if preIncident {
				m.PreIncidentAlerts++
			}
			if o.IncidentAt != nil && !preIncident && m.FirstAlertAfterIncident == nil {
				m.FirstAlertAfterIncident = &s.available
			}
			if m.FirstPossibleAlert == nil {
				if m.FirstCandidateDay == "" {
					start := s.day
					if strings.HasSuffix(reason, "_shift") && consecutive {
						start = s.day.AddDate(0, 0, -1)
					}
					m.FirstCandidateDay = start.Format(time.DateOnly)
				}
				if m.Metric != "pass_rate" && !cost {
					reason = strings.Replace(reason, "pass_rate", m.Metric, 1)
				}
				m.FirstDetectedDay, m.FirstPossibleAlert, m.Direction, m.Reason =
					s.day.Format(time.DateOnly), &s.available, direction, reason
			}
		}
		if incidentOpen && m.RecoveryDay == "" {
			m.FirstIncidentDays++
		}
		if incidentOpen && consecutive && math.Abs(delta) < recoveryLimit && math.Abs(previousDelta) < recoveryLimit {
			incidentOpen, observations = false, nil
			if m.RecoveryDay == "" {
				m.RecoveryDay = s.day.Format(time.DateOnly)
			}
		}
		previousDay, previousDelta = s.day, delta
	}
	m.MissingDays = total - m.ValidDays
	m.MissingRate = evaluationFraction(m.MissingDays, total)
	if m.PreIncidentValidDays > 0 {
		v := float64(m.PreIncidentAlerts) * 30 / float64(m.PreIncidentValidDays)
		m.AlertsPer30ValidDays = &v
	}
	if o.IncidentAt != nil && m.FirstAlertAfterIncident != nil {
		delay := m.FirstAlertAfterIncident.Sub(*o.IncidentAt).Hours()
		m.DelayHours = &delay
	}
}

var replayIdentifier = regexp.MustCompile(`^[A-Za-z0-9._:/+-]{0,140}$`)
var replaySources = []string{"mixed_revision_and_reconstruction", "recorded_daily_revisions", "as_of_log_reconstruction", "no_observations"}
var replayStatuses = []string{"baseline_missing", "comparable", "historical_configuration_unknown", "zero_baseline"}

func (r *EvaluationLabProductionRepo) ListBacktests(ctx context.Context, user string, since, until time.Time) ([]EvaluationBacktestSummary, error) {
	reports, _, err := r.ListBacktestsWithTruncation(ctx, user, since, until)
	return reports, err
}

func (r *EvaluationLabProductionRepo) ListBacktestsWithTruncation(ctx context.Context, user string, since, until time.Time) ([]EvaluationBacktestSummary, bool, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, false, err
	}
	const limit = 30
	rows, err := r.db.Query(ctx, `SELECT summary FROM eval_backtest_reports WHERE user_id=$1
		AND period_start<=$3::date AND period_end>=$2::date ORDER BY created_at DESC,id DESC LIMIT $4`,
		user, since.Format(time.DateOnly), until.Format(time.DateOnly), limit+1)
	if err != nil {
		return nil, false, err
	}
	reports, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EvaluationBacktestSummary, error) {
		var report EvaluationBacktestSummary
		err := row.Scan(&report)
		return report, err
	})
	if err != nil {
		return nil, false, err
	}
	return reports[:min(len(reports), limit)], len(reports) > limit, nil
}

func (r *EvaluationLabProductionRepo) SaveBacktestSummary(ctx context.Context, user string, report EvaluationBacktestSummary) (EvaluationBacktestSummary, error) {
	if _, err := report.EvaluationReplayOptions.validate(); err != nil {
		return report, err
	}
	if err := validateDetectorStudy(report); err != nil {
		return report, err
	}
	if len(report.Metrics) > 200 || len(report.Limitations) > len(replayLimitations) || report.RecordedDays < 0 || report.ReconstructedDays < 0 || report.NoObservationDays < 0 || !slices.Contains(replaySources, report.Source) {
		return report, fmt.Errorf("invalid replay summary limits")
	}
	for _, note := range report.Limitations {
		if !slices.Contains(replayLimitations, note) {
			return report, fmt.Errorf("invalid replay limitation text")
		}
	}
	for _, metric := range report.Metrics {
		key := strings.Join([]string{metric.Kind, metric.Provider, metric.Model, metric.Fingerprint, metric.Metric}, "|")
		if metric.SeriesKey != key || metric.ValidDays < 0 || metric.MissingDays < 0 || metric.BaselineDays < 0 || metric.LatestDenominator < 0 ||
			metric.Scope != "production" || (metric.Unit != "ratio" && metric.Unit != "USD/day") || !slices.Contains(replayStatuses, metric.ComparisonStatus) {
			return report, fmt.Errorf("invalid replay metric")
		}
		for _, part := range []string{metric.Kind, metric.Provider, metric.Model, metric.Fingerprint, metric.Metric, metric.Reason, metric.Direction, metric.FirstCandidateDay, metric.FirstDetectedDay, metric.RecoveryDay} {
			if !replayIdentifier.MatchString(part) {
				return report, fmt.Errorf("invalid replay series identifier")
			}
		}
	}
	body, err := json.Marshal(report)
	if err != nil {
		return report, err
	}
	digest := sha256.Sum256(body)
	key := hex.EncodeToString(digest[:])
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return report, err
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `INSERT INTO eval_backtest_reports(user_id,period_start,period_end,as_of,report_key,summary)
		VALUES($1,$2::date,$3::date,$4,$5,$6) ON CONFLICT DO NOTHING`,
		user, report.PeriodStart, report.PeriodEnd, report.AsOf, key, body)
	if err != nil {
		return report, err
	}
	if result.RowsAffected() == 1 {
		if _, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1,'evaluation_backtest_imported',
			jsonb_build_object('report_key',$2::text,'as_of',$3::timestamptz))`, user, key, report.AsOf); err != nil {
			return report, err
		}
	}
	return report, tx.Commit(ctx)
}
