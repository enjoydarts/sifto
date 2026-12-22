package rollingbaseline

import (
	"math"
	"testing"
	"time"
)

func TestRollingPriorRevisionAndBand(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("JST", 9*3600))
	makeObs := func(day int, rate float64) Observation {
		d := start.AddDate(0, 0, day)
		return Observation{Day: d, Cutoff: d.Add(27 * time.Hour), Revision: 1, Series: "series", Value: rate, ValidCount: 50, Eligible: true}
	}
	var history []Observation
	for i := 0; i < 10; i++ {
		history = append(history, makeObs(i, .5))
	}
	current := makeObs(10, .56)
	r := Evaluate(current, history, DefaultConfig())
	if r.Status != "in_band" || !r.FloorApplied || r.Count != 10 || r.Upper == nil || math.Abs(*r.Upper-.56) > 1e-10 || !r.Shadow {
		t.Fatalf("boundary: %+v", r)
	}
	current.Value = .57
	if r = Evaluate(current, history, DefaultConfig()); !r.Candidate || r.Direction != "up" {
		t.Fatalf("candidate: %+v", r)
	}
	future := makeObs(1, 0)
	future.Revision = 2
	future.Cutoff = current.Cutoff.Add(time.Hour)
	other := makeObs(2, 0)
	other.Series = "other"
	r = Evaluate(current, append(history, future, other, current), DefaultConfig())
	if r.Center == nil || *r.Center != .5 || r.Count != 10 || r.Excluded["cutoff_unavailable"] != 1 {
		t.Fatalf("lookahead: %+v", r)
	}
	correction := makeObs(1, 0)
	correction.Revision = 2
	correction.Cutoff = correction.Cutoff.Add(time.Hour)
	correction.Eligible = false
	r = Evaluate(current, append(history, correction), DefaultConfig())
	if r.Status != "insufficient_history" || r.Count != 9 || r.Center != nil {
		t.Fatalf("invalid revision: %+v", r)
	}
}

func TestRollingClampAndGap(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var history []Observation
	for i := 0; i < 14; i++ {
		day := start.AddDate(0, 0, i)
		history = append(history, Observation{Day: day, Cutoff: day.Add(24 * time.Hour), Revision: 1, Series: "series", Value: 0, ValidCount: 50, Eligible: true})
	}
	day := start.AddDate(0, 0, 14)
	current := Observation{Day: day, Cutoff: day.Add(24 * time.Hour), Revision: 1, Series: "series", Value: 0, ValidCount: 50, Eligible: true}
	r := Evaluate(current, history, DefaultConfig())
	if r.Lower == nil || *r.Lower != 0 || r.Candidate {
		t.Fatalf("0 boundary: %+v", r)
	}
	current.Day = current.Day.AddDate(0, 0, 30)
	current.Cutoff = current.Cutoff.AddDate(0, 0, 30)
	if r = Evaluate(current, history, DefaultConfig()); r.Status != "insufficient_history" || r.Count != 0 {
		t.Fatalf("gap: %+v", r)
	}
}

func TestFrozenHistoryExpiryUsesLastBandOnlyForRecovery(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("JST", 9*3600))
	makeObs := func(day int, value float64, eligible bool) Observation {
		d := start.AddDate(0, 0, day)
		return Observation{Day: d, Cutoff: d.Add(27 * time.Hour), Revision: 1, Series: "series", Value: value, ValidCount: 50, Eligible: eligible}
	}
	observations := make([]Observation, 0, 53)
	for day := 0; day < 10; day++ {
		observations = append(observations, makeObs(day, .8, true))
	}
	for day := 10; day < 41; day++ {
		observations = append(observations, makeObs(day, .4, true))
	}
	for day := 41; day < 53; day++ {
		observations = append(observations, makeObs(day, .8, true))
	}
	expired := EvaluateSeries(observations[:41], DefaultConfig())
	if expired.Status != "insufficient_history" || !expired.Frozen || expired.Count != 0 {
		t.Fatalf("anomalous observations were incorporated: %+v", expired)
	}
	recovered := EvaluateSeries(observations[:43], DefaultConfig())
	if recovered.Status != "insufficient_history" || recovered.Frozen || recovered.Reason != "recovery_only_last_valid_band" {
		t.Fatalf("did not recover while reporting warm-up: %+v", recovered)
	}
	result := EvaluateSeries(observations, DefaultConfig())
	if result.Status != "in_band" || result.Frozen || result.Center == nil || *result.Center != .8 {
		t.Fatalf("did not re-warm from normal observations: %+v", result)
	}
	if !RecoveryInBand(recovered, Evidence{Series: "series", Lower: ptr(.74), Upper: ptr(.86)}) {
		t.Fatal("expected same-series recovery check")
	}
	if RecoveryInBand(recovered, Evidence{Series: "other", Lower: ptr(.74), Upper: ptr(.86)}) {
		t.Fatal("accepted recovery band from another series")
	}
	if RecoveryInBand(Evidence{Status: "candidate", Series: "series", CurrentValue: ptr(.5)}, Evidence{Series: "series", Lower: ptr(.44), Upper: ptr(.56)}) {
		t.Fatal("used recovery fallback while current band is available")
	}
}
