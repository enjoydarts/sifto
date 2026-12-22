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
