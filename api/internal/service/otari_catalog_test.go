package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOtariCatalogFetchModelsNormalizesTokenPrices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/models" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer user-key" {
			t.Errorf("authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"vendor/model","name":"Model","type":"chat","context_window":32000,"pricing":{"input_price_per_million":2,"output_price_per_million":6,"cache_read_price_per_million":1,"cache_write_price_per_million":3,"unit":"token"},"pricing_source":"configured","supported_parameters":["response_format","tools"]},
			{"id":"vendor/audio","type":"speech"},
			{"id":"vendor/private","type":"chat","private_only":true},
			{"id":"vendor/per-request","type":"chat","pricing":{"input_price_per_million":12000,"output_price_per_million":0,"unit":"request"}},
			{"id":"vendor/unknown","pricing":null,"pricing_source":"dynamic"}
		]}`))
	}))
	defer server.Close()
	svc := NewOtariCatalogService()
	svc.modelsURL = server.URL + "/api/v1/models"
	svc.http = server.Client()
	models, err := svc.FetchModels(context.Background(), "user-key")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("models len = %d", len(models))
	}
	model := models[0]
	if model.ID != "vendor/model" || model.PromptUSD == nil || *model.PromptUSD != 2 || model.CompletionUSD == nil || *model.CompletionUSD != 6 {
		t.Fatalf("model = %+v", model)
	}
	if model.ContextLength == nil || *model.ContextLength != 32000 || model.CacheReadUSD == nil || *model.CacheReadUSD != 1 {
		t.Fatalf("model context or cache pricing incorrect: %+v", model)
	}
	if models[1].PromptUSD != nil || models[2].PromptUSD != nil {
		t.Fatal("non-token and unknown prices must remain unknown")
	}
	catalog := OtariModelsToCatalogModels(models)
	if catalog[0].ID != "otari::vendor/model" || catalog[0].Provider != "otari" {
		t.Fatalf("catalog = %+v", catalog[0])
	}
	if catalog[0].Pricing == nil || catalog[0].Pricing.InputPerMTokUSD != 2 || catalog[0].Pricing.OutputPerMTokUSD != 6 || catalog[0].Pricing.CacheReadPerMTokUSD != 1 {
		t.Fatalf("pricing = %+v", catalog[0].Pricing)
	}
	if !catalog[0].Capabilities.SupportsStructuredOutput || !catalog[0].Capabilities.SupportsToolCalling {
		t.Fatalf("capabilities = %+v", catalog[0].Capabilities)
	}
	if catalog[1].Pricing != nil {
		t.Fatalf("missing token rates must remain unknown, got %+v", catalog[1].Pricing)
	}
}

func TestParseOtariPriceRejectsMalformedValues(t *testing.T) {
	for _, value := range []any{"0.1junk", -1.0, "NaN", map[string]any{"price": 1}} {
		if got := otariTokenPrice(map[string]any{"per_million": value}, "per_million", "per_token"); got != nil {
			t.Errorf("parseOtariPrice(%v) = %v, want nil", value, *got)
		}
	}
}

func TestOtariCompatiblePriceConvertsPerToken(t *testing.T) {
	rate := otariTokenPrice(map[string]any{"prompt": "0.000004"}, "input_price_per_million", "prompt")
	if rate == nil || *rate != 4 {
		t.Fatalf("unexpected normalized token price: %v", rate)
	}
}
