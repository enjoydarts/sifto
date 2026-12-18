package inngest

import (
	"context"

	"log"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/inngest/inngestgo/step"
)

const d1GateTimeout = 10 * time.Second
const d1GatePolicyVersion = "d1-conditional-gate-v1"

func qualityGateComment(provider string) string {
	if provider == "d1" {
		return "D1の高信頼品質ゲートを通過しました。"
	}
	return "Jevの高信頼品質ゲートを通過しました。"
}

// Only uncertainty or noncritical score issues can be rescued by D1.
func selectQualityGate(jev *jevPrecheckStepResult, evaluateD1 func() *jevPrecheckStepResult) (string, bool) {
	if jev != nil && !jev.Skipped && jev.Gate.Decision == service.JevDecisionAccepted {
		return "jev", false
	}
	if jev == nil || jev.Skipped || jev.Gate.Decision != service.JevDecisionEscalated {
		return "", false
	}
	switch jev.Gate.EscalationReason {
	case service.JevEscalationLowConfidence, service.JevEscalationLowDimensionScore:
		d1 := evaluateD1()
		if d1 != nil && !d1.Skipped && d1.Gate.Decision == service.JevDecisionAccepted {
			return "d1", true
		}
		return "", true
	}
	return "", false
}

// Persist scheduling intent before either evaluator runs. Only the boolean
// outcome is checkpointed. Credentials stay inside the step.
func recordPairPlan(ctx context.Context, deps processItemDeps, config, d1Config jevPrecheckConfig) *bool {
	if deps.qualityRepo == nil || deps.jev == nil || deps.d1 == nil || deps.keyProvider == nil || deps.publisher == nil ||
		config.UserID == nil || config.ItemID == nil || config.LogicalTrigger == "" {
		return nil
	}
	planned, err := step.Run(ctx, "record-pair-plan-"+config.StepName, func(callCtx context.Context) (*bool, error) {
		callCtx, cancel := context.WithTimeout(callCtx, 3*time.Second)
		defer cancel()
		for _, provider := range []string{"jev", "d1"} {
			key, err := deps.keyProvider.GetAPIKey(callCtx, *config.UserID, provider)
			if err != nil {
				log.Printf("record pair plan key lookup failed open kind=%s provider=%s", config.Kind, provider)
				return nil, nil
			}
			if key == nil || strings.TrimSpace(*key) == "" {
				notPlanned := false
				return &notPlanned, nil
			}
		}
		fingerprint := func(c jevPrecheckConfig) string {
			m, ok := productionQualityManifest(c, &service.JevEvaluation{RequestedModel: c.Catalog.DefaultModel, Model: c.Catalog.DefaultModel})
			if !ok {
				return ""
			}
			return m.ComparisonFingerprint
		}
		gate := d1Config
		gate.Catalog.GatePolicy.Version = d1GatePolicyVersion
		err := deps.qualityRepo.RecordPairPlan(callCtx, repository.ProductionPairPlan{User: *config.UserID, Item: *config.ItemID, Kind: config.Kind, Trigger: config.LogicalTrigger, Attempt: config.Attempt,
			AModel: d1Config.Catalog.DefaultModel, BModel: config.Catalog.DefaultModel, AGateFingerprint: fingerprint(gate), AShadowFingerprint: fingerprint(d1Config), BFingerprint: fingerprint(config), MaterialHash: productionMaterialHash(config)})
		if err != nil {
			log.Printf("record pair plan failed open kind=%s err=%v", config.Kind, err)
			return nil, nil
		}
		ok := true
		return &ok, nil
	})
	if err != nil {
		log.Printf("record pair plan failed open kind=%s item_id=%s err=%v", config.Kind, *config.ItemID, err)
		return nil
	}
	return planned
}

func executeConditionalQualityGate(ctx context.Context, deps processItemDeps, jevConfig, d1Config jevPrecheckConfig, shadow func()) string {
	jevConfig.PairPlanned = recordPairPlan(ctx, deps, jevConfig, d1Config)
	d1Config.PairPlanned = jevConfig.PairPlanned
	jev := executeQualityPrecheck(ctx, deps, jevConfig)
	dispatchJevUpgradeShadow(ctx, deps, jevConfig, jev)
	recordBranch := func(branch string) {
		if jevConfig.PairPlanned == nil || !*jevConfig.PairPlanned {
			return
		}
		_, err := step.Run(ctx, "record-d1-"+branch+"-"+jevConfig.StepName, func(callCtx context.Context) (bool, error) {
			callCtx, cancel := context.WithTimeout(callCtx, 3*time.Second)
			defer cancel()
			err := deps.qualityRepo.RecordPairBranch(callCtx, *jevConfig.UserID, *jevConfig.ItemID, jevConfig.Kind, jevConfig.LogicalTrigger, jevConfig.Attempt, branch)
			if err != nil {
				log.Printf("record pair branch failed open kind=%s err=%v", jevConfig.Kind, err)
			}
			return err == nil, nil
		})
		if err != nil {
			log.Printf("record pair branch failed open kind=%s err=%v", jevConfig.Kind, err)
		}
	}
	provider, usedD1 := selectQualityGate(jev, func() *jevPrecheckStepResult {
		recordBranch("gate")
		d1Config.Catalog.GatePolicy.Version = d1GatePolicyVersion
		d1Config.StepName = jevStepName(d1Config.StepName, d1GatePolicyVersion, d1Config.Attempt)
		d1Config.Timeout = d1GateTimeout
		return executeQualityPrecheck(ctx, deps, d1Config)
	})
	if !usedD1 {
		recordBranch("shadow")
		shadow()
	}
	return provider
}
