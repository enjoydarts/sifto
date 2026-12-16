package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const otariModelsURL = "https://api.otari.ai/api/v1/models"

type OtariCatalogService struct {
	http      *http.Client
	modelsURL string
}

func NewOtariCatalogService() *OtariCatalogService {
	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &OtariCatalogService{http: client, modelsURL: otariModelsURL}
}

type OtariModel struct {
	ID              string
	Name            string
	Description     string
	ContextLength   *int
	PromptUSD       *float64
	CompletionUSD   *float64
	CacheReadUSD    *float64
	CacheWriteUSD   *float64
	SupportedParams []string
}

func OtariAliasModelID(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || strings.HasPrefix(model, "otari::") {
		return model
	}
	return "otari::" + model
}

func OtariModelsToCatalogModels(models []OtariModel) []LLMModelCatalog {
	out := make([]LLMModelCatalog, 0, len(models))
	for _, model := range models {
		var pricing *LLMModelPricing
		if model.PromptUSD != nil && model.CompletionUSD != nil {
			pricing = &LLMModelPricing{
				PricingSource:    "otari_models_api",
				InputPerMTokUSD:  *model.PromptUSD,
				OutputPerMTokUSD: *model.CompletionUSD,
			}
			if model.CacheReadUSD != nil {
				pricing.CacheReadPerMTokUSD = *model.CacheReadUSD
			}
			if model.CacheWriteUSD != nil {
				pricing.CacheWritePerMTokUSD = *model.CacheWriteUSD
			}
		}
		structured := supportsAnyParam(model.SupportedParams, "response_format", "structured_outputs")
		out = append(out, LLMModelCatalog{
			ID:                OtariAliasModelID(model.ID),
			Provider:          "otari",
			AvailablePurposes: []string{"facts", "summary", "digest_cluster_draft", "digest", "ask", "source_suggestion"},
			Comment:           model.Description,
			Pricing:           pricing,
			Capabilities: &LLMModelCapabilities{
				SupportsStructuredOutput:  structured,
				SupportsReasoning:         supportsAnyParam(model.SupportedParams, "reasoning", "reasoning_effort"),
				SupportsToolCalling:       supportsAnyParam(model.SupportedParams, "tools"),
				SupportsCacheReadPricing:  model.CacheReadUSD != nil,
				SupportsCacheWritePricing: model.CacheWriteUSD != nil,
			},
		})
	}
	return out
}

type otariModelResponse struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	Description         string         `json:"description"`
	ContextWindow       *int           `json:"context_window"`
	ContextLength       *int           `json:"context_length"`
	Pricing             map[string]any `json:"pricing"`
	PricingSource       string         `json:"pricing_source"`
	SupportedParameters []string       `json:"supported_parameters"`
	Type                string         `json:"type"`
	PrivateOnly         bool           `json:"private_only"`
}

func (s *OtariCatalogService) FetchModels(ctx context.Context, apiKey string) ([]OtariModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.modelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("otari models API returned status %d", resp.StatusCode)
	}
	var payload struct {
		Data []otariModelResponse `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("invalid Otari models response: %w", err)
	}
	if payload.Data == nil {
		return nil, fmt.Errorf("otari models response did not contain a model list")
	}
	models := make([]OtariModel, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		if id == "" || item.PrivateOnly || (kind != "" && kind != "chat" && kind != "language" && kind != "text") {
			continue
		}
		model := OtariModel{
			ID:              id,
			Name:            item.Name,
			Description:     item.Description,
			ContextLength:   item.ContextWindow,
			SupportedParams: item.SupportedParameters,
		}
		if model.ContextLength == nil {
			model.ContextLength = item.ContextLength
		}
		unit, _ := item.Pricing["unit"].(string)
		if (unit == "" || unit == "token" || unit == "per_token") && item.PricingSource != "none" && item.PricingSource != "dynamic" {
			model.PromptUSD = otariTokenPrice(item.Pricing, "input_price_per_million", "prompt")
			model.CompletionUSD = otariTokenPrice(item.Pricing, "output_price_per_million", "completion")
			model.CacheReadUSD = otariTokenPrice(item.Pricing, "cache_read_price_per_million", "input_cache_read")
			model.CacheWriteUSD = otariTokenPrice(item.Pricing, "cache_write_price_per_million", "input_cache_write")
		}
		models = append(models, model)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

func otariTokenPrice(pricing map[string]any, currentKey, compatibleKey string) *float64 {
	raw, exists := pricing[currentKey]
	multiplier := 1.0
	if !exists {
		raw = pricing[compatibleKey]
		multiplier = 1_000_000
	}
	var rate float64
	switch value := raw.(type) {
	case float64:
		rate = value
	case string:
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return nil
		}
		rate = parsed
	default:
		return nil
	}
	rate *= multiplier
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
		return nil
	}
	return &rate
}
