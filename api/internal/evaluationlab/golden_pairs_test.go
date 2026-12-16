package evaluationlab

import "testing"

func TestPairShiftAlertRequiresSameDirectionAndAdjacentThreshold(t *testing.T) {
	if fires, _ := pairShiftAlert(.099, .12, .10); fires {
		t.Fatal("sub-threshold current shift fired")
	}
	if fires, _ := pairShiftAlert(.12, -.12, .10); fires {
		t.Fatal("opposite-direction shifts fired")
	}
	if fires, direction := pairShiftAlert(.10, .11, .10); !fires || direction != "up" {
		t.Fatalf("same upward shifts = %v %q", fires, direction)
	}
	if fires, direction := pairShiftAlert(-.12, -.11, .10); !fires || direction != "down" {
		t.Fatalf("same downward shifts = %v %q", fires, direction)
	}
}

func TestGoldenPairEligibilitySeparatesFrozenAndRollingThresholds(t *testing.T) {
	a := goldenPairRun{Provider: "d1", Mode: "pinned_daily", Status: "completed", GroupID: "g", DatasetID: "ds", Day: "2026-12-15", Full: true, Planned: 50, Valid: 44, Coverage: .88}
	b := a
	b.Provider = "jev"
	if eligible, fixed := goldenPairEligible(a, b); eligible || !fixed {
		t.Fatal("44/50 must not qualify as a frozen daily pair")
	}
	a.Valid, b.Valid = 45, 45
	a.Coverage, b.Coverage = .9, .9
	if eligible, fixed := goldenPairEligible(a, b); !eligible || !fixed {
		t.Fatal("45/50 must qualify as a frozen daily pair")
	}
	a.Mode, b.Mode = "candidate_compare", "candidate_compare"
	a.RollingVersion, b.RollingVersion = "roll-v1", "roll-v1"
	a.Valid, b.Valid = 36, 36
	if eligible, fixed := goldenPairEligible(a, b); !eligible || fixed {
		t.Fatal("rolling daily data must be descriptive and use its own 36/90% gate")
	}
}

func TestPairDangerousCasesPreservesSharedAndIndividualUnsupportedPass(t *testing.T) {
	a := []caseResult{
		{Key: "shared", Semantic: "s", Status: "pass", Truth: "unsupported", Severity: "major"},
		{Key: "single", Semantic: "i", Status: "pass", Truth: "unsupported", Severity: "critical"},
	}
	b := []caseResult{
		{Key: "shared", Semantic: "s", Status: "pass", Truth: "unsupported", Severity: "major"},
		{Key: "single", Semantic: "i", Status: "review", Truth: "unsupported", Severity: "critical"},
	}
	shared, individual := pairDangerousCases(a, b)
	if len(shared) != 1 || shared[0] != "shared" || len(individual) != 1 || individual[0] != "a:single" {
		t.Fatalf("shared=%v individual=%v", shared, individual)
	}
}
