package repository

import (
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/rollingbaseline"
)

type EvaluationQuietWindow struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Evidence string `json:"evidence,omitempty"`
}

type EvaluationDetectorComparison struct {
	Scope                 string                    `json:"scope"`
	SeriesKey             string                    `json:"series_key"`
	Metric                string                    `json:"metric"`
	Mode                  string                    `json:"detector_mode"`
	Rules                 *ProductionDetectorRules  `json:"rules"`
	Rolling               *rollingbaseline.Config   `json:"rolling"`
	Step                  float64                   `json:"step_threshold"`
	Shift                 float64                   `json:"shift_threshold"`
	ShiftDays             int                       `json:"shift_days"`
	DetectionStatus       string                    `json:"detection_status"`
	Reason                string                    `json:"reason"`
	FirstCandidateDay     string                    `json:"first_candidate_day,omitempty"`
	FirstPossibleAlertAt  *time.Time                `json:"first_possible_alert_at"`
	ActualAlertAt         *time.Time                `json:"actual_alert_at"`
	IncidentReferenceAt   *time.Time                `json:"incident_reference_at"`
	DetectionDelayHours   *float64                  `json:"detection_delay_hours"`
	LeadBeforeCostHours   *float64                  `json:"lead_before_cost_hours"`
	LeadReason            string                    `json:"lead_reason"`
	QuietStatus           string                    `json:"quiet_status"`
	QuietReason           string                    `json:"quiet_reason,omitempty"`
	QuietEvaluableDays    int                       `json:"quiet_evaluable_days"`
	QuietFalseAlerts      *int                      `json:"quiet_false_alerts"`
	QuietAlertDays        *int                      `json:"quiet_alert_days"`
	QuietAlertsPer30      *float64                  `json:"quiet_alerts_per_30_evaluable_days"`
	QuietAlertDayFraction *float64                  `json:"quiet_alert_day_fraction"`
	EvaluableDays         int                       `json:"evaluable_days"`
	UnavailableDays       int                       `json:"unavailable_days"`
	Exclusions            map[string]int            `json:"exclusions"`
	FixedStatus           string                    `json:"fixed_status"`
	RollingStatus         string                    `json:"rolling_status"`
	LatestRolling         *rollingbaseline.Evidence `json:"latest_rolling,omitempty"`
	RecoveryDay           string                    `json:"recovery_day,omitempty"`
}

func validateStudyOptions(o EvaluationReplayOptions, dates [4]time.Time) error {
	if !o.Study && (len(o.QuietWindows) > 0 || o.IncidentEnd != nil || o.RollingConfig != nil) {
		return fmt.Errorf("quiet windows and incident end require detector study")
	}
	if !o.Study {
		return nil
	}
	if o.RollingConfig != nil && o.RollingConfig.Validate() != nil {
		return fmt.Errorf("invalid rolling settings")
	}
	if o.GitCommit != "" {
		if _, err := hex.DecodeString(o.GitCommit); err != nil || len(o.GitCommit) != 40 {
			return fmt.Errorf("invalid git commit SHA")
		}
	}
	if len(o.QuietWindows) > 32 {
		return fmt.Errorf("too many quiet windows")
	}
	if o.IncidentEnd != nil && (o.IncidentAt == nil || o.IncidentEnd.Before(*o.IncidentAt)) {
		return fmt.Errorf("invalid incident interval")
	}
	if o.IncidentAt != nil && (o.IncidentAt.Before(dates[2]) || !o.IncidentAt.Before(dates[3].AddDate(0, 0, 1))) {
		return fmt.Errorf("incident reference outside comparison period")
	}
	if o.IncidentEnd != nil && !o.IncidentEnd.Before(dates[3].AddDate(0, 0, 1)) {
		return fmt.Errorf("incident end outside comparison period")
	}
	seen := map[string]bool{}
	for _, w := range o.QuietWindows {
		start, e1 := time.ParseInLocation(time.DateOnly, w.Start, evaluationReportingZone)
		end, e2 := time.ParseInLocation(time.DateOnly, w.End, evaluationReportingZone)
		if e1 != nil || e2 != nil || end.Before(start) || start.Before(dates[2]) || end.After(dates[3]) || len(w.Evidence) > 400 {
			return fmt.Errorf("invalid quiet window")
		}
		if o.IncidentAt != nil {
			incidentEnd := dates[3].AddDate(0, 0, 1)
			if o.IncidentEnd != nil {
				incidentEnd = *o.IncidentEnd
			}
			if !start.After(incidentEnd) && end.AddDate(0, 0, 1).After(*o.IncidentAt) {
				return fmt.Errorf("quiet window overlaps incident")
			}
		}
		for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
			k := d.Format(time.DateOnly)
			if seen[k] {
				return fmt.Errorf("overlapping quiet windows")
			}
			seen[k] = true
		}
	}
	return nil
}

func quietDay(day time.Time, windows []EvaluationQuietWindow) bool {
	d := day.In(evaluationReportingZone).Format(time.DateOnly)
	for _, w := range windows {
		if d >= w.Start && d <= w.End {
			return true
		}
	}
	return false
}

type detectorStudySetting struct {
	mode    string
	rules   *ProductionDetectorRules
	rolling *rollingbaseline.Config
}

// Each detector receives the same immutable observation snapshot and starts with independent state.
func replayDetectorStudy(days []evaluationReplayDay, baselineEnd, comparisonStart time.Time, o EvaluationReplayOptions) []EvaluationDetectorComparison {
	legacy := replayEvaluationDays(days, baselineEnd, comparisonStart, o)
	groups := map[string][]replaySample{}
	comparisonDays := 0
	for _, day := range days {
		if !day.Day.Before(comparisonStart) {
			comparisonDays++
		}
		for _, v := range day.Data {
			key := replaySeriesKey(v)
			groups[key] = append(groups[key], replaySample{day.Day, day.Available, v})
		}
	}
	settings := []detectorStudySetting{{mode: "fixed", rules: &o.Rules}}
	for _, h := range []float64{.15, .20, .25, .30, .40} {
		if h == o.Rules.Threshold {
			continue
		}
		rules := o.Rules
		rules.Threshold = h
		settings = append(settings, detectorStudySetting{mode: "fixed", rules: &rules})
	}
	baseRolling := rollingbaseline.DefaultConfig()
	if o.RollingConfig != nil {
		baseRolling = *o.RollingConfig
	}
	for _, window := range []int{10, 14} {
		for _, multiplier := range []float64{2.5, 3, 3.5} {
			cfg := baseRolling
			cfg.Window = window
			cfg.BandMultiplier = multiplier
			if cfg.Validate() != nil {
				continue
			}
			settings = append(settings, detectorStudySetting{mode: "rolling", rolling: &cfg})
		}
	}
	cfg := baseRolling
	settings = append(settings, detectorStudySetting{mode: "hybrid", rules: &o.Rules, rolling: &cfg})
	var costAlert *time.Time
	for _, m := range legacy {
		if m.Unit == "USD/day" {
			costAlert = replayReferenceAlert(m, o.IncidentAt)
		}
	}
	out := []EvaluationDetectorComparison{}
	for _, m := range legacy {
		if m.Metric != "pass_rate" {
			continue
		}
		for _, setting := range settings {
			row := scoreDetectorStudy(m, groups[m.SeriesKey], comparisonStart, o, setting)
			if missing := comparisonDays - row.EvaluableDays - row.UnavailableDays; missing > 0 {
				row.UnavailableDays += missing
				row.Exclusions["no_observation"] = missing
			}
			if costAlert != nil && row.FirstPossibleAlertAt != nil && row.DetectionStatus == "detected" {
				v := costAlert.Sub(*row.FirstPossibleAlertAt).Hours()
				row.LeadBeforeCostHours = &v
				row.LeadReason = ""
			}
			out = append(out, row)
		}
	}
	return out
}

func scoreDetectorStudy(m EvaluationBacktestMetric, samples []replaySample, after time.Time, o EvaluationReplayOptions, setting detectorStudySetting) EvaluationDetectorComparison {
	row := EvaluationDetectorComparison{Scope: m.Scope, SeriesKey: m.SeriesKey, Metric: m.Metric, Mode: setting.mode, Rules: setting.rules, Rolling: setting.rolling, Step: .20, Shift: .10, ShiftDays: 2, IncidentReferenceAt: o.IncidentAt, DetectionStatus: "not_evaluable", QuietStatus: "unavailable", LeadReason: "reference_cost_or_detector_alert_missing", Exclusions: map[string]int{}, FixedStatus: m.ComparisonStatus, RollingStatus: "not_evaluated"}
	var history []rollingbaseline.Observation
	var fixed []productionObservation
	activeDirections := map[string]bool{}
	var lastValidRolling rollingbaseline.Evidence
	var lastNormal time.Time
	var normalCount, quietEpisodes, quietAlertDays, incidentEvaluable int
	recoverOn := func(day time.Time, normal bool) bool {
		if !normal {
			normalCount = 0
			return false
		}
		if lastNormal.AddDate(0, 0, 1).Equal(day) {
			normalCount++
		} else {
			normalCount = 1
		}
		lastNormal = day
		if normalCount < 2 {
			return false
		}
		clear(activeDirections)
		fixed = nil
		row.RecoveryDay = day.Format(time.DateOnly)
		normalCount = 0
		return true
	}
	for _, s := range samples {
		studyDay := !s.day.Before(after)
		known := !s.value.Unknown && s.value.Fingerprint != "" && !strings.HasPrefix(s.value.Fingerprint, "unknown:")
		minimum := o.Minimum
		if m.Scope == "golden" {
			minimum = 45
		}
		eligible := known && !s.value.Incomplete && s.value.Denominator >= minimum && (s.value.Coverage == nil || *s.value.Coverage >= .9)
		if !eligible {
			if studyDay {
				row.UnavailableDays++
				if !known {
					row.Exclusions["configuration_unknown"]++
				} else if s.value.Incomplete {
					row.Exclusions["aggregation_incomplete"]++
				} else {
					row.Exclusions["minimum_or_coverage"]++
				}
			}
			continue
		}
		rate := s.value.Numerator / float64(s.value.Denominator)
		observation := rollingbaseline.Observation{Day: s.day, Cutoff: s.available, Revision: s.value.Revision, Series: m.SeriesKey, Value: rate, ValidCount: s.value.Denominator, Eligible: true}
		if !studyDay {
			history = append(history, observation)
			continue
		}
		fixedReady := m.Baseline != nil && m.ComparisonStatus == "comparable"
		var fixedReason, direction string
		var fixedNormal bool
		candidateDay := s.day
		if fixedReady && setting.rules != nil {
			fixed = append(fixed, productionObservation{Day: s.day, Rate: rate})
			window := replayProductionWithRules(fixed, *m.Baseline, *setting.rules)
			delta := rate - *m.Baseline
			fixedNormal = math.Abs(delta) < .10
			fixedReason, direction = classifyProductionObservation(delta, window, *setting.rules)
			if fixedReason == "pass_rate_shift" {
				candidateDay = s.day.AddDate(0, 0, -1)
			} else if fixedReason == "pass_rate_cusum" {
				if direction == "up" && window.UpStart != nil {
					candidateDay = *window.UpStart
				} else if direction == "down" && window.DownStart != nil {
					candidateDay = *window.DownStart
				}
			}
		}
		rollingReady, rollingNormal := false, false
		var rollingReason, rollingDirection string
		if setting.rolling != nil {
			e := rollingbaseline.Evaluate(observation, history, *setting.rolling)
			e.Frozen = len(activeDirections) > 0
			row.LatestRolling = &e
			row.RollingStatus = e.Status
			rollingReady = e.Status == "in_band" || e.Status == "candidate"
			rollingNormal = e.Status == "in_band" || rollingbaseline.RecoveryInBand(e, lastValidRolling)
			if e.Frozen && e.Status == "insufficient_history" && lastValidRolling.Lower != nil {
				e.Reason = "insufficient_history_outside_recovery_band"
				if rollingNormal {
					e.Reason = "recovery_only_last_valid_band"
				}
			}
			if rollingReady {
				lastValidRolling = e
			}
			if e.Candidate {
				rollingReason = e.Reason
				rollingDirection = e.Direction
			}
		}
		ready := (setting.mode == "fixed" && fixedReady) || (setting.mode == "rolling" && rollingReady) || (setting.mode == "hybrid" && fixedReady && rollingReady)
		normal := (setting.mode == "fixed" && fixedNormal) || (setting.mode == "rolling" && rollingNormal) || (setting.mode == "hybrid" && fixedNormal && rollingNormal)
		incidentDay := o.IncidentAt != nil && !s.available.Before(*o.IncidentAt) && (o.IncidentEnd == nil || !s.available.After(*o.IncidentEnd))
		quiet := quietDay(s.day, o.QuietWindows)
		if !ready {
			row.UnavailableDays++
			row.Exclusions["detector_not_ready"]++
			// An expired band can establish recovery against its last valid bounds,
			// but it cannot score this day or count it in performance denominators.
			if len(activeDirections) > 0 && recoverOn(s.day, normal) && row.LatestRolling != nil {
				row.LatestRolling.Frozen = false
			}
			if len(activeDirections) == 0 {
				history = append(history, observation)
			}
			continue
		}
		row.EvaluableDays++
		if quiet {
			row.QuietEvaluableDays++
		}
		if incidentDay {
			incidentEvaluable++
		}
		candidate := fixedReason != "" || rollingReason != ""
		for _, candidateDirection := range []string{"up", "down"} {
			var reasons []string
			start := s.day
			if fixedReason != "" && direction == candidateDirection {
				reasons = append(reasons, fixedReason)
				start = candidateDay
			}
			if rollingReason != "" && rollingDirection == candidateDirection {
				reasons = append(reasons, rollingReason)
			}
			if len(reasons) == 0 || activeDirections[candidateDirection] {
				continue
			}
			activeDirections[candidateDirection] = true
			normalCount = 0
			if quiet {
				quietEpisodes++
			}
			if incidentDay && row.FirstPossibleAlertAt == nil {
				at := s.available
				row.FirstPossibleAlertAt = &at
				row.FirstCandidateDay = start.Format(time.DateOnly)
				row.Reason = strings.Join(reasons, "+") + ":" + candidateDirection
				delay := at.Sub(*o.IncidentAt).Hours()
				row.DetectionDelayHours = &delay
			}
		}
		if len(activeDirections) > 0 {
			if quiet {
				quietAlertDays++
			}
			if recoverOn(s.day, normal) {
				candidate = false
			}
		}
		if row.LatestRolling != nil {
			row.LatestRolling.Frozen = len(activeDirections) > 0
		}
		if len(activeDirections) == 0 && !candidate {
			history = append(history, observation)
		}
	}
	if row.FirstPossibleAlertAt != nil {
		row.DetectionStatus = "detected"
	} else if incidentEvaluable > 0 {
		row.DetectionStatus = "not_detected"
	} else if o.IncidentAt == nil {
		row.DetectionStatus = "not_evaluated"
		row.Reason = "incident_reference_missing"
	} else {
		row.Reason = "incident_not_evaluable"
	}
	if len(o.QuietWindows) > 0 && row.QuietEvaluableDays > 0 {
		row.QuietStatus = "evaluated"
		row.QuietFalseAlerts = &quietEpisodes
		row.QuietAlertDays = &quietAlertDays
		r := 30 * float64(quietEpisodes) / float64(row.QuietEvaluableDays)
		f := float64(quietAlertDays) / float64(row.QuietEvaluableDays)
		row.QuietAlertsPer30 = &r
		row.QuietAlertDayFraction = &f
	} else if len(o.QuietWindows) == 0 {
		row.QuietReason = "quiet_windows_missing"
	} else {
		row.QuietReason = "no_evaluable_quiet_days"
	}
	return row
}

func validateDetectorStudy(report EvaluationBacktestSummary) error {
	if !report.Study {
		if report.SchemaVersion != 0 || report.StudyID != "" || len(report.DetectorComparisons) > 0 {
			return fmt.Errorf("unexpected detector study fields")
		}
		return nil
	}
	if report.SchemaVersion != 2 || len(report.StudyID) != 64 || len(report.SnapshotHash) != 64 || report.RollingAlgorithm != rollingbaseline.AlgorithmVersion || report.GoldenObservations < 0 || len(report.DetectorComparisons) > 2600 {
		return fmt.Errorf("invalid detector study schema")
	}
	for _, r := range report.DetectorComparisons {
		if !slices.Contains([]string{"fixed", "rolling", "hybrid"}, r.Mode) || r.Metric != "pass_rate" || !slices.Contains([]string{"production", "golden"}, r.Scope) || r.EvaluableDays < 0 || r.QuietEvaluableDays < 0 || r.QuietEvaluableDays > r.EvaluableDays || r.ActualAlertAt != nil || !slices.Contains([]string{"not_detected", "not_evaluable", "not_evaluated", "detected"}, r.DetectionStatus) {
			return fmt.Errorf("invalid detector study comparison")
		}
		if r.Rolling != nil && r.Rolling.Validate() != nil {
			return fmt.Errorf("invalid rolling settings")
		}
		if r.Rules != nil && (!(r.Rules.Allowance > 0 && r.Rules.Allowance < 1) || !(r.Rules.Threshold > 0 && r.Rules.Threshold <= 10) || math.IsNaN(r.Rules.Threshold)) {
			return fmt.Errorf("invalid fixed settings")
		}
	}
	return nil
}
