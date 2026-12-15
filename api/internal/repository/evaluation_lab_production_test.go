package repository

import (
	"math"
	"testing"
	"time"
)

func TestClassifyProductionChange(t *testing.T) {
	tests := []struct {
		name              string
		delta, up, down   float64
		metric, direction string
	}{
		{name: "critical drop boundary", delta: -0.20, metric: "pass_rate_large_shift", direction: "down"},
		{name: "critical rise boundary", delta: 0.20, metric: "pass_rate_large_shift", direction: "up"},
		{name: "persistent drop", delta: -0.04, down: 0.50, metric: "pass_rate_cusum", direction: "down"},
		{name: "persistent rise", delta: 0.04, up: 0.50, metric: "pass_rate_cusum", direction: "up"},
		{name: "no signal", delta: 0.04},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			metric, direction := classifyProductionChange(test.delta, test.up, test.down)
			if metric != test.metric || direction != test.direction {
				t.Fatalf("classifyProductionChange()=(%q,%q), want (%q,%q)", metric, direction, test.metric, test.direction)
			}
		})
	}
}

func TestAdvanceProductionCUSUM(t *testing.T) {
	up, down := advanceProductionCUSUM(0.2, 0.3, 0.1)
	if math.Abs(up-0.25) > 1e-9 || math.Abs(down-0.15) > 1e-9 {
		t.Fatalf("CUSUM=(%v,%v), want (0.25,0.15)", up, down)
	}
	up, down = advanceProductionCUSUM(0.1, 0.1, -0.25)
	if up != 0 || math.Abs(down-0.30) > 1e-9 {
		t.Fatalf("CUSUM after negative shift=(%v,%v), want (0,0.30)", up, down)
	}
}

func TestReplayProductionObservationsDetectsSmallShiftAndResetsAtGap(t *testing.T) {
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	observations := make([]productionObservation, 0, 10)
	for offset := 0; offset < 9; offset++ {
		observations = append(observations, productionObservation{Day: first.AddDate(0, 0, offset), Rate: .80})
	}
	changed := replayProductionObservations(observations, .88)
	if changed.Down < .25 || changed.DownStart == nil || !changed.DownStart.Equal(first) {
		t.Fatalf("sustained shift = %+v", changed)
	}
	observations = append(observations, productionObservation{Day: first.AddDate(0, 0, 11), Rate: .80})
	gap := replayProductionObservations(observations, .88)
	if !gap.HasGap || gap.Down >= .25 || gap.DownStart == nil || !gap.DownStart.Equal(first.AddDate(0, 0, 11)) {
		t.Fatalf("missing dates did not reset the series: %+v", gap)
	}
	observations[0].Rate = .88
	revised := replayProductionObservations(observations[:9], .88)
	if revised.Down >= .25 || revised.DownStart == nil || !revised.DownStart.Equal(first.AddDate(0, 0, 1)) {
		t.Fatalf("revision did not change the canonical calculation: %+v", revised)
	}
}
