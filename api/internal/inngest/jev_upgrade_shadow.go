package inngest

import (
	"context"
	"fmt"
	"log"
	"reflect"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/inngest/inngestgo"
	"github.com/inngest/inngestgo/step"
	"github.com/jackc/pgx/v5/pgxpool"
)

const jevUpgradeShadowModel = "jev-1.16.0"
const jevUpgradeReferenceModel = "jev-1.14.0"

// Only reserve a sample after the actual production reference has returned.
// Any failure here leaves the production decision intact.
func dispatchJevUpgradeShadow(ctx context.Context, deps processItemDeps, config jevPrecheckConfig, result *jevPrecheckStepResult) {
	if result == nil || result.Skipped || result.Evaluation == nil || deps.jevShadowRepo == nil || deps.publisher == nil ||
		config.Provider != "jev" || config.Catalog.DefaultModel != jevUpgradeReferenceModel ||
		result.Evaluation.RequestedModel != jevUpgradeReferenceModel || result.Evaluation.Model != jevUpgradeReferenceModel ||
		config.UserID == nil || config.ItemID == nil || config.LogicalTrigger == "" ||
		(result.Gate.Decision != service.JevDecisionAccepted && result.Gate.Decision != service.JevDecisionEscalated) {
		return
	}
	userID, itemID := strings.TrimSpace(*config.UserID), strings.TrimSpace(*config.ItemID)
	materialHash := productionMaterialHash(config)
	if userID == "" || itemID == "" || materialHash == "" {
		return
	}
	reference := jevUpgradeOutcome(result.Evaluation, result.Gate)
	_, err := step.Run(ctx, jevStepName("enqueue-jev-upgrade-shadow-"+config.Kind, config.Catalog.GatePolicy.Version, config.Attempt), func(callCtx context.Context) (bool, error) {
		callCtx, cancel := context.WithTimeout(callCtx, 5*time.Second)
		defer cancel()
		sampleID, err := deps.jevShadowRepo.Reserve(callCtx, userID, itemID, config.Kind, config.LogicalTrigger, materialHash, config.Attempt, reference, time.Now())
		if err != nil || sampleID == "" {
			return false, err
		}
		event := service.JevUpgradeShadowEventData{SampleID: sampleID, UserID: userID, ItemID: itemID, Kind: config.Kind,
			LogicalTrigger: config.LogicalTrigger, Attempt: config.Attempt, MaterialHash: materialHash, Title: config.Title,
			Content: config.Content, Facts: config.Facts, Summary: config.Candidate, Policy: config.Catalog.GatePolicy}
		if err := deps.publisher.SendJevUpgradeShadowE(callCtx, event); err != nil {
			return false, err
		}
		return true, nil
	})
	if err != nil {
		log.Printf("jev upgrade shadow enqueue failed open kind=%s: %v", config.Kind, err)
	}
}

func jevUpgradeOutcome(evaluation *service.JevEvaluation, gate service.JevGateResult) repository.JevShadowOutcome {
	out := repository.JevShadowOutcome{Model: evaluation.Model, Decision: string(gate.Decision), Dimensions: make(map[string]repository.JevShadowDimension), RequestAttempted: true}
	for name, dimension := range evaluation.Dimensions {
		out.Dimensions[name] = repository.JevShadowDimension{Score: dimension.Score, Confidence: dimension.Confidence}
	}
	out.InputTokens, out.OutputTokens = evaluation.Usage.InputTokens, evaluation.Usage.OutputTokens
	out.EstimatedCostUSD, out.PricingSource, out.LatencyMS = evaluation.Usage.EstimatedCostUSD, evaluation.Usage.PricingSource, evaluation.LatencyMS
	return out
}

func jevUpgradeShadowFn(client inngestgo.Client, db *pgxpool.Pool, keys *service.UserKeyProvider, _ service.JSONCache) (inngestgo.ServableFunction, error) {
	catalog, err := service.LoadJevCatalog()
	if err != nil {
		return nil, err
	}
	catalog.DefaultModel = jevUpgradeShadowModel
	candidateClient := service.NewJevClientFromCatalog(catalog)
	options, err := functionOptsWithStepConcurrency(inngestgo.FunctionOpts{ID: "evaluate-jev-upgrade-shadow", Name: "Evaluate Jev Upgrade Shadow"}, []inngestgo.ConfigStepConcurrency{{Limit: 1}})
	if err != nil {
		return nil, err
	}
	repo := repository.NewJevShadowRepo(db)
	return inngestgo.CreateFunction(client, options, inngestgo.EventTrigger("item/jev-upgrade-shadow.requested", nil), func(ctx context.Context, input inngestgo.Input[service.JevUpgradeShadowEventData]) (any, error) {
		d := input.Event.Data
		if d.SampleID == "" || d.UserID == "" || d.ItemID == "" || (d.Kind != "facts" && d.Kind != "faithfulness") || !reflect.DeepEqual(d.Policy, catalog.GatePolicy) {
			return false, nil
		}
		config := jevPrecheckConfig{Kind: d.Kind, LogicalTrigger: d.LogicalTrigger, Title: d.Title, Content: d.Content, Facts: d.Facts, Candidate: d.Summary}
		if productionMaterialHash(config) != d.MaterialHash {
			return false, nil
		}
		// The claim is inside the paid-call step. A crash after claiming is
		// recorded as incomplete and cannot trigger another paid request.
		outcome, err := step.Run(ctx, "jev-upgrade-shadow-provider-call", func(callCtx context.Context) (*repository.JevShadowOutcome, error) {
			sample, err := repo.GetSample(callCtx, d.UserID, d.SampleID, time.Now())
			if err != nil {
				return nil, err
			}
			if sample == nil || sample.Status != "pending" || sample.ItemID != d.ItemID || sample.Kind != d.Kind || sample.LogicalTrigger != d.LogicalTrigger || sample.Attempt != d.Attempt || sample.MaterialHash != d.MaterialHash {
				return nil, nil
			}
			claimed, err := repo.Claim(callCtx, d.UserID, d.SampleID, time.Now())
			if err != nil || !claimed {
				return nil, err
			}
			key, err := keys.GetAPIKey(callCtx, d.UserID, "jev")
			if err != nil {
				return &repository.JevShadowOutcome{Decision: "error", ErrorKind: "configuration_error", ErrorCode: "shadow_key_lookup_failed"}, nil
			}
			if key == nil || strings.TrimSpace(*key) == "" {
				return &repository.JevShadowOutcome{Decision: "error", ErrorKind: "configuration_error", ErrorCode: "shadow_configuration_error"}, nil
			}
			callCtx, cancel := context.WithTimeout(callCtx, 30*time.Second)
			defer cancel()
			var evaluation *service.JevEvaluation
			critical := []string{"source_support", "contradiction_free"}
			if d.Kind == "facts" {
				evaluation, err = candidateClient.EvaluateFacts(callCtx, *key, d.Title, d.Content, d.Facts)
			} else {
				critical = []string{"facts_support", "contradiction_free"}
				evaluation, err = candidateClient.EvaluateFaithfulness(callCtx, *key, d.Title, d.Facts, d.Summary)
			}
			if err != nil {
				return &repository.JevShadowOutcome{Decision: "error", ErrorKind: string(classifyJevEscalation(err)), ErrorCode: classifyShadowFailure(err), RequestAttempted: true}, nil
			}
			if evaluation == nil {
				return &repository.JevShadowOutcome{Decision: "error", ErrorKind: "missing_evaluation", ErrorCode: "shadow_schema_invalid", RequestAttempted: true}, nil
			}
			gate := service.EvaluateJevGate(evaluation.Dimensions, evaluation.Signals, critical, d.Policy)
			out := jevUpgradeOutcome(evaluation, gate)
			if evaluation.Model != jevUpgradeShadowModel {
				out.Decision, out.ErrorKind, out.PricingSource = "error", "returned_model_mismatch", "unknown_returned_model"
				out.ErrorCode = "shadow_returned_model_mismatch"
			}
			return &out, nil
		})
		if err != nil || outcome == nil {
			// The sample remains claimed. Inngest retries this durable step and
			// its provider call result is retained by the step identity.
			return false, err
		}
		return step.Run(ctx, "persist-jev-upgrade-shadow", func(callCtx context.Context) (bool, error) {
			if err := repo.Complete(callCtx, d.UserID, d.SampleID, *outcome); err != nil {
				log.Printf("jev upgrade shadow persistence failed code=shadow_persistence_database_error kind=%s", d.Kind)
				return false, fmt.Errorf("persist Jev upgrade shadow: %w", err)
			}
			return true, nil
		})
	})
}
