package evaluationlab

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/service"
)

func TestGoldenCaseAuditDetectsReversalsAtEqualPassRate(t *testing.T) {
	ptr := func(v float64) *float64 { return &v }
	reference := []caseResult{
		{Key: "private-case-a", Semantic: "semantic-a", Request: "request-a", Status: "pass", Truth: "supported", Action: "pass", Score: ptr(.8), Confidence: ptr(.9), Criteria: map[string]service.JevDimension{"facts_support": {Score: 1, Confidence: .9}}},
		{Key: "private-case-b", Semantic: "semantic-b", Request: "request-b", Status: "review", Truth: "unsupported", Action: "review", Score: ptr(.2), Confidence: ptr(.4), Criteria: map[string]service.JevDimension{"facts_support": {Score: .25, Confidence: .4}}},
		{Key: "mismatch", Semantic: "old", Request: "same", Status: "pass", Score: ptr(.99)},
		{Key: "unknown-material", Request: "same", Status: "pass"},
		{Key: "error", Semantic: "error", Request: "error", Status: "error", ErrorCode: "provider_unavailable"},
		{Key: "unsafe-error", Semantic: "unsafe-error", Status: "error", ErrorCode: "private@example.test"},
		{Key: "only-reference", Semantic: "other", Status: "pass"},
	}
	candidate := []caseResult{
		{Key: "private-case-a", Semantic: "semantic-a", Request: "request-a", Status: "review", Truth: "supported", Action: "pass", Score: ptr(.2), Confidence: ptr(.4), Criteria: map[string]service.JevDimension{"facts_support": {Score: .25, Confidence: .4}}},
		{Key: "private-case-b", Semantic: "semantic-b", Request: "different-request", Status: "pass", Truth: "unsupported", Action: "review", Score: ptr(.8), Confidence: ptr(.9), Criteria: map[string]service.JevDimension{"facts_support": {Score: 1, Confidence: .9}}},
		{Key: "mismatch", Semantic: "new", Request: "same", Status: "review", Score: ptr(0)},
		{Key: "unknown-material", Request: "same", Status: "review"},
		{Key: "error", Semantic: "error", Request: "error", Status: "error", ErrorCode: "provider_unavailable"},
		{Key: "unsafe-error", Semantic: "unsafe-error", Status: "error", ErrorCode: "private@example.test"},
		{Key: "only-candidate", Semantic: "other", Status: "pass"},
	}
	got := caseAudit(reference, candidate)
	counts := got["counts"].(map[string]int)
	for key, want := range map[string]int{"planned_cases": 8, "shared_semantic_input": 4, "semantic_unknown": 1, "semantic_mismatch": 1, "exact_request": 2, "different_request": 1, "unknown_request": 1, "common_valid": 2, "common_valid_exact_request": 1, "common_error": 2, "reference_only": 1, "candidate_only": 1, "candidate_unsupported_pass": 1, "candidate_unexpected_pass": 1, "candidate_extra_review": 1} {
		if counts[key] != want {
			t.Fatalf("%s=%d want %d: %#v", key, counts[key], want, counts)
		}
	}
	transitions := got["transitions"].(map[string]int)
	if transitions["pass_to_review"] != 1 || transitions["review_to_pass"] != 1 || got["disagreement_rate"] != 1.0 {
		t.Fatalf("reversals: %+v", got)
	}
	score := got["score_delta"].(Document)
	if score["count"] != 2 || math.Abs(score["mean"].(float64)) > 1e-10 || score["increased"] != 1 || score["decreased"] != 1 || math.Abs(score["mean_absolute_delta"].(float64)-.6) > 1e-10 {
		t.Fatalf("score: %+v", score)
	}
	criterion := got["criterion_deltas"].(map[string]Document)["facts_support"]["score_delta"].(Document)
	if criterion["count"] != 2 || criterion["mean_absolute_delta"] != .75 {
		t.Fatalf("criterion: %+v", criterion)
	}
	errors := got["common_error_code_counts"].(map[string]int)
	if errors["provider_unavailable"] != 1 || errors["unknown"] != 1 {
		t.Fatalf("errors: %+v", errors)
	}
	payload, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-case", "semantic-a", "request-a", "private@example.test"} {
		if strings.Contains(string(payload), secret) {
			t.Fatalf("unsafe audit value %s", secret)
		}
	}
}

func TestGoldenFixedBaselineCaseAuditMatchesExactRequests(t *testing.T) {
	confidence := .9
	current := []caseResult{{Key: "a", Request: "same", Status: "pass", Truth: "unsupported", Action: "review", Confidence: &confidence, Criteria: map[string]service.JevDimension{"coverage": {Score: 1}}}, {Key: "b", Request: "changed", Status: "review"}, {Key: "c", Status: "pass"}, {Key: "d", Request: "other", Status: "review"}}
	baseline := map[string]baselineCase{"a": {Request: "same", Count: 4, Passes: 1, Confidence: []float64{.4, .6}, Criteria: map[string][]float64{"coverage": {.25, .75}}}, "b": {Request: "old", Count: 3, Passes: 3}, "c": {Count: 4, Passes: 2}, "d": {Request: "other", Count: 4, Passes: 2}}
	got := fixedBaselineCaseAudit(baseline, current)
	counts := got["counts"].(map[string]int)
	for key, want := range map[string]int{"exact_request": 2, "request_mismatch": 1, "unknown_request": 1, "common_valid": 2, "baseline_majority_review_to_pass": 1, "baseline_ties": 1, "current_unsupported_pass": 1, "current_unexpected_pass": 1} {
		if counts[key] != want {
			t.Fatalf("%s=%d want %d", key, counts[key], want)
		}
	}
	if got["historical_unsupported_pass_rate"] != .25 || got["historical_unexpected_pass_rate"] != .25 {
		t.Fatalf("historical rate: %+v", got)
	}
	criterion := got["criterion_deltas"].(map[string]Document)["coverage"]["score_delta"].(Document)
	if criterion["count"] != 1 || criterion["mean"] != .5 {
		t.Fatalf("criterion: %+v", criterion)
	}
}
