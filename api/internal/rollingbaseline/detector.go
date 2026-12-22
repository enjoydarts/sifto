package rollingbaseline

import (
	"errors"
	"math"
	"sort"
	"time"
)

const AlgorithmVersion = "median-mad-v1"

var ErrConfig = errors.New("invalid rolling baseline config")

// Config defines a heuristic band around the historical median, not a confidence interval.
type Config struct {
	Window          int     `json:"window"`
	MinimumHistory  int     `json:"minimum_history"`
	MaxCalendarSpan int     `json:"max_calendar_span"`
	BandMultiplier  float64 `json:"band_multiplier"`
	MinScale        float64 `json:"min_scale"`
}

func DefaultConfig() Config {
	return Config{Window: 14, MinimumHistory: 10, MaxCalendarSpan: 21, BandMultiplier: 3, MinScale: .02}
}

func (c Config) Validate() error {
	if c.Window < 10 || c.Window > 14 || c.MinimumHistory < 10 || c.MinimumHistory > c.Window || c.MaxCalendarSpan < c.Window || c.MaxCalendarSpan > 366 || !finite(c.BandMultiplier) || c.BandMultiplier <= 0 || !finite(c.MinScale) || c.MinScale <= 0 || c.MinScale > 1 {
		return ErrConfig
	}
	return nil
}

type Observation struct {
	Day, Cutoff time.Time
	Revision    int
	Series      string
	Value       float64
	ValidCount  int
	Eligible    bool
	Reason      string
}

type Reference struct {
	Day        time.Time `json:"day"`
	Cutoff     time.Time `json:"cutoff"`
	Revision   int       `json:"revision"`
	Value      float64   `json:"value"`
	ValidCount int       `json:"valid_count"`
}

type Evidence struct {
	AlgorithmVersion string         `json:"algorithm_version"`
	Config           Config         `json:"config"`
	Series           string         `json:"comparison_series"`
	Day              time.Time      `json:"local_date"`
	Cutoff           time.Time      `json:"aggregation_cutoff"`
	Revision         int            `json:"revision"`
	ValidCount       int            `json:"valid_count"`
	Status           string         `json:"status"`
	CurrentValue     *float64       `json:"current_value"`
	Center           *float64       `json:"center"`
	MAD              *float64       `json:"mad"`
	Scale            *float64       `json:"scale"`
	Lower            *float64       `json:"lower"`
	Upper            *float64       `json:"upper"`
	FloorApplied     bool           `json:"floor_applied"`
	History          []Reference    `json:"history"`
	Count            int            `json:"count"`
	Excluded         map[string]int `json:"excluded"`
	Direction        string         `json:"direction,omitempty"`
	Candidate        bool           `json:"candidate"`
	Shadow           bool           `json:"shadow"`
	Frozen           bool           `json:"frozen"`
	Reason           string         `json:"reason,omitempty"`
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func valid(o Observation) bool {
	return o.Eligible && o.ValidCount > 0 && finite(o.Value) && o.Value >= 0 && o.Value <= 1
}

// Evaluate considers only exact-series, strictly earlier dates and revisions visible at cutoff.
// A same-day correction supersedes its earlier revision, even when the correction is ineligible.
func Evaluate(current Observation, prior []Observation, config Config) Evidence {
	e := Evidence{AlgorithmVersion: AlgorithmVersion, Config: config, Series: current.Series, Day: current.Day, Cutoff: current.Cutoff, Revision: current.Revision, ValidCount: current.ValidCount, Status: "insufficient_history", History: []Reference{}, Excluded: map[string]int{}, Shadow: true}
	if config.Validate() != nil {
		e.Status, e.Reason = "invalid_config", "invalid_config"
		return e
	}
	if current.Series == "" || current.Day.IsZero() || current.Cutoff.IsZero() {
		e.Status, e.Reason = "configuration_unknown", "missing_identity_or_cutoff"
		return e
	}
	if !valid(current) {
		e.Status, e.Reason = "ineligible", current.Reason
		if e.Reason == "" {
			e.Reason = "missing_or_invalid_rate"
		}
		return e
	}
	e.CurrentValue = ptr(current.Value)
	latest := map[string]Observation{}
	for _, o := range prior {
		switch {
		case o.Series != current.Series:
			e.Excluded["different_series"]++
		case o.Day.IsZero() || !o.Day.Before(current.Day):
			e.Excluded["not_prior_day"]++
		case o.Cutoff.IsZero() || o.Cutoff.After(current.Cutoff):
			e.Excluded["cutoff_unavailable"]++
		default:
			key := o.Day.In(current.Day.Location()).Format(time.DateOnly)
			old, ok := latest[key]
			if ok {
				e.Excluded["superseded_revision"]++
			}
			if !ok || o.Cutoff.After(old.Cutoff) || o.Cutoff.Equal(old.Cutoff) && o.Revision > old.Revision {
				latest[key] = o
			}
		}
	}
	h := make([]Observation, 0, len(latest))
	for _, o := range latest {
		if !valid(o) {
			e.Excluded["ineligible"]++
			continue
		}
		if o.Day.Before(current.Day.AddDate(0, 0, -config.MaxCalendarSpan)) {
			e.Excluded["history_span_exceeded"]++
			continue
		}
		h = append(h, o)
	}
	sort.Slice(h, func(i, j int) bool { return h[i].Day.Before(h[j].Day) })
	if len(h) > config.Window {
		h = h[len(h)-config.Window:]
	}
	for _, o := range h {
		e.History = append(e.History, Reference{Day: o.Day, Cutoff: o.Cutoff, Revision: o.Revision, Value: o.Value, ValidCount: o.ValidCount})
	}
	e.Count = len(h)
	if len(h) < config.MinimumHistory {
		e.Reason = "insufficient_history"
		return e
	}
	vals := make([]float64, len(h))
	for i, o := range h {
		vals[i] = o.Value
	}
	center := median(vals)
	deviations := make([]float64, len(vals))
	for i, v := range vals {
		deviations[i] = math.Abs(v - center)
	}
	mad := median(deviations)
	scale := math.Max(config.MinScale, 1.4826*mad)
	lo, hi := math.Max(0, center-config.BandMultiplier*scale), math.Min(1, center+config.BandMultiplier*scale)
	e.Center, e.MAD, e.Scale, e.Lower, e.Upper = ptr(center), ptr(mad), ptr(scale), ptr(lo), ptr(hi)
	e.FloorApplied = config.MinScale > 1.4826*mad
	switch {
	case current.Value < lo:
		e.Status, e.Candidate, e.Direction, e.Reason = "candidate", true, "down", "rolling_below_band"
	case current.Value > hi:
		e.Status, e.Candidate, e.Direction, e.Reason = "candidate", true, "up", "rolling_above_band"
	default:
		e.Status = "in_band"
	}
	return e
}

func ptr(v float64) *float64 { return &v }

// RecoveryInBand checks a frozen observation against the last computed band.
// Callers must preserve the last candidate evidence only during recovery.
func RecoveryInBand(current, lastValid Evidence) bool {
	if current.Status != "insufficient_history" || current.CurrentValue == nil || lastValid.Lower == nil || lastValid.Upper == nil || current.Series == "" || current.Series != lastValid.Series {
		return false
	}
	return *current.CurrentValue >= *lastValid.Lower && *current.CurrentValue <= *lastValid.Upper
}

func median(v []float64) float64 {
	x := append([]float64(nil), v...)
	sort.Float64s(x)
	n := len(x)
	if n%2 == 1 {
		return x[n/2]
	}
	return (x[n/2-1] + x[n/2]) / 2
}

// EvaluateSeries applies the observation-only recovery policy: after a band
// crossing, hold the training history until two consecutive in-band days.
// Input is the canonical as-of revision for each day, in chronological order.
func EvaluateSeries(observations []Observation, config Config) Evidence {
	var history []Observation
	var frozen bool
	var recoveryDay time.Time
	var recoveryEvidence *Evidence
	var result Evidence
	for _, observation := range observations {
		result = Evaluate(observation, history, config)
		if result.Candidate {
			copy := result
			recoveryEvidence = &copy
		}
		if frozen && result.Status == "insufficient_history" && valid(observation) && recoveryEvidence != nil {
			if RecoveryInBand(result, *recoveryEvidence) {
				result.Reason = "recovery_only_last_valid_band"
			} else {
				result.Reason = "insufficient_history_outside_recovery_band"
			}
		}
		switch {
		case result.Candidate:
			frozen = true
			recoveryDay = time.Time{}
		case frozen && (result.Status == "in_band" || result.Status == "insufficient_history" && result.Reason == "recovery_only_last_valid_band"):
			if !recoveryDay.IsZero() && recoveryDay.AddDate(0, 0, 1).Equal(observation.Day) {
				frozen = false
				recoveryDay = time.Time{}
				recoveryEvidence = nil
			} else {
				recoveryDay = observation.Day
			}
		case frozen:
			recoveryDay = time.Time{}
		}
		result.Frozen = frozen
		if !frozen && valid(observation) && !result.Candidate && (result.Status == "in_band" || result.Status == "insufficient_history") {
			history = append(history, observation)
		}
	}
	return result
}
