package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func passingJevDimensions() map[string]JevDimension {
	return map[string]JevDimension{
		"source_support":     {Score: 0.95, Confidence: 0.96},
		"contradiction_free": {Score: 0.95, Confidence: 0.96},
		"coverage":           {Score: 0.90, Confidence: 0.95},
		"inference_control":  {Score: 0.90, Confidence: 0.94},
		"specificity":        {Score: 0.90, Confidence: 0.93},
	}
}

func passingJevSignals() map[string]JevSignal {
	return map[string]JevSignal{
		"has_unsupported_fact": {Probability: 0.02},
		"has_contradiction":    {Probability: 0.01},
	}
}

func TestJevClientRejectsAnswersWithUnexpectedDimensionNames(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-20260915","answers":{"source_support":{"type":"score","score":4,"confidence":1},"contradiction_free":{"type":"score","score":4,"confidence":1},"coverage":{"type":"score","score":4,"confidence":1},"inference_control":{"type":"score","score":4,"confidence":1},"unexpected":{"type":"score","score":4,"confidence":1},"has_unsupported_fact":{"type":"noul","noul":0},"has_contradiction":{"type":"noul","noul":0}},"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	catalog := JevCatalog{DefaultModel: "jev-latest", Models: []JevModelConfig{{ID: "jev-latest", MatchPrefix: []string{"jev-"}, InputPerMTokUSD: 0.042, PricingSource: "test"}}}
	client := NewJevClient(server.URL, server.Client(), catalog)
	_, err := client.EvaluateFacts(context.Background(), "secret", "title", "body", []string{"fact"})
	if err == nil || !strings.Contains(err.Error(), "missing Jev answer specificity") {
		t.Fatalf("error = %v", err)
	}
}

func TestD1ClientUsesDecisionEndpointAndCurrentCatalogPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions/v1/systemone" || r.Header.Get("Authorization") != "Bearer liquid_test" {
			t.Errorf("request path=%q authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var payload struct {
			Model     string         `json:"model"`
			Questions map[string]any `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Model != "d1.2" || len(payload.Questions) != 7 {
			t.Errorf("model = %q, questions = %d, want d1.2 with 7 questions", payload.Model, len(payload.Questions))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "d1-request-header")
		_, _ = w.Write([]byte(`{"id":"d1-request-body","model":"d1.2","answers":{"source_support":{"type":"score","score":4,"confidence":1},"contradiction_free":{"type":"score","score":4,"confidence":1},"coverage":{"type":"score","score":4,"confidence":1},"inference_control":{"type":"score","score":4,"confidence":1},"specificity":{"type":"score","score":4,"confidence":1},"has_unsupported_fact":{"type":"noul","noul":0},"has_contradiction":{"type":"noul","noul":0}},"usage":{"input_tokens":1000000,"output_tokens":0}}`))
	}))
	defer server.Close()
	catalog, err := LoadD1Catalog()
	if err != nil {
		t.Fatal(err)
	}
	client := NewD1ClientFromCatalog(catalog)
	if client.http.Timeout != 120*time.Second {
		t.Fatalf("D1 timeout = %s", client.http.Timeout)
	}
	client.baseURL = server.URL
	evaluation, err := client.EvaluateFacts(context.Background(), "liquid_test", "title", "body", []string{"fact"})
	if err != nil {
		t.Fatal(err)
	}
	if evaluation.RequestedModel != "d1.2" || evaluation.Model != "d1.2" || evaluation.ProviderRequestID != "d1-request-body" || evaluation.Usage.InputTokens != 1_000_000 || evaluation.Usage.EstimatedCostUSD != 0.02 || evaluation.Usage.PricingSource != "liquid_d1_official_2026_11_16" {
		t.Fatalf("evaluation=%#v", evaluation)
	}
}

func TestFaithfulnessInferenceControlPromptIsD1OnlyOnOutgoingPayload(t *testing.T) {
	type capturedRequest struct {
		path      string
		questions map[string]json.RawMessage
	}
	requests := make(chan capturedRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		requests <- capturedRequest{path: r.URL.Path, questions: payload.Questions}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"test","answers":{"facts_support":{"type":"score","score":4,"confidence":1},"contradiction_free":{"type":"score","score":4,"confidence":1},"coverage":{"type":"score","score":4,"confidence":1},"inference_control":{"type":"score","score":4,"confidence":1},"entity_numeric_accuracy":{"type":"score","score":4,"confidence":1},"has_unsupported_claim":{"type":"noul","noul":0},"has_contradiction":{"type":"noul","noul":0},"has_entity_numeric_mismatch":{"type":"noul","noul":0}},"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()
	catalog := JevCatalog{
		DefaultModel: "test",
		Models:       []JevModelConfig{{ID: "test", PricingSource: "test"}},
	}
	jev := NewJevClient(server.URL, server.Client(), catalog)
	d1 := NewD1ClientFromCatalog(catalog)
	d1.baseURL = server.URL

	for _, client := range []*JevClient{jev, d1} {
		if _, err := client.EvaluateFaithfulness(context.Background(), "key", "title", []string{"売上が減少した"}, "売上は落ち込んだ"); err != nil {
			t.Fatalf("%s evaluation: %v", client.providerName, err)
		}
	}
	captured := []capturedRequest{<-requests, <-requests}
	if captured[0].path != "/v1/systemone" || captured[1].path != "/decisions/v1/systemone" {
		t.Fatalf("captured request paths = %#v", captured)
	}
	wantJevQuestions := faithfulnessJevQuestions()
	if len(captured[0].questions) != len(wantJevQuestions) || len(captured[1].questions) != len(wantJevQuestions) {
		t.Fatal("Jev or D1 faithfulness request has a different set of questions")
	}
	for name, question := range wantJevQuestions {
		want, err := json.Marshal(question)
		if err != nil {
			t.Fatal(err)
		}
		if string(captured[0].questions[name]) != string(want) {
			t.Errorf("Jev question %s changed", name)
		}
		if name != "inference_control" && string(captured[1].questions[name]) != string(want) {
			t.Errorf("D1 question %s changed", name)
		}
	}
	var inference struct {
		Criteria []string `json:"criteria"`
	}
	if err := json.Unmarshal(captured[1].questions["inference_control"], &inference); err != nil {
		t.Fatal(err)
	}
	if len(inference.Criteria) != 5 ||
		!strings.Contains(inference.Criteria[1], "値上げが売上減少を招いた") ||
		!strings.Contains(inference.Criteria[1], "回復する可能性がある") ||
		!strings.Contains(inference.Criteria[3], "売上は落ち込んだ") {
		t.Fatalf("D1 inference_control rubric lacks examples at the expected scores: %v", inference.Criteria)
	}
}

func TestJevClientPreservesHTTPStatusAndRetryAfter(t *testing.T) {
	for _, retryAfter := range []string{"180", time.Now().Add(3 * time.Minute).UTC().Format(http.TimeFormat)} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", retryAfter)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		client := NewJevClient(server.URL, server.Client(), JevCatalog{DefaultModel: "test"})
		_, err := client.EvaluateFacts(context.Background(), "key", "title", "body", []string{"fact"})
		server.Close()
		var httpErr *JevHTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != 429 || httpErr.RetryAfter < 179*time.Second || httpErr.RetryAfter > 180*time.Second {
			t.Fatalf("error = %v, want HTTP 429 with 3 minute cooldown", err)
		}
	}
}

func TestEvaluateJevGateAcceptsOnlyAllThresholds(t *testing.T) {
	policy := JevGatePolicy{Version: "v1", AggregateThreshold: 0.90, MinimumDimensionScore: 0.80, MinimumConfidence: 0.50, ConfidenceScoreMargin: 0.10, CriticalDimensionScore: 0.90, SignalThresholds: map[string]float64{"has_unsupported_fact": 0.10, "has_contradiction": 0.05}}
	result := EvaluateJevGate(passingJevDimensions(), passingJevSignals(), []string{"source_support", "contradiction_free"}, policy)
	if result.Decision != JevDecisionAccepted || result.PolicyVersion != "v1" || result.EscalationReason != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestEvaluateJevGateReturnsStableEscalationReasons(t *testing.T) {
	policy := JevGatePolicy{Version: "v1", AggregateThreshold: 0.90, MinimumDimensionScore: 0.80, MinimumConfidence: 0.50, ConfidenceScoreMargin: 0.10, CriticalDimensionScore: 0.90}
	cases := []struct {
		name string
		edit func(map[string]JevDimension)
		want JevEscalationReason
	}{
		{"critical", func(v map[string]JevDimension) { d := v["source_support"]; d.Score = 0.89; v["source_support"] = d }, JevEscalationCriticalDimensionLow},
		{"confidence near boundary", func(v map[string]JevDimension) {
			d := v["coverage"]
			d.Score = 0.85
			d.Confidence = 0.49
			v["coverage"] = d
		}, JevEscalationLowConfidence},
		{"dimension", func(v map[string]JevDimension) { d := v["coverage"]; d.Score = 0.79; v["coverage"] = d }, JevEscalationLowDimensionScore},
		{"aggregate", func(v map[string]JevDimension) {
			for k, d := range v {
				if k == "source_support" || k == "contradiction_free" {
					d.Score = 0.90
				} else {
					d.Score = 0.86
				}
				v[k] = d
			}
		}, JevEscalationLowScore},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dims := passingJevDimensions()
			tc.edit(dims)
			got := EvaluateJevGate(dims, nil, []string{"source_support", "contradiction_free"}, policy)
			if got.Decision != JevDecisionEscalated || got.EscalationReason != tc.want {
				t.Fatalf("result = %#v, want reason %q", got, tc.want)
			}
		})
	}
}

func TestEvaluateJevGateDoesNotEscalateLowConfidenceForClearlyPassingScore(t *testing.T) {
	policy := JevGatePolicy{Version: "v4", AggregateThreshold: 0.75, MinimumDimensionScore: 0.75, MinimumConfidence: 0.50, ConfidenceScoreMargin: 0.10, CriticalDimensionScore: 0.75}
	dimensions := passingJevDimensions()
	dimension := dimensions["coverage"]
	dimension.Confidence = 0.20
	dimension.Score = 0.90
	dimensions["coverage"] = dimension

	got := EvaluateJevGate(dimensions, nil, []string{"source_support", "contradiction_free"}, policy)
	if got.Decision != JevDecisionAccepted {
		t.Fatalf("clearly passing score should not be rejected solely for low confidence: %#v", got)
	}
}

func TestEvaluateJevGateEscalatesCriticalSignalsWithStableReasons(t *testing.T) {
	policy := JevGatePolicy{Version: "v4", AggregateThreshold: 0.75, MinimumDimensionScore: 0.75, MinimumConfidence: 0.50, ConfidenceScoreMargin: 0.10, CriticalDimensionScore: 0.75, SignalThresholds: map[string]float64{"has_unsupported_fact": 0.10, "has_unsupported_claim": 0.10, "has_contradiction": 0.05, "has_entity_numeric_mismatch": 0.10}}
	cases := []struct {
		name   string
		signal string
		want   JevEscalationReason
	}{
		{"unsupported fact", "has_unsupported_fact", JevEscalationUnsupportedClaimRisk},
		{"unsupported claim", "has_unsupported_claim", JevEscalationUnsupportedClaimRisk},
		{"contradiction", "has_contradiction", JevEscalationContradictionRisk},
		{"entity or number mismatch", "has_entity_numeric_mismatch", JevEscalationEntityNumericMismatchRisk},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			signals := map[string]JevSignal{tc.signal: {Probability: policy.SignalThresholds[tc.signal]}}
			got := EvaluateJevGate(passingJevDimensions(), signals, []string{"source_support", "contradiction_free"}, policy)
			if got.Decision != JevDecisionEscalated || got.EscalationReason != tc.want {
				t.Fatalf("result = %#v, want reason %q", got, tc.want)
			}
		})
	}
}

func TestEvaluateJevGateUsesDeterministicCriticalSignalPriority(t *testing.T) {
	policy := JevGatePolicy{Version: "v4", AggregateThreshold: 0.75, MinimumDimensionScore: 0.75, MinimumConfidence: 0.50, ConfidenceScoreMargin: 0.10, CriticalDimensionScore: 0.75, SignalThresholds: map[string]float64{"has_unsupported_claim": 0.50, "has_contradiction": 0.50}}
	signals := map[string]JevSignal{"has_unsupported_claim": {Probability: 0.90}, "has_contradiction": {Probability: 0.90}}

	got := EvaluateJevGate(passingJevDimensions(), signals, []string{"source_support", "contradiction_free"}, policy)
	if got.EscalationReason != JevEscalationContradictionRisk {
		t.Fatalf("result = %#v, want deterministic contradiction priority", got)
	}
}

func TestJevClientSendsScoresAndUsesCurrentCatalogPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Fatalf("Authorization = %q", got)
		}
		var body struct {
			Model     string                     `json:"model"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "jev-1.14.0" || len(body.Questions) != 7 {
			t.Errorf("model = %q, questions = %d, want jev-1.14.0 with 7 questions", body.Model, len(body.Questions))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-1.14.0","answers":{"source_support":{"type":"score","score":3.8,"confidence":0.96,"legend":{"0":"bad","4":"good"},"probabilities":{"4":0.9}},"contradiction_free":{"type":"score","score":3.8,"confidence":0.96,"legend":{"0":"bad","4":"good"},"probabilities":{"4":0.9}},"coverage":{"type":"score","score":3.6,"confidence":0.95,"legend":{"0":"bad","4":"good"},"probabilities":{"4":0.9}},"inference_control":{"type":"score","score":3.6,"confidence":0.94,"legend":{"0":"bad","4":"good"},"probabilities":{"4":0.9}},"specificity":{"type":"score","score":3.6,"confidence":0.93,"legend":{"0":"bad","4":"good"},"probabilities":{"4":0.9}},"has_unsupported_fact":{"type":"noul","noul":0.03},"has_contradiction":{"type":"noul","noul":0.01}},"usage":{"input_tokens":1000000,"output_tokens":5}}`))
	}))
	defer server.Close()

	catalog, err := LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	client := NewJevClientFromCatalog(catalog)
	client.baseURL = server.URL
	got, err := client.EvaluateFacts(context.Background(), "secret", "title", "body", []string{"fact"})
	if err != nil {
		t.Fatal(err)
	}
	if got.RequestedModel != "jev-1.14.0" || got.Model != "jev-1.14.0" || got.Usage.EstimatedCostUSD != 0.042 || got.Usage.PricingSource != "typesafe_jev_1_14_2026_10_14" {
		t.Fatalf("result = %#v", got)
	}
	if got.Signals["has_unsupported_fact"].Probability != 0.03 || got.Signals["has_contradiction"].Probability != 0.01 {
		t.Fatalf("signals = %#v", got.Signals)
	}
}

func TestJevQuestionsUseDimensionSpecificRubricsAndNoulSignals(t *testing.T) {
	facts := factsJevQuestions()
	faithfulness := faithfulnessJevQuestions()
	if len(facts) != 7 || len(faithfulness) != 8 {
		t.Fatalf("question counts: facts=%d faithfulness=%d", len(facts), len(faithfulness))
	}

	sourceSupport := facts["source_support"].(map[string]any)
	coverage := facts["coverage"].(map[string]any)
	sourceCriteria := sourceSupport["criteria"].([]string)
	coverageCriteria := coverage["criteria"].([]string)
	if sourceCriteria[0] == coverageCriteria[0] || sourceCriteria[4] == coverageCriteria[4] {
		t.Fatalf("rubrics must describe each dimension independently: source=%#v coverage=%#v", sourceCriteria, coverageCriteria)
	}
	for _, name := range []string{"has_unsupported_fact", "has_contradiction"} {
		question := facts[name].(map[string]any)
		if question["type"] != "noul" || question["instructions"] == "" {
			t.Fatalf("%s question = %#v", name, question)
		}
	}
	for _, name := range []string{"has_unsupported_claim", "has_contradiction", "has_entity_numeric_mismatch"} {
		question := faithfulness[name].(map[string]any)
		if question["type"] != "noul" || question["instructions"] == "" {
			t.Fatalf("%s question = %#v", name, question)
		}
	}
}

func TestJevClientRejectsInvalidNoulProbability(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-20260915","answers":{"source_support":{"type":"score","score":4,"confidence":1},"contradiction_free":{"type":"score","score":4,"confidence":1},"coverage":{"type":"score","score":4,"confidence":1},"inference_control":{"type":"score","score":4,"confidence":1},"specificity":{"type":"score","score":4,"confidence":1},"has_unsupported_fact":{"type":"noul","noul":1.1},"has_contradiction":{"type":"noul","noul":0}},"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	catalog := JevCatalog{DefaultModel: "jev-latest", Models: []JevModelConfig{{ID: "jev-latest", MatchPrefix: []string{"jev-"}, InputPerMTokUSD: 0.042, PricingSource: "test"}}}
	client := NewJevClient(server.URL, server.Client(), catalog)
	_, err := client.EvaluateFacts(context.Background(), "secret", "title", "body", []string{"fact"})
	if err == nil || !strings.Contains(err.Error(), "invalid Jev noul answer has_unsupported_fact") {
		t.Fatalf("error = %v", err)
	}
}
