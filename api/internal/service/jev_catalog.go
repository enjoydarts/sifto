package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type JevCatalog struct {
	SchemaVersion int              `json:"schema_version"`
	DefaultModel  string           `json:"default_model"`
	Models        []JevModelConfig `json:"models"`
	GatePolicy    JevGatePolicy    `json:"gate_policy"`
}

type JevModelConfig struct {
	ID               string        `json:"id"`
	MatchExact       []string      `json:"match_exact"`
	MatchPrefix      []string      `json:"match_prefix"`
	PricingSource    string        `json:"pricing_source"`
	InputPerMTokUSD  float64       `json:"input_per_mtok_usd"`
	OutputPerMTokUSD float64       `json:"output_per_mtok_usd"`
	Promotion        *JevPromotion `json:"promotional_pricing,omitempty"`
}

type JevPromotion struct {
	PricingSource    string  `json:"source"`
	InputPerMTokUSD  float64 `json:"input_per_mtok_usd"`
	OutputPerMTokUSD float64 `json:"output_per_mtok_usd"`
	StartsAt         string  `json:"starts_at,omitempty"`
	EndsAt           string  `json:"ends_at"`
}

func LoadJevCatalog() (JevCatalog, error) {
	return loadDecisionCatalog(jevCatalogPath())
}

func LoadD1Catalog() (JevCatalog, error) {
	return loadDecisionCatalog(d1CatalogPath())
}

func d1CatalogPath() string {
	if value := strings.TrimSpace(os.Getenv("D1_CATALOG_PATH")); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv("LLM_CATALOG_PATH")); value != "" {
		return filepath.Join(filepath.Dir(value), "d1_catalog.json")
	}
	candidates := []string{
		"/shared/d1_catalog.json",
		filepath.Join("shared", "d1_catalog.json"),
		filepath.Join("..", "shared", "d1_catalog.json"),
		filepath.Join("..", "..", "shared", "d1_catalog.json"),
		filepath.Join("..", "..", "..", "shared", "d1_catalog.json"),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return candidates[0]
}

func loadDecisionCatalog(path string) (JevCatalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return JevCatalog{}, fmt.Errorf("read decision catalog %s: %w", path, err)
	}
	var catalog JevCatalog
	if err := json.Unmarshal(data, &catalog); err != nil {
		return JevCatalog{}, fmt.Errorf("decode decision catalog %s: %w", path, err)
	}
	if strings.TrimSpace(catalog.DefaultModel) == "" || len(catalog.Models) == 0 || strings.TrimSpace(catalog.GatePolicy.Version) == "" {
		return JevCatalog{}, fmt.Errorf("invalid decision catalog %s", path)
	}
	return catalog, nil
}

func jevCatalogPath() string {
	if value := strings.TrimSpace(os.Getenv("JEV_CATALOG_PATH")); value != "" {
		return value
	}
	if value := strings.TrimSpace(os.Getenv("LLM_CATALOG_PATH")); value != "" {
		return filepath.Join(filepath.Dir(value), "jev_catalog.json")
	}
	candidates := []string{
		"/shared/jev_catalog.json",
		filepath.Join("shared", "jev_catalog.json"),
		filepath.Join("..", "shared", "jev_catalog.json"),
		filepath.Join("..", "..", "shared", "jev_catalog.json"),
		filepath.Join("..", "..", "..", "shared", "jev_catalog.json"),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return candidates[0]
}

func (c JevCatalog) ResolvePricing(responseModel, requestedModel string) (JevModelConfig, bool) {
	return c.ResolvePricingAt(responseModel, requestedModel, time.Now())
}

func (c JevCatalog) ResolvePricingAt(responseModel, requestedModel string, at time.Time) (JevModelConfig, bool) {
	for _, value := range []string{responseModel, requestedModel} {
		value = strings.TrimSpace(value)
		for _, model := range c.Models {
			if value == model.ID || containsJevModel(model.MatchExact, value) {
				return model.pricingAt(at), true
			}
		}
	}
	responseModel = strings.TrimSpace(responseModel)
	for _, model := range c.Models {
		for _, prefix := range model.MatchPrefix {
			if prefix != "" && strings.HasPrefix(responseModel, prefix) {
				return model.pricingAt(at), true
			}
		}
	}
	for _, model := range c.Models {
		if model.ID == c.DefaultModel || containsJevModel(model.MatchExact, c.DefaultModel) {
			return model.pricingAt(at), true
		}
	}
	return JevModelConfig{}, false
}

func (m JevModelConfig) pricingAt(at time.Time) JevModelConfig {
	if m.Promotion == nil {
		return m
	}
	p := m.Promotion
	end, err := time.Parse(time.RFC3339, p.EndsAt)
	if err != nil || !at.Before(end) {
		return m
	}
	if p.StartsAt != "" {
		start, err := time.Parse(time.RFC3339, p.StartsAt)
		if err != nil || at.Before(start) {
			return m
		}
	}
	m.PricingSource, m.InputPerMTokUSD, m.OutputPerMTokUSD = p.PricingSource, p.InputPerMTokUSD, p.OutputPerMTokUSD
	return m
}

func containsJevModel(values []string, target string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == target {
			return true
		}
	}
	return false
}
