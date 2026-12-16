package evaluationlab

import (
	"reflect"
	"testing"
)

func TestApportionRollingUsesLargestRemaindersAndStableTies(t *testing.T) {
	got := apportionRolling(map[string]int{"a": 2, "b": 1, "c": 5}, 4)
	if got["a"] != 1 || got["b"] != 1 || got["c"] != 2 {
		t.Fatalf("allocation=%v, want deterministic largest remainder a=1,b=1,c=2", got)
	}
	got = apportionRolling(map[string]int{"one": 3, "two": 2}, 9)
	if got["one"] != 3 || got["two"] != 2 {
		t.Fatalf("population cap allocation=%v", got)
	}
}

func TestRollingSemanticDedupUsesOnlyEvaluatorInput(t *testing.T) {
	facts := []string{"A社が2027年に発売を目指す。"}
	if semanticCaseHash("製品計画", facts, "A社は2027年の発売を目指す。") != semanticCaseHash("製品計画", facts, "A社は2027年の発売を目指す。") {
		t.Fatal("identical title/facts/summary must have identical semantic hashes")
	}
	if semanticCaseHash("製品計画", facts, "A社は2027年の発売を目指す。") == semanticCaseHash("製品計画", facts, "A社は2028年の発売を目指す。") {
		t.Fatal("different evaluator summaries must not deduplicate")
	}
}

func TestParseRollingFactsAcceptsSupportedPersistedShapes(t *testing.T) {
	if got := parseRollingFacts([]byte(`["one","two"]`)); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatalf("array facts=%v", got)
	}
	if got := parseRollingFacts([]byte(`{"facts":["one"]}`)); !reflect.DeepEqual(got, []string{"one"}) {
		t.Fatalf("object facts=%v", got)
	}
	if got := parseRollingFacts([]byte(`{"unexpected":true}`)); got != nil {
		t.Fatalf("invalid facts shape accepted: %v", got)
	}
}

func TestCusumParametersResetAcrossUnknownOrChangedVersions(t *testing.T) {
	if !cusumParametersReset(Document{}, .05, .25) {
		t.Fatal("unknown historic CUSUM settings must reset")
	}
	if !cusumParametersReset(Document{"cusum_allowance": .05, "cusum_threshold": .25}, .10, .25) {
		t.Fatal("changed allowance must reset")
	}
	if !cusumParametersReset(Document{"cusum_allowance": .05, "cusum_threshold": .25}, .05, .30) {
		t.Fatal("changed threshold must reset")
	}
	if cusumParametersReset(Document{"cusum_allowance": .05, "cusum_threshold": .25}, .05, .25) {
		t.Fatal("same settings must preserve the series")
	}
}

func TestFrozenGoldenMinimumIs45Of50(t *testing.T) {
	if frozenGoldenReady(50, 44, .88) {
		t.Fatal("44/50 must be insufficient")
	}
	if !frozenGoldenReady(50, 45, .90) {
		t.Fatal("45/50 must be the minimum comparable frozen run")
	}
	if frozenGoldenReady(40, 40, 1) {
		t.Fatal("rolling-sized runs must not qualify for frozen baseline")
	}
}

func TestPairedSummarySeparatesMissingAndCommonErrors(t *testing.T) {
	a := []caseResult{
		{Key: "1", Semantic: "h1", Status: "pass", Truth: "unsupported", Action: "review", Severity: "critical"},
		{Key: "2", Semantic: "h2", Status: "pass", Truth: "supported", Action: "pass"},
		{Key: "3", Semantic: "h3", Status: "error"},
		{Key: "4", Semantic: "h4", Status: "review", Truth: "unsupported", Action: "review"},
	}
	b := []caseResult{
		{Key: "1", Semantic: "h1", Status: "pass", Truth: "unsupported", Action: "review"},
		{Key: "2", Semantic: "h2", Status: "review", Truth: "supported", Action: "pass"},
		{Key: "3", Semantic: "h3", Status: "pass"},
		{Key: "4", Semantic: "different", Status: "pass"},
	}
	got := pairedSummary(a, b)
	counts := got["counts"].(map[string]int)
	if counts["planned_pairs"] != 4 || counts["common_valid"] != 2 || counts["a_only_valid"] != 0 || counts["b_only_valid"] != 1 || counts["neither_valid"] != 0 {
		t.Fatalf("pair counts=%v", counts)
	}
	if counts["a_pass_b_pass"] != 1 || counts["a_pass_b_review"] != 1 || counts["unsupported_both_pass"] != 1 || counts["unsafe_both_pass"] != 1 || counts["both_wrong_expected_action"] != 1 {
		t.Fatalf("pair cells=%v", counts)
	}
	if got["a_pass_rate"] != 1.0 || got["b_pass_rate"] != .5 || got["disagreement_rate"] != .5 {
		t.Fatalf("paired rates=%v", got)
	}
	if got["pair_coverage"] != .5 || got["a_action_agreement_rate"] != .5 || got["b_action_agreement_rate"] != 0.0 || got["b_extra_review_rate"] != 1.0 {
		t.Fatalf("labeled denominator rates=%v", got)
	}
}
