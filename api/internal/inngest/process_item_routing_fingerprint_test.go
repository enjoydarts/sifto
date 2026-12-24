package inngest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/service"
)

func routingFingerprintTestCatalog() service.JevCatalog {
	return service.JevCatalog{
		DefaultModel: "jev-v1",
		Models:       []service.JevModelConfig{{ID: "jev-v1", MatchExact: []string{"jev-v1"}, PricingSource: "fixture", InputPerMTokUSD: 1, OutputPerMTokUSD: 2}},
		GatePolicy:   service.JevGatePolicy{Version: "gate-v1", AggregateThreshold: .8, MinimumDimensionScore: .7, MinimumConfidence: .5, CriticalDimensionScore: .5},
	}
}

func TestProductionRoutingFingerprintCoversFactsAndFaithfulnessGate(t *testing.T) {
	catalog := routingFingerprintTestCatalog()
	deps := processItemDeps{jev: &service.JevClient{}, jevCatalog: catalog, d1: &service.JevClient{}, d1Catalog: catalog}
	facts := productionRoutingFingerprint(deps, "facts")
	faithfulness := productionRoutingFingerprint(deps, "faithfulness")
	if facts == "" || faithfulness == "" {
		t.Fatalf("missing configured fingerprints: facts=%q faithfulness=%q", facts, faithfulness)
	}
	if facts == faithfulness {
		t.Fatal("routing fingerprints must be scoped by evaluation kind")
	}
	if facts != productionRoutingFingerprint(deps, "facts") || faithfulness != productionRoutingFingerprint(deps, "faithfulness") {
		t.Fatal("routing fingerprints must be deterministic")
	}
	changed := deps
	changed.jevCatalog.GatePolicy.Version = "gate-v2"
	if facts == productionRoutingFingerprint(changed, "facts") || faithfulness == productionRoutingFingerprint(changed, "faithfulness") {
		t.Fatal("both kinds must fingerprint the full configured gate policy")
	}
}

func TestProductionRoutingFingerprintKeepsExistingFaithfulnessValue(t *testing.T) {
	catalog := routingFingerprintTestCatalog()
	deps := processItemDeps{jev: &service.JevClient{}, jevCatalog: catalog, d1: &service.JevClient{}, d1Catalog: catalog}
	if got, want := productionRoutingFingerprint(deps, "faithfulness"), legacyFaithfulnessRoutingFingerprint(deps); got != want {
		t.Fatalf("faithfulness routing fingerprint changed: got %s want %s", got, want)
	}
}

// This mirrors the pre-Facts implementation to lock the persisted Faithfulness
// fingerprint contract without pinning a digest tied to a fixture catalog.
func legacyFaithfulnessRoutingFingerprint(deps processItemDeps) string {
	type gateConfiguration struct {
		Provider, Model, RubricHash, PromptHash, FormatHash, PolicyHash, ExecutionHash string
	}
	var gates []gateConfiguration
	for _, gate := range []struct {
		provider string
		catalog  service.JevCatalog
		client   *service.JevClient
	}{
		{provider: "jev", catalog: deps.jevCatalog, client: deps.jev},
		{provider: "d1", catalog: deps.d1Catalog, client: deps.d1},
	} {
		if gate.client == nil {
			continue
		}
		if gate.provider == "d1" {
			gate.catalog.GatePolicy.Version = d1GatePolicyVersion
		}
		input := service.EvalLabFaithfulnessCase{CaseKey: "routing-configuration", Facts: []string{"Configuration snapshot."}, Summary: "Configuration snapshot."}
		plan, err := service.PlanEvalLabFaithfulness(gate.catalog, service.EvalLabTarget{Provider: gate.provider, RequestedModel: gate.catalog.DefaultModel, UnknownCostCapUSD: 1}, []service.EvalLabFaithfulnessCase{input})
		if err != nil || len(plan.Cases) == 0 {
			return ""
		}
		m := plan.Cases[0]
		gates = append(gates, gateConfiguration{Provider: gate.provider, Model: m.RequestedModel, RubricHash: m.RubricHash, PromptHash: m.PromptHash,
			FormatHash: m.FormatHash, PolicyHash: m.DecisionRulesHash, ExecutionHash: m.ExecutionConfigHash})
	}
	snapshot, err := json.Marshal(struct {
		RoutingVersion     string
		Kind               string
		Evaluators         []gateConfiguration
		SecondaryFor       []service.JevEscalationReason
		SecondaryTimeoutMS int64
	}{RoutingVersion: "jev-then-conditional-d1-v1", Kind: "faithfulness", Evaluators: gates, SecondaryTimeoutMS: d1GateTimeout.Milliseconds(),
		SecondaryFor: []service.JevEscalationReason{service.JevEscalationLowConfidence, service.JevEscalationLowDimensionScore}})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(snapshot)
	return hex.EncodeToString(digest[:])
}
