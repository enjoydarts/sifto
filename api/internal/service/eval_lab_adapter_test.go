package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type evalLabKeyProviderStub struct{ calls int }

func (s *evalLabKeyProviderStub) GetAPIKey(context.Context, string, string) (*string, error) {
	s.calls++
	return nil, nil
}

func testEvalLabCatalog() JevCatalog {
	return JevCatalog{
		DefaultModel: "jev-v1",
		Models:       []JevModelConfig{{ID: "jev-v1", MatchExact: []string{"jev-latest"}, InputPerMTokUSD: 1, OutputPerMTokUSD: 2, PricingSource: "fixture"}},
		GatePolicy:   JevGatePolicy{Version: "gate-v1", AggregateThreshold: 0.8, MinimumDimensionScore: 0.7, MinimumConfidence: 0.5, CriticalDimensionScore: 0.5},
	}
}

func TestProductionFactsManifestMatchesAdapterPayload(t *testing.T) {
	catalog := testEvalLabCatalog()
	hash := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		digest := sha256.Sum256(payload)
		hash <- hex.EncodeToString(digest[:])
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	client := NewJevClient(server.URL, server.Client(), catalog)
	facts := []string{"fact in fixture"}
	manifest, err := ProductionFactsManifest(catalog, "jev", catalog.DefaultModel, "title", "article", facts)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = client.EvaluateFacts(context.Background(), "fixture", "title", "article", facts)
	select {
	case got := <-hash:
		if got != manifest.RequestHash || manifest.DecisionRulesHash == "" || manifest.HashSchemaVersion != EvalLabHashSchemaVersion {
			t.Fatalf("logged request manifest differs from actual mock adapter payload, manifest=%+v hash=%v", manifest, got)
		}
	default:
		t.Fatal("mock adapter did not observe a request")
	}
}

func TestPlanEvalLabFaithfulnessIsDeterministicAndUsesPinnedDatasetHash(t *testing.T) {
	catalog := testEvalLabCatalog()
	target := EvalLabTarget{Provider: "jev", DatasetHash: "published-dataset-sha"}
	cases := []EvalLabFaithfulnessCase{
		{CaseKey: "case-a", Title: "T", Facts: []string{"fact"}, Summary: "summary", ExpectedTruth: "supported"},
		{CaseKey: "case-b", Facts: []string{"another fact"}, Summary: "another summary", ExpectedTruth: "unsupported"},
	}
	first, err := PlanEvalLabFaithfulness(catalog, target, cases)
	if err != nil {
		t.Fatal(err)
	}
	second, err := PlanEvalLabFaithfulness(catalog, target, cases)
	if err != nil {
		t.Fatal(err)
	}
	if first.Manifest.DatasetHash != target.DatasetHash || first.Manifest.RequestHash != second.Manifest.RequestHash {
		t.Fatalf("plan hashes are not stable or dataset hash was not pinned: %#v %#v", first.Manifest, second.Manifest)
	}
	if first.PlannedCount != len(cases) || !first.Manifest.CostEstimateKnown || first.Manifest.EstimatedCostUSD <= 0 {
		t.Fatalf("plan did not return expected counts and estimate: %#v", first)
	}
}

func TestEvalLabRequestHashDoesNotDependOnPricingCatalog(t *testing.T) {
	catalog := testEvalLabCatalog()
	target := EvalLabTarget{Provider: "jev", DatasetHash: "dataset-v1"}
	cases := []EvalLabFaithfulnessCase{{CaseKey: "case-a", Facts: []string{"fact"}, Summary: "summary"}}
	first, err := PlanEvalLabFaithfulness(catalog, target, cases)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Models[0].InputPerMTokUSD = 4
	second, err := PlanEvalLabFaithfulness(catalog, target, cases)
	if err != nil {
		t.Fatal(err)
	}
	if first.Manifest.RequestHash != second.Manifest.RequestHash || first.Manifest.EstimatedCostUSD == second.Manifest.EstimatedCostUSD {
		t.Fatalf("pricing changed request identity or failed to change estimate: first=%#v second=%#v", first.Manifest, second.Manifest)
	}
}

func TestPlanEvalLabFaithfulnessHashesMeaningfulInputs(t *testing.T) {
	catalog := testEvalLabCatalog()
	target := EvalLabTarget{Provider: "jev"}
	item := EvalLabFaithfulnessCase{CaseKey: "case-a", Facts: []string{"fact"}, Summary: "summary"}
	first, err := PlanEvalLabFaithfulness(catalog, target, []EvalLabFaithfulnessCase{item})
	if err != nil {
		t.Fatal(err)
	}
	item.Summary = "changed summary"
	second, err := PlanEvalLabFaithfulness(catalog, target, []EvalLabFaithfulnessCase{item})
	if err != nil {
		t.Fatal(err)
	}
	if first.Cases[0].SemanticInputHash == second.Cases[0].SemanticInputHash || first.Cases[0].RequestHash == second.Cases[0].RequestHash {
		t.Fatal("meaningful case input change did not change its hashes")
	}
}

func TestEvalLabConservativeCostEstimateRequiresUnknownCostCap(t *testing.T) {
	catalog := testEvalLabCatalog()
	if _, _, err := EvalLabConservativeCostEstimate(catalog, "unknown-model", 100, 100, 0); err == nil {
		t.Fatal("unknown pricing should require an explicit cap")
	}
	cost, known, err := EvalLabConservativeCostEstimate(catalog, "unknown-model", 100, 100, 0.25)
	if err != nil || known || cost != 0.25 {
		t.Fatalf("unexpected capped estimate: cost=%v known=%v err=%v", cost, known, err)
	}
}

func TestPlanEvalLabFaithfulnessSumsUnknownCostCapPerCase(t *testing.T) {
	catalog := testEvalLabCatalog()
	catalog.Models = append(catalog.Models, JevModelConfig{ID: "jev-unpriced"})
	cases := []EvalLabFaithfulnessCase{
		{CaseKey: "case-a", Facts: []string{"fact"}, Summary: "summary"},
		{CaseKey: "case-b", Facts: []string{"fact"}, Summary: "summary"},
	}
	plan, err := PlanEvalLabFaithfulness(catalog, EvalLabTarget{Provider: "jev", RequestedModel: "jev-unpriced", UnknownCostCapUSD: 0.25}, cases)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Manifest.CostEstimateKnown || plan.Manifest.EstimatedCostUSD != 0.5 {
		t.Fatalf("unknown costs must reserve the configured cap for each case: %#v", plan.Manifest)
	}
	for _, item := range plan.Cases {
		if item.CostEstimateKnown || item.EstimatedCostUSD != 0.25 {
			t.Fatalf("unexpected per-case capped estimate: %#v", item)
		}
	}
}

func TestPlanEvalLabFaithfulnessAcceptsExplicitZeroCostCatalogModel(t *testing.T) {
	catalog := testEvalLabCatalog()
	catalog.Models = []JevModelConfig{{ID: "free-model", PricingSource: "official-free-tier"}}
	plan, err := PlanEvalLabFaithfulness(catalog, EvalLabTarget{Provider: "jev", RequestedModel: "free-model"},
		[]EvalLabFaithfulnessCase{{CaseKey: "case-a", Facts: []string{"fact"}, Summary: "summary"}})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Manifest.CostEstimateKnown || plan.Manifest.EstimatedCostUSD != 0 || !plan.Cases[0].CostEstimateKnown {
		t.Fatalf("explicit zero-rate catalog price should be a known no-cost estimate: %#v", plan)
	}
}

func TestEvalLabPinnedManifestMismatchStopsBeforeCredentialLookup(t *testing.T) {
	keys := &evalLabKeyProviderStub{}
	adapter := NewEvalLabAdapter(keys)
	_, err := adapter.EvaluateFaithfulness(context.Background(), "user-1", EvalLabTarget{Provider: "jev"}, testEvalLabCatalog(),
		EvalLabFaithfulnessCase{CaseKey: "case-a", Facts: []string{"fact"}, Summary: "summary"}, EvalLabManifest{})
	if err == nil || keys.calls != 0 {
		t.Fatalf("mismatched plan should fail before credential lookup, calls=%d err=%v", keys.calls, err)
	}
}

func TestEvalLabReturnedModelRequiresCatalogMatchForCost(t *testing.T) {
	catalog := testEvalLabCatalog()
	if !catalogRecognizesReturnedModel(catalog, "jev-latest") || catalogRecognizesReturnedModel(catalog, "unlisted-runtime-version") {
		t.Fatal("returned model recognition did not preserve aliases and reject unknown versions")
	}
}
