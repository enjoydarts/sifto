package evaluationlab

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestConfiguredComparisonReportsOutputLimitSeparately(t *testing.T) {
	baseline := Document{
		"dataset_hash": "dataset", "dataset_version_id": "v1", "provider": "jev", "requested_model": "jev-1.14.0",
		"prompt_hash": "prompt", "rubric_hash": "rubric", "format_hash": "format", "decision_rules_hash": "rules",
		"execution_config_hash": "execution", "max_output_tokens": float64(2048),
	}
	candidate := Document{
		"dataset_hash": "dataset", "dataset_version_id": "v1", "provider": "jev", "requested_model": "jev-1.16.0",
		"prompt_hash": "prompt", "rubric_hash": "rubric", "format_hash": "format", "decision_rules_hash": "rules",
		"execution_config_hash": "execution", "max_output_tokens": float64(512),
	}

	// Existing comparison semantics remain tied to conditions actually sent in
	// the evaluation request. The configured view exposes the stored cap too.
	kind, changed := comparisonKind(baseline, candidate)
	if kind != "model_only" || !reflect.DeepEqual(changed, []string{"requested_model"}) {
		t.Fatalf("effective comparison = %q %v", kind, changed)
	}

	configuredKind, configuredChanged, differences := configuredComparison(baseline, candidate)
	if configuredKind != "combined_change" {
		t.Fatalf("configured comparison kind = %q, want combined_change", configuredKind)
	}
	wantChanged := []string{"requested_model", "max_output_tokens"}
	if !reflect.DeepEqual(configuredChanged, wantChanged) {
		t.Fatalf("configured changed fields = %v, want %v", configuredChanged, wantChanged)
	}
	if len(differences) != 1 || differences[0]["baseline_value"] != float64(2048) || differences[0]["candidate_value"] != float64(512) || differences[0]["request_applied"] != false || differences[0]["purpose"] != "cost_estimate_only" || differences[0]["status"] != "different" {
		t.Fatalf("unexpected configuration differences: %#v", differences)
	}

	baseline["requested_model"] = "jev-1.16.0"
	configuredKind, configuredChanged, _ = configuredComparison(baseline, candidate)
	if configuredKind != "cost_estimate_only" || !reflect.DeepEqual(configuredChanged, []string{"max_output_tokens"}) {
		t.Fatalf("same-model token limit change = %q %v", configuredKind, configuredChanged)
	}
}

func TestConfiguredComparisonOmitsUnknownOrEqualOutputLimit(t *testing.T) {
	baseline := Document{"dataset_version_id": "v1", "requested_model": "same", "max_output_tokens": 512}
	candidate := Document{"dataset_version_id": "v1", "requested_model": "same", "max_output_tokens": float64(512)}
	kind, changed, differences := configuredComparison(baseline, candidate)
	if kind != "same_configuration" || len(changed) != 0 || len(differences) != 0 {
		t.Fatalf("equal values should not create a difference: %q %v %#v", kind, changed, differences)
	}

	delete(candidate, "max_output_tokens")
	kind, changed, differences = configuredComparison(baseline, candidate)
	if kind != "configuration_unknown" || len(changed) != 0 || len(differences) != 1 || differences[0]["status"] != "unknown" || differences[0]["candidate_value"] != nil {
		t.Fatalf("unknown values should be explicit and not inferred: %q %v %#v", kind, changed, differences)
	}
	candidate["dataset_version_id"] = "v2"
	if kind, _, _ := configuredComparison(baseline, candidate); kind != "incompatible" {
		t.Fatalf("missing settings must not conceal incompatible dataset versions: %s", kind)
	}
	candidate["max_output_tokens"] = 2048
	if kind, _, _ := configuredComparison(baseline, candidate); kind != "incompatible" {
		t.Fatalf("estimate-only change must not conceal incompatible dataset versions: %s", kind)
	}
}

func TestComparisonNumberReadsJSONNumber(t *testing.T) {
	got, ok := comparisonNumber(json.Number("2048"))
	if !ok || got != 2048 {
		t.Fatalf("comparisonNumber(json.Number) = %v, %v", got, ok)
	}
}
