package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
)

const EvalLabHashSchemaVersion = "sha256-canonical-json-v1"

// EvalLabFaithfulnessCase is the immutable input snapshot supplied by an
// Evaluation Lab dataset version. It deliberately contains no article ID.
type EvalLabFaithfulnessCase struct {
	CaseKey        string   `json:"case_key"`
	Title          string   `json:"title,omitempty"`
	Facts          []string `json:"facts"`
	Summary        string   `json:"summary"`
	ExpectedTruth  string   `json:"expected_truth,omitempty"`
	ExpectedAction string   `json:"expected_action,omitempty"`
	Severity       string   `json:"severity,omitempty"`
}

type EvalLabTarget struct {
	Provider          string  `json:"provider"`
	RequestedModel    string  `json:"requested_model,omitempty"`
	DatasetHash       string  `json:"dataset_hash,omitempty"`
	MaxOutputTokens   int     `json:"max_output_tokens,omitempty"`
	UnknownCostCapUSD float64 `json:"unknown_cost_cap_usd,omitempty"`
}

type EvalLabManifest struct {
	Provider              string  `json:"provider"`
	RequestedModel        string  `json:"requested_model"`
	DatasetHash           string  `json:"dataset_hash"`
	PromptHash            string  `json:"prompt_hash"`
	RubricHash            string  `json:"rubric_hash"`
	FormatHash            string  `json:"format_hash"`
	DecisionRulesHash     string  `json:"decision_rules_hash"`
	ExecutionConfigHash   string  `json:"execution_config_hash"`
	SemanticInputHash     string  `json:"semantic_input_hash"`
	RequestHash           string  `json:"request_hash"`
	ComparisonFingerprint string  `json:"comparison_fingerprint"`
	EstimatedCostUSD      float64 `json:"estimated_cost_usd"`
	CostEstimateKnown     bool    `json:"cost_estimate_known"`
	EstimatedInputTokens  int     `json:"estimated_input_tokens"`
	MaxOutputTokens       int     `json:"max_output_tokens"`
	HashSchemaVersion     string  `json:"hash_schema_version"`
}

type EvalLabPlan struct {
	Manifest     EvalLabManifest   `json:"manifest"`
	Cases        []EvalLabManifest `json:"cases"`
	PlannedCount int               `json:"planned_count"`
}

type EvalLabResult struct {
	CaseKey    string          `json:"case_key"`
	Manifest   EvalLabManifest `json:"manifest"`
	Evaluation *JevEvaluation  `json:"evaluation,omitempty"`
	Gate       JevGateResult   `json:"gate"`
	CostKnown  bool            `json:"cost_known"`
}

// EvalLabProviderCallError marks errors returned after entering the provider
// adapter. Callers can count the attempt and classify cost as potentially
// unknown without treating local validation or credential lookup as a call.
type EvalLabProviderCallError struct{ Err error }

func (e *EvalLabProviderCallError) Error() string {
	return "Evaluation Lab provider call: " + e.Err.Error()
}
func (e *EvalLabProviderCallError) Unwrap() error { return e.Err }

type EvalLabKeyProvider interface {
	GetAPIKey(context.Context, string, string) (*string, error)
}

type EvalLabAdapter struct {
	keys EvalLabKeyProvider
}

func NewEvalLabAdapter(keys EvalLabKeyProvider) *EvalLabAdapter {
	return &EvalLabAdapter{keys: keys}
}

// PlanEvalLabFaithfulness computes a frozen request manifest and conservative
// cost estimate without reading credentials or making network calls.
func PlanEvalLabFaithfulness(catalog JevCatalog, target EvalLabTarget, cases []EvalLabFaithfulnessCase) (EvalLabPlan, error) {
	provider := strings.ToLower(strings.TrimSpace(target.Provider))
	if provider != "jev" && provider != "d1" {
		return EvalLabPlan{}, fmt.Errorf("unsupported Evaluation Lab provider %q", target.Provider)
	}
	if len(cases) == 0 {
		return EvalLabPlan{}, errors.New("Evaluation Lab dataset has no cases")
	}
	requestedModel := strings.TrimSpace(target.RequestedModel)
	if requestedModel == "" {
		requestedModel = catalog.DefaultModel
	}
	if !catalogContainsEvalLabModel(catalog, requestedModel) {
		return EvalLabPlan{}, fmt.Errorf("model %q is not present in provider catalog", requestedModel)
	}
	if target.MaxOutputTokens <= 0 {
		target.MaxOutputTokens = 2048
	}
	if target.MaxOutputTokens > 32768 {
		return EvalLabPlan{}, errors.New("max_output_tokens exceeds 32768")
	}

	caseManifests := make([]EvalLabManifest, 0, len(cases))
	datasetValues := make([]any, 0, len(cases))
	var totalCost float64
	allCostKnown := true
	for _, item := range cases {
		if strings.TrimSpace(item.CaseKey) == "" || strings.TrimSpace(item.Summary) == "" {
			return EvalLabPlan{}, errors.New("each Evaluation Lab case requires case_key and summary")
		}
		manifest, err := evalLabCaseManifest(catalog, provider, requestedModel, target.MaxOutputTokens, item)
		if err != nil {
			return EvalLabPlan{}, err
		}
		caseManifests = append(caseManifests, manifest)
		datasetValues = append(datasetValues, map[string]any{"case": item, "input_hash": manifest.SemanticInputHash})
		if manifest.CostEstimateKnown {
			totalCost += manifest.EstimatedCostUSD
		} else {
			allCostKnown = false
			if target.UnknownCostCapUSD <= 0 || math.IsNaN(target.UnknownCostCapUSD) || math.IsInf(target.UnknownCostCapUSD, 0) {
				return EvalLabPlan{}, errors.New("model pricing is unavailable and no finite positive unknown-cost cap was configured")
			}
			caseManifests[len(caseManifests)-1].EstimatedCostUSD = target.UnknownCostCapUSD
			totalCost += target.UnknownCostCapUSD
		}
	}
	datasetHash, err := evalLabHash(datasetValues)
	if err != nil {
		return EvalLabPlan{}, err
	}
	if strings.TrimSpace(target.DatasetHash) != "" {
		datasetHash = strings.TrimSpace(target.DatasetHash)
	}
	for i := range caseManifests {
		caseManifests[i].DatasetHash = datasetHash
		caseManifests[i].ComparisonFingerprint, err = evalLabComparisonFingerprint(caseManifests[i])
		if err != nil {
			return EvalLabPlan{}, err
		}
	}
	requestHashes := make([]string, 0, len(caseManifests))
	for _, manifest := range caseManifests {
		requestHashes = append(requestHashes, manifest.RequestHash)
	}
	root, err := evalLabHash(map[string]any{"dataset_hash": datasetHash, "request_hashes": requestHashes})
	if err != nil {
		return EvalLabPlan{}, err
	}
	return EvalLabPlan{
		Manifest: EvalLabManifest{Provider: provider, RequestedModel: requestedModel, DatasetHash: datasetHash, RequestHash: root,
			ComparisonFingerprint: caseManifests[0].ComparisonFingerprint, EstimatedCostUSD: totalCost,
			CostEstimateKnown: allCostKnown, MaxOutputTokens: target.MaxOutputTokens, HashSchemaVersion: EvalLabHashSchemaVersion},
		Cases: caseManifests, PlannedCount: len(caseManifests),
	}, nil
}

// EvaluateFaithfulness sends exactly one provider request for the supplied
// case. It does not retry, route, persist production quality data, or invoke
// detailed verification. The caller accounts for each attempted call.
func (a *EvalLabAdapter) EvaluateFaithfulness(ctx context.Context, userID string, target EvalLabTarget, catalog JevCatalog, item EvalLabFaithfulnessCase, pinned EvalLabManifest) (*EvalLabResult, error) {
	if a == nil || a.keys == nil {
		return nil, errors.New("Evaluation Lab key provider is unavailable")
	}
	provider := strings.ToLower(strings.TrimSpace(target.Provider))
	if provider != "jev" && provider != "d1" {
		return nil, fmt.Errorf("unsupported Evaluation Lab provider %q", target.Provider)
	}
	requestedModel := strings.TrimSpace(target.RequestedModel)
	if requestedModel != "" {
		if !catalogContainsEvalLabModel(catalog, requestedModel) {
			return nil, fmt.Errorf("model %q is not present in provider catalog", requestedModel)
		}
		catalog.DefaultModel = requestedModel
	}
	manifest, err := evalLabCaseManifest(catalog, provider, catalog.DefaultModel, maxEvalLabOutputTokens(target.MaxOutputTokens), item)
	if err != nil {
		return nil, err
	}
	if pinned.Provider == "" || pinned.RequestedModel == "" || pinned.DatasetHash == "" || pinned.RequestHash != manifest.RequestHash ||
		pinned.PromptHash != manifest.PromptHash || pinned.RubricHash != manifest.RubricHash || pinned.FormatHash != manifest.FormatHash ||
		pinned.DecisionRulesHash != manifest.DecisionRulesHash || pinned.ExecutionConfigHash != manifest.ExecutionConfigHash ||
		pinned.SemanticInputHash != manifest.SemanticInputHash || pinned.Provider != manifest.Provider || pinned.RequestedModel != manifest.RequestedModel {
		return nil, errors.New("Evaluation Lab pinned manifest does not match the request")
	}
	if pinned.HashSchemaVersion != EvalLabHashSchemaVersion || (target.DatasetHash != "" && target.DatasetHash != pinned.DatasetHash) {
		return nil, errors.New("Evaluation Lab pinned dataset or hash schema does not match the plan")
	}
	manifest.DatasetHash = pinned.DatasetHash
	manifest.ComparisonFingerprint, err = evalLabComparisonFingerprint(manifest)
	if err != nil {
		return nil, err
	}
	if pinned.ComparisonFingerprint != manifest.ComparisonFingerprint {
		return nil, errors.New("Evaluation Lab pinned comparison fingerprint does not match the request")
	}
	key, err := a.keys.GetAPIKey(ctx, userID, provider)
	if err != nil {
		return nil, err
	}
	if key == nil || strings.TrimSpace(*key) == "" {
		return nil, fmt.Errorf("%s API key is not configured", provider)
	}
	var client *JevClient
	if provider == "d1" {
		client = NewD1ClientFromCatalog(catalog)
	} else {
		client = NewJevClientFromCatalog(catalog)
	}
	client.http.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	evaluation, err := client.EvaluateFaithfulness(ctx, *key, item.Title, item.Facts, item.Summary)
	if err != nil {
		return nil, &EvalLabProviderCallError{Err: err}
	}
	costKnown := catalogRecognizesReturnedModel(catalog, evaluation.Model)
	if !costKnown {
		evaluation.Usage.EstimatedCostUSD = 0
		evaluation.Usage.PricingSource = "unknown_returned_model"
	}
	critical := []string{"facts_support", "contradiction_free"}
	return &EvalLabResult{CaseKey: item.CaseKey, Manifest: manifest, Evaluation: evaluation,
		Gate: EvaluateJevGate(evaluation.Dimensions, evaluation.Signals, critical, catalog.GatePolicy), CostKnown: costKnown}, nil
}

func maxEvalLabOutputTokens(value int) int {
	if value <= 0 {
		return 2048
	}
	return value
}

func evalLabCaseManifest(catalog JevCatalog, provider, model string, outputLimit int, item EvalLabFaithfulnessCase) (EvalLabManifest, error) {
	questions := faithfulnessJevQuestions()
	if provider == "d1" {
		questions["inference_control"] = d1FaithfulnessInferenceQuestion()
	}
	state := map[string]any{"title": item.Title, "facts": item.Facts, "summary": item.Summary}
	return evalLabRequestManifest(catalog, provider, model, outputLimit, state, questions, []string{"facts_support", "contradiction_free"})
}

// ProductionFactsManifest describes the request already recorded by the production adapter.
func ProductionFactsManifest(catalog JevCatalog, provider, requestedModel, title, content string, facts []string) (EvalLabManifest, error) {
	state := map[string]any{"title": title, "source_content": content, "extracted_facts": facts}
	return evalLabRequestManifest(catalog, provider, requestedModel, 0, state, factsJevQuestions(), []string{"source_support", "contradiction_free"})
}

func evalLabRequestManifest(catalog JevCatalog, provider, model string, outputLimit int, state, questions map[string]any, critical []string) (EvalLabManifest, error) {
	semanticInputHash, err := evalLabHash(state)
	if err != nil {
		return EvalLabManifest{}, err
	}
	questionList := make([]map[string]any, 0, len(questions))
	keys := make([]string, 0, len(questions))
	for key := range questions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	// encoding/json orders map keys, and the provider contract is keyed by ID.
	for _, key := range keys {
		questionList = append(questionList, map[string]any{"id": key, "definition": questions[key]})
	}
	promptParts := make([]any, 0, len(questionList))
	rubricParts := make([]any, 0, len(questionList))
	for _, question := range questionList {
		definition := question["definition"].(map[string]any)
		promptParts = append(promptParts, map[string]any{"id": question["id"], "instructions": definition["instructions"]})
		rubricParts = append(rubricParts, map[string]any{"id": question["id"], "type": definition["type"], "criteria": definition["criteria"]})
	}
	promptHash, err := evalLabHash(promptParts)
	if err != nil {
		return EvalLabManifest{}, err
	}
	rubricHash, err := evalLabHash(rubricParts)
	if err != nil {
		return EvalLabManifest{}, err
	}
	formatHash, err := evalLabHash(map[string]any{"api": "systemone-v1", "request_fields": []string{"model", "state", "questions"}, "response_fields": []string{"model", "answers", "usage"}})
	if err != nil {
		return EvalLabManifest{}, err
	}
	decisionRulesHash, err := evalLabHash(map[string]any{"gate_policy": catalog.GatePolicy, "critical_dimensions": critical})
	if err != nil {
		return EvalLabManifest{}, err
	}
	executionConfigHash, err := evalLabHash(map[string]any{"provider": provider, "endpoint": map[string]string{"jev": "https://api.typesafe.ai/v1/systemone", "d1": "https://api.liquid.ai/decisions/v1/systemone"}[provider], "adapter_version": "systemone-adapter-v1"})
	if err != nil {
		return EvalLabManifest{}, err
	}
	request := map[string]any{"model": model, "state": state, "questions": questions}
	requestBytes, err := json.Marshal(request)
	if err != nil {
		return EvalLabManifest{}, err
	}
	requestHash, err := evalLabHash(request)
	if err != nil {
		return EvalLabManifest{}, err
	}
	pricing, known := evalLabPricing(catalog, model)
	// One token per serialized request byte is intentionally conservative and
	// includes the rubric and instructions as well as the case input.
	inputTokens := len(requestBytes)
	cost := 0.0
	if known && strings.TrimSpace(pricing.PricingSource) != "" && pricing.InputPerMTokUSD >= 0 && pricing.OutputPerMTokUSD >= 0 {
		cost = float64(inputTokens)*pricing.InputPerMTokUSD/1_000_000 + float64(outputLimit)*pricing.OutputPerMTokUSD/1_000_000
	} else {
		known = false
	}
	return EvalLabManifest{Provider: provider, RequestedModel: model, PromptHash: promptHash, RubricHash: rubricHash, FormatHash: formatHash,
		DecisionRulesHash: decisionRulesHash, ExecutionConfigHash: executionConfigHash, SemanticInputHash: semanticInputHash,
		RequestHash: requestHash, EstimatedCostUSD: cost, CostEstimateKnown: known, EstimatedInputTokens: inputTokens,
		MaxOutputTokens: outputLimit, HashSchemaVersion: EvalLabHashSchemaVersion}, nil
}

func evalLabHash(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func evalLabComparisonFingerprint(manifest EvalLabManifest) (string, error) {
	return evalLabHash(map[string]any{
		"provider": manifest.Provider, "model": manifest.RequestedModel,
		"dataset_hash": manifest.DatasetHash, "prompt_hash": manifest.PromptHash,
		"rubric_hash": manifest.RubricHash, "format_hash": manifest.FormatHash,
		"decision_rules_hash":   manifest.DecisionRulesHash,
		"execution_config_hash": manifest.ExecutionConfigHash,
	})
}

func catalogContainsEvalLabModel(catalog JevCatalog, requested string) bool {
	requested = strings.TrimSpace(requested)
	for _, model := range catalog.Models {
		if requested == model.ID || containsJevModel(model.MatchExact, requested) {
			return true
		}
	}
	return false
}

func evalLabPricing(catalog JevCatalog, requested string) (JevModelConfig, bool) {
	requested = strings.TrimSpace(requested)
	for _, model := range catalog.Models {
		if requested == model.ID || containsJevModel(model.MatchExact, requested) || matchesJevPrefix(model.MatchPrefix, requested) {
			return model, true
		}
	}
	return JevModelConfig{}, false
}

func matchesJevPrefix(prefixes []string, value string) bool {
	for _, prefix := range prefixes {
		if prefix != "" && strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func catalogRecognizesReturnedModel(catalog JevCatalog, returned string) bool {
	pricing, ok := evalLabPricing(catalog, returned)
	return ok && strings.TrimSpace(pricing.PricingSource) != "" && pricing.InputPerMTokUSD >= 0 && pricing.OutputPerMTokUSD >= 0
}

// EvalLabConservativeCostEstimate is exported for API previews that need an
// explicit cap when the catalog cannot price a target model.
func EvalLabConservativeCostEstimate(catalog JevCatalog, model string, inputBytes, maxOutputTokens int, unknownCostCapUSD float64) (float64, bool, error) {
	pricing, known := evalLabPricing(catalog, model)
	if !known || strings.TrimSpace(pricing.PricingSource) == "" || pricing.InputPerMTokUSD < 0 || pricing.OutputPerMTokUSD < 0 {
		if unknownCostCapUSD <= 0 || math.IsNaN(unknownCostCapUSD) || math.IsInf(unknownCostCapUSD, 0) {
			return 0, false, errors.New("unknown model pricing requires a finite positive cap")
		}
		return unknownCostCapUSD, false, nil
	}
	if inputBytes < 0 || maxOutputTokens <= 0 {
		return 0, false, errors.New("input bytes and output token limit must be positive")
	}
	return float64(inputBytes)*pricing.InputPerMTokUSD/1_000_000 + float64(maxOutputTokens)*pricing.OutputPerMTokUSD/1_000_000, true, nil
}
