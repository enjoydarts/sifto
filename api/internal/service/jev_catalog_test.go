package service

import "testing"
import "time"

func TestD1CatalogKeepsCurrentAndLegacyPricingSeparate(t *testing.T) {
	catalog, err := LoadD1Catalog()
	if err != nil {
		t.Fatal(err)
	}
	if catalog.DefaultModel != "d1.2" {
		t.Errorf("DefaultModel = %q, want d1.2", catalog.DefaultModel)
	}
	current, ok := catalog.ResolvePricing("d1.2", "d1.2")
	if !ok || current.ID != "d1.2" || current.InputPerMTokUSD != 0.02 || current.OutputPerMTokUSD != 0 || current.PricingSource != "liquid_d1_official_2026_11_16" {
		t.Errorf("current pricing = %#v, %v", current, ok)
	}
	paid, ok := catalog.ResolvePricing("d1", "d1")
	if !ok || paid.ID != "d1" || paid.InputPerMTokUSD != 0.02 || paid.OutputPerMTokUSD != 0 || paid.PricingSource != "liquid_d1_official_2026_10_17" {
		t.Errorf("paid pricing = %#v, %v", paid, ok)
	}
	legacy, ok := catalog.ResolvePricing("d1:free", "d1:free")
	if !ok || legacy.ID != "d1:free" || legacy.InputPerMTokUSD != 0 || legacy.OutputPerMTokUSD != 0 || legacy.PricingSource != "liquid_d1_free_2026_09" {
		t.Errorf("legacy free pricing = %#v, %v", legacy, ok)
	}
}

func TestJevCatalogResolvesConcreteModelBeforeAliasAndPrefix(t *testing.T) {
	catalog := JevCatalog{
		DefaultModel: "jev-latest",
		Models: []JevModelConfig{
			{ID: "jev-2", MatchExact: []string{"jev-2-20261001"}, InputPerMTokUSD: 0.08, PricingSource: "jev_2"},
			{ID: "jev-latest", MatchExact: []string{"jev-latest"}, MatchPrefix: []string{"jev-"}, InputPerMTokUSD: 0.042, PricingSource: "jev_1"},
		},
	}

	got, ok := catalog.ResolvePricing("jev-2-20261001", "jev-latest")
	if !ok || got.PricingSource != "jev_2" || got.InputPerMTokUSD != 0.08 {
		t.Fatalf("ResolvePricing() = %#v, %v", got, ok)
	}
}

func TestJevCatalogFallsBackToRequestedAliasThenDefault(t *testing.T) {
	catalog := JevCatalog{
		DefaultModel: "jev-latest",
		Models: []JevModelConfig{
			{ID: "jev-latest", MatchExact: []string{"jev-latest"}, InputPerMTokUSD: 0.042, PricingSource: "jev_1"},
		},
	}

	got, ok := catalog.ResolvePricing("unknown-concrete", "jev-latest")
	if !ok || got.PricingSource != "jev_1" {
		t.Fatalf("alias ResolvePricing() = %#v, %v", got, ok)
	}
	got, ok = catalog.ResolvePricing("unknown-concrete", "unknown-alias")
	if !ok || got.ID != "jev-latest" {
		t.Fatalf("default ResolvePricing() = %#v, %v", got, ok)
	}
}

func TestLoadJevCatalogIncludesReplaceablePricingAndPolicy(t *testing.T) {
	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if catalog.DefaultModel != "jev-1.14.0" {
		t.Fatalf("DefaultModel = %q", catalog.DefaultModel)
	}
	if catalog.GatePolicy.Version != "jev-quality-gate-v5" {
		t.Fatalf("policy version = %q", catalog.GatePolicy.Version)
	}
	if catalog.GatePolicy.MinimumConfidence != 0.5 || catalog.GatePolicy.ConfidenceScoreMargin != 0.1 || catalog.GatePolicy.MinPassingProbability != 0.85 || catalog.GatePolicy.SignalThresholds["has_contradiction"] != 0.5 {
		t.Fatalf("policy = %#v", catalog.GatePolicy)
	}
	pricing, ok := catalog.ResolvePricing("jev-1.14.0", "jev-latest")
	if !ok || pricing.ID != "jev-1.14.0" || pricing.InputPerMTokUSD != 0.042 || pricing.OutputPerMTokUSD != 0 {
		t.Fatalf("pricing = %#v, %v", pricing, ok)
	}
}

func TestJevPromotionExpiresAtUTCAndPreservesHistoricalPricing(t *testing.T) {
	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	pricing, ok := catalog.ResolvePricingAt("jev-1.16.0", "jev-1.16.0", before)
	if !ok || pricing.InputPerMTokUSD != 0.021 || pricing.PricingSource != "typesafe_jev_1_16_promo_2026_12_18" {
		t.Fatalf("promo = %#v, %v", pricing, ok)
	}
	boundary := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	pricing, ok = catalog.ResolvePricingAt("jev-1.16.0", "jev-1.16.0", boundary)
	if !ok || pricing.InputPerMTokUSD != 0.042 || pricing.PricingSource != "typesafe_jev_1_16_2026_12_18" {
		t.Fatalf("standard = %#v, %v", pricing, ok)
	}
	pricing, ok = catalog.ResolvePricingAt("jev-1.14.0", "jev-1.14.0", before)
	if !ok || pricing.InputPerMTokUSD != 0.042 || pricing.PricingSource != "typesafe_jev_1_14_2026_10_14" {
		t.Fatalf("historical = %#v, %v", pricing, ok)
	}
}

func TestJevCatalogPolicyAcceptsConsistentMostlyCompliantScores(t *testing.T) {
	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	dimensions := map[string]JevDimension{
		"source_support":     {Score: 0.75, RawScore: 3, Confidence: 0.80},
		"contradiction_free": {Score: 0.75, RawScore: 3, Confidence: 0.80},
		"coverage":           {Score: 0.75, RawScore: 3, Confidence: 0.80},
		"inference_control":  {Score: 0.75, RawScore: 3, Confidence: 0.80},
		"specificity":        {Score: 0.75, RawScore: 3, Confidence: 0.80},
	}

	got := EvaluateJevGate(dimensions, map[string]JevSignal{"has_unsupported_fact": {Probability: 0.01}, "has_contradiction": {Probability: 0.01}}, []string{"source_support", "contradiction_free"}, catalog.GatePolicy)
	if got.Decision != JevDecisionAccepted {
		t.Fatalf("mostly compliant Jev evaluation should be accepted: %#v", got)
	}
}

func TestJevCatalogPolicyUsesConfidenceOnlyNearPassingBoundary(t *testing.T) {
	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	dimensions := map[string]JevDimension{
		"facts_support":           {Score: 0.90, RawScore: 3.6, Confidence: 0.20},
		"contradiction_free":      {Score: 0.75, RawScore: 3, Confidence: 0.25},
		"coverage":                {Score: 0.75, RawScore: 3, Confidence: 0.30},
		"inference_control":       {Score: 0.75, RawScore: 3, Confidence: 0.35},
		"entity_numeric_accuracy": {Score: 0.75, RawScore: 3, Confidence: 0.40},
	}

	got := EvaluateJevGate(dimensions, map[string]JevSignal{"has_unsupported_claim": {Probability: 0.01}, "has_contradiction": {Probability: 0.01}, "has_entity_numeric_mismatch": {Probability: 0.01}}, []string{"facts_support", "contradiction_free"}, catalog.GatePolicy)
	if got.Decision != JevDecisionEscalated || got.EscalationReason != JevEscalationLowConfidence {
		t.Fatalf("low-confidence boundary score should be escalated: %#v", got)
	}
	if got.MinimumConfidence != 0.20 {
		t.Fatalf("minimum confidence should remain observable: %#v", got)
	}
}

func TestJevCatalogPolicyAcceptsLowConfidenceWhenPassingRubricLevelsAreLikely(t *testing.T) {
	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	dimensions := map[string]JevDimension{
		"source_support":     {Score: 0.95, Confidence: 0.90},
		"contradiction_free": {Score: 0.95, Confidence: 0.90},
		"coverage":           {Score: 0.95, Confidence: 0.90},
		"inference_control":  {Score: 0.82, Confidence: 0.42, Probabilities: map[string]float64{"0": 0.01, "1": 0.01, "2": 0.12, "3": 0.38, "4": 0.48}},
		"specificity":        {Score: 0.95, Confidence: 0.90},
	}

	got := EvaluateJevGate(dimensions, map[string]JevSignal{"has_unsupported_fact": {Probability: 0.01}, "has_contradiction": {Probability: 0.01}}, []string{"source_support", "contradiction_free"}, catalog.GatePolicy)
	if got.Decision != JevDecisionAccepted {
		t.Fatalf("passing rubric levels have 86%% probability despite low confidence in the exact score: %#v", got)
	}
}

func TestJevCatalogPolicyEscalatesMaterialDimensionProblem(t *testing.T) {
	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	dimensions := map[string]JevDimension{
		"source_support":     {Score: 0.50, RawScore: 2, Confidence: 0.90},
		"contradiction_free": {Score: 1.00, RawScore: 4, Confidence: 0.90},
		"coverage":           {Score: 1.00, RawScore: 4, Confidence: 0.90},
		"inference_control":  {Score: 1.00, RawScore: 4, Confidence: 0.90},
		"specificity":        {Score: 1.00, RawScore: 4, Confidence: 0.90},
	}

	got := EvaluateJevGate(dimensions, nil, []string{"source_support", "contradiction_free"}, catalog.GatePolicy)
	if got.Decision != JevDecisionEscalated || got.EscalationReason != JevEscalationCriticalDimensionLow {
		t.Fatalf("material Jev problem should be escalated: %#v", got)
	}
}
