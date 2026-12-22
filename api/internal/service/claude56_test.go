package service

import "testing"

func TestClaude56CatalogAndUsagePricing(t *testing.T) {
	for _, tc := range []struct {
		model                          string
		input, output, written, cached float64
		cost                           float64
	}{
		{"claude-opus-5-6", 4, 20, 5, 0.20, 0.02306},
		{"claude-sonnet-5-6", 2, 10, 2.5, 0.10, 0.01153},
	} {
		t.Run(tc.model, func(t *testing.T) {
			entry := CatalogModelByID(tc.model)
			if entry == nil || entry.Pricing == nil {
				t.Fatalf("missing catalog entry for %s", tc.model)
			}
			if entry.Provider != "anthropic" || CatalogProviderForModel(tc.model) != "anthropic" {
				t.Fatalf("incorrect native provider: %+v", entry)
			}
			for _, purpose := range []string{"facts", "summary", "digest_cluster_draft", "digest", "ask", "source_suggestion"} {
				if !CatalogModelSupportsPurpose(tc.model, purpose) {
					t.Errorf("%s must be available for %s", tc.model, purpose)
				}
			}
			if !CatalogModelSupportsCapability(tc.model, "structured_output") || !CatalogModelSupportsCapability(tc.model, "reasoning") || CatalogModelSupportsCapability(tc.model, "strict_json_schema") {
				t.Fatalf("incorrect structured output capabilities: %+v", entry.Capabilities)
			}
			pricing := entry.Pricing
			if pricing.InputPerMTokUSD != tc.input || pricing.OutputPerMTokUSD != tc.output || pricing.CacheWritePerMTokUSD != tc.written || pricing.CacheReadPerMTokUSD != tc.cached || pricing.LongContext != nil {
				t.Fatalf("incorrect price: %+v", pricing)
			}
			usage := NormalizeCatalogPricedUsage("facts", &LLMUsage{
				Provider: "anthropic", Model: tc.model, InputTokens: 500, OutputTokens: 1000,
				CacheCreationInputTokens: 200, CacheReadInputTokens: 300,
			})
			if usage.EstimatedCostUSD != tc.cost || usage.PricingSource != "anthropic_docs_2026_12" || usage.PricingModelFamily != tc.model {
				t.Fatalf("incorrect normalized usage: %+v", usage)
			}
			if alias := CatalogModelByID(tc.model + "-latest"); alias == nil || alias.ID != tc.model {
				t.Fatalf("catalog compatibility lookup failed: %+v", alias)
			}
		})
	}
}

func TestClaude56GatewayProviderAliasesRemainDistinct(t *testing.T) {
	for model, provider := range map[string]string{
		"openrouter::anthropic/claude-opus-5.6": "openrouter",
		"otari::anthropic/claude-sonnet-5.6":    "otari",
	} {
		if got := CatalogProviderForModel(model); got != provider {
			t.Errorf("provider for %s = %s, want %s", model, got, provider)
		}
	}
}
