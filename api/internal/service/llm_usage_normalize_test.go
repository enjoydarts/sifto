package service

import "testing"

func TestOpenAICacheWritePricingAndLongContextBoundary(t *testing.T) {
	for _, tc := range []struct {
		model string
		input int
		want  float64
	}{
		{"gpt-6.3-astra", 272_000, 1.856},
		{"gpt-6.3-astra", 272_001, 3.512016},
		{"gpt-6.2-astra", 272_000, 1.856},
		{"gpt-6.2-astra", 272_001, 3.512016},
		{"gpt-6.2-sol", 272_000, 0.464},
		{"gpt-6.2-sol", 272_001, 0.878004},
		{"gpt-6-luna", 272_000, 0.0237},
		{"gpt-6-luna", 272_001, 0.0449002},
	} {
		t.Run(tc.model, func(t *testing.T) {
			got := NormalizeCatalogPricedUsage("summary", &LLMUsage{
				Provider: "openai", Model: tc.model, Calls: 1,
				InputTokens: tc.input, OutputTokens: 10_000,
				CacheReadInputTokens: 100_000, CacheCreationInputTokens: 20_000,
			})
			if got.EstimatedCostUSD != tc.want {
				t.Fatalf("input %d: cost = %.8f, want %.8f", tc.input, got.EstimatedCostUSD, tc.want)
			}
		})
	}
}

func TestKimiK31ProCacheWritesAreNotChargedTwice(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  float64
	}{
		{"kimi-k3.1-pro", 11.55},
		{"kimi-k3.1-pro-highspeed", 23.05},
	} {
		t.Run(tc.model, func(t *testing.T) {
			got := NormalizeCatalogPricedUsage("summary", &LLMUsage{
				Provider: "moonshot", Model: tc.model,
				InputTokens: 1_000_000, OutputTokens: 1_000_000,
				CacheReadInputTokens: 250_000, CacheCreationInputTokens: 500_000,
			})
			if got.EstimatedCostUSD != tc.want {
				t.Fatalf("cost = %.8f, want %.8f", got.EstimatedCostUSD, tc.want)
			}
		})
	}
}

func TestMiniMaxCurrentCatalogPricing(t *testing.T) {
	for _, tc := range []struct {
		model                 string
		input, output, cached int
		want                  float64
	}{
		{"MiniMax-M3.1-Flash", 1_000_000, 100_000, 100_000, 0.1965},
		{"minimax::MiniMax-M3.1-Flash", 1_000_000, 100_000, 100_000, 0.1965},
		{"MiniMax-M3", 512_000, 1_000, 1_000, 0.15456},
		{"MiniMax-M3", 512_001, 1_000, 1_000, 0.3091206},
	} {
		t.Run(tc.model, func(t *testing.T) {
			got := NormalizeCatalogPricedUsage("summary", &LLMUsage{
				Model: tc.model, InputTokens: tc.input, OutputTokens: tc.output, CacheReadInputTokens: tc.cached,
			})
			if got.Provider != "minimax" || got.EstimatedCostUSD != tc.want {
				t.Fatalf("provider/cost = %s/%.8f, want minimax/%.8f", got.Provider, got.EstimatedCostUSD, tc.want)
			}
		})
	}
}

func float64Ptr(v float64) *float64 { return &v }

func TestNormalizeCatalogPricedUsagePrefersOpenRouterAliasedPricing(t *testing.T) {
	original := cloneDynamicChatModelsForTest()
	SetDynamicChatModels([]LLMModelCatalog{
		{
			ID:       OpenRouterAliasModelID("openai/gpt-oss-120b"),
			Provider: "openrouter",
			Pricing: &LLMModelPricing{
				PricingSource:       "openrouter_snapshot",
				InputPerMTokUSD:     2.0,
				OutputPerMTokUSD:    4.0,
				CacheReadPerMTokUSD: 1.0,
			},
		},
	})
	defer restoreDynamicChatModelsForTest(original)

	usage := &LLMUsage{
		Provider:             "openrouter",
		Model:                OpenRouterAliasModelID("openai/gpt-oss-120b"),
		PricingModelFamily:   "openai/gpt-oss-120b",
		PricingSource:        "worker_estimate",
		InputTokens:          1_000_000,
		OutputTokens:         500_000,
		CacheReadInputTokens: 100_000,
	}

	got := NormalizeCatalogPricedUsage("summary", usage)
	if got == nil {
		t.Fatal("NormalizeCatalogPricedUsage returned nil")
	}
	if got.Provider != "openrouter" {
		t.Fatalf("provider = %q, want openrouter", got.Provider)
	}
	if got.Model != OpenRouterAliasModelID("openai/gpt-oss-120b") {
		t.Fatalf("model = %q", got.Model)
	}
	if got.PricingModelFamily != OpenRouterAliasModelID("openai/gpt-oss-120b") {
		t.Fatalf("pricing_model_family = %q", got.PricingModelFamily)
	}
	if got.PricingSource != "openrouter_snapshot" {
		t.Fatalf("pricing_source = %q, want openrouter_snapshot", got.PricingSource)
	}
	want := 3.9
	if got.EstimatedCostUSD != want {
		t.Fatalf("estimated_cost_usd = %.4f, want %.4f", got.EstimatedCostUSD, want)
	}
}

func TestNormalizeCatalogPricedUsagePrefersResolvedModelForOpenRouterAuto(t *testing.T) {
	original := cloneDynamicChatModelsForTest()
	SetDynamicChatModels([]LLMModelCatalog{
		{
			ID:       OpenRouterAliasModelID("openai/gpt-oss-120b"),
			Provider: "openrouter",
			Pricing: &LLMModelPricing{
				PricingSource:       "openrouter_snapshot",
				InputPerMTokUSD:     2.0,
				OutputPerMTokUSD:    4.0,
				CacheReadPerMTokUSD: 1.0,
			},
		},
	})
	defer restoreDynamicChatModelsForTest(original)

	usage := &LLMUsage{
		Provider:             "openrouter",
		Model:                OpenRouterAliasModelID("auto"),
		RequestedModel:       OpenRouterAliasModelID("auto"),
		ResolvedModel:        "openai/gpt-oss-120b",
		PricingModelFamily:   "openai/gpt-oss-120b",
		PricingSource:        "worker_estimate",
		InputTokens:          1_000_000,
		OutputTokens:         500_000,
		CacheReadInputTokens: 100_000,
	}

	got := NormalizeCatalogPricedUsage("summary", usage)
	if got == nil {
		t.Fatal("NormalizeCatalogPricedUsage returned nil")
	}
	if got.Model != OpenRouterAliasModelID("auto") {
		t.Fatalf("model = %q", got.Model)
	}
	if got.PricingModelFamily != OpenRouterAliasModelID("openai/gpt-oss-120b") {
		t.Fatalf("pricing_model_family = %q", got.PricingModelFamily)
	}
	if got.PricingSource != "openrouter_snapshot" {
		t.Fatalf("pricing_source = %q, want openrouter_snapshot", got.PricingSource)
	}
	want := 3.9
	if got.EstimatedCostUSD != want {
		t.Fatalf("estimated_cost_usd = %.4f, want %.4f", got.EstimatedCostUSD, want)
	}
}

func TestNormalizeCatalogPricedUsageFallsBackToRequestedModelWhenResolvedModelMissing(t *testing.T) {
	original := cloneDynamicChatModelsForTest()
	SetDynamicChatModels([]LLMModelCatalog{
		{
			ID:       OpenRouterAliasModelID("qwen/qwen3.5-flash-02-23"),
			Provider: "openrouter",
			Pricing: &LLMModelPricing{
				PricingSource:    "openrouter_snapshot",
				InputPerMTokUSD:  1.5,
				OutputPerMTokUSD: 3.0,
			},
		},
	})
	defer restoreDynamicChatModelsForTest(original)

	usage := &LLMUsage{
		Provider:       "openrouter",
		Model:          OpenRouterAliasModelID("qwen/qwen3.5-flash-02-23"),
		RequestedModel: OpenRouterAliasModelID("qwen/qwen3.5-flash-02-23"),
		ResolvedModel:  "qwen/qwen3.5-flash-20260224",
		PricingSource:  "worker_estimate",
		InputTokens:    1_000_000,
		OutputTokens:   500_000,
	}

	got := NormalizeCatalogPricedUsage("summary", usage)
	if got == nil {
		t.Fatal("NormalizeCatalogPricedUsage returned nil")
	}
	if got.PricingModelFamily != OpenRouterAliasModelID("qwen/qwen3.5-flash-02-23") {
		t.Fatalf("pricing_model_family = %q", got.PricingModelFamily)
	}
	if got.PricingSource != "openrouter_snapshot" {
		t.Fatalf("pricing_source = %q, want openrouter_snapshot", got.PricingSource)
	}
	want := 3.0
	if got.EstimatedCostUSD != want {
		t.Fatalf("estimated_cost_usd = %.4f, want %.4f", got.EstimatedCostUSD, want)
	}
}

func TestNormalizeCatalogPricedUsageKeepsOpenRouterBilledCostWhenPresent(t *testing.T) {
	usage := &LLMUsage{
		Provider:             "openrouter",
		Model:                OpenRouterAliasModelID("auto"),
		RequestedModel:       OpenRouterAliasModelID("auto"),
		ResolvedModel:        "anthropic/claude-4.6-opus-20260205",
		PricingSource:        "worker_estimate",
		EstimatedCostUSD:     0.1234,
		OpenRouterCostUSD:    float64Ptr(0.1234),
		InputTokens:          1_000_000,
		OutputTokens:         500_000,
		CacheReadInputTokens: 100_000,
	}

	got := NormalizeCatalogPricedUsage("summary", usage)
	if got == nil {
		t.Fatal("NormalizeCatalogPricedUsage returned nil")
	}
	if got.EstimatedCostUSD != 0.1234 {
		t.Fatalf("estimated_cost_usd = %.4f, want 0.1234", got.EstimatedCostUSD)
	}
	if got.PricingSource != "openrouter_billed" {
		t.Fatalf("pricing_source = %q, want openrouter_billed", got.PricingSource)
	}
}

func TestNormalizeCatalogPricedUsageNormalizesDatedAnthropicResolvedModel(t *testing.T) {
	original := cloneDynamicChatModelsForTest()
	SetDynamicChatModels([]LLMModelCatalog{
		{
			ID:       OpenRouterAliasModelID("anthropic/claude-opus-4.6"),
			Provider: "openrouter",
			Pricing: &LLMModelPricing{
				PricingSource:    "openrouter_snapshot",
				InputPerMTokUSD:  5.0,
				OutputPerMTokUSD: 25.0,
			},
		},
	})
	defer restoreDynamicChatModelsForTest(original)

	usage := &LLMUsage{
		Provider:       "openrouter",
		Model:          OpenRouterAliasModelID("auto"),
		RequestedModel: OpenRouterAliasModelID("auto"),
		ResolvedModel:  "anthropic/claude-4.6-opus-20260205",
		PricingSource:  "worker_estimate",
		InputTokens:    1_000_000,
		OutputTokens:   500_000,
	}

	got := NormalizeCatalogPricedUsage("summary", usage)
	if got == nil {
		t.Fatal("NormalizeCatalogPricedUsage returned nil")
	}
	if got.PricingModelFamily != OpenRouterAliasModelID("anthropic/claude-opus-4.6") {
		t.Fatalf("pricing_model_family = %q", got.PricingModelFamily)
	}
	if got.EstimatedCostUSD != 17.5 {
		t.Fatalf("estimated_cost_usd = %.4f, want 17.5", got.EstimatedCostUSD)
	}
}

func TestNormalizeCatalogPricedUsageUsesDeepInfraDynamicPricing(t *testing.T) {
	original := cloneDynamicChatModelsForTest()
	modelID := DeepInfraAliasModelID("meta-llama/Meta-Llama-3.3-70B-Instruct-Turbo")
	SetDynamicChatModelsForProvider("deepinfra", []LLMModelCatalog{
		{
			ID:       modelID,
			Provider: "deepinfra",
			Pricing: &LLMModelPricing{
				PricingSource:    "deepinfra_snapshot",
				InputPerMTokUSD:  0.23,
				OutputPerMTokUSD: 0.40,
			},
		},
	})
	defer restoreDynamicChatModelsForTest(original)

	usage := &LLMUsage{
		Provider:       "deepinfra",
		Model:          modelID,
		RequestedModel: modelID,
		ResolvedModel:  "meta-llama/Meta-Llama-3.3-70B-Instruct-Turbo",
		PricingSource:  "deepinfra_snapshot",
		InputTokens:    1_000_000,
		OutputTokens:   500_000,
	}

	got := NormalizeCatalogPricedUsage("audio_briefing_script", usage)
	if got == nil {
		t.Fatal("NormalizeCatalogPricedUsage returned nil")
	}
	if got.PricingModelFamily != modelID {
		t.Fatalf("pricing_model_family = %q, want %q", got.PricingModelFamily, modelID)
	}
	if got.PricingSource != "deepinfra_snapshot" {
		t.Fatalf("pricing_source = %q, want deepinfra_snapshot", got.PricingSource)
	}
	if got.EstimatedCostUSD != 0.43 {
		t.Fatalf("estimated_cost_usd = %.4f, want 0.4300", got.EstimatedCostUSD)
	}
}

func cloneDynamicChatModelsForTest() map[string][]LLMModelCatalog {
	out := make(map[string][]LLMModelCatalog, len(dynamicChatModels))
	for provider, models := range dynamicChatModels {
		out[provider] = append([]LLMModelCatalog{}, models...)
	}
	return out
}

func restoreDynamicChatModelsForTest(snapshot map[string][]LLMModelCatalog) {
	dynamicCatalogMu.Lock()
	defer dynamicCatalogMu.Unlock()
	dynamicChatModels = make(map[string][]LLMModelCatalog, len(snapshot))
	for provider, models := range snapshot {
		dynamicChatModels[provider] = append([]LLMModelCatalog{}, models...)
	}
}
