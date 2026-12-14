package handler

import (
	"context"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
)

type llmObservedTokens struct {
	Calls                      int64    `json:"calls"`
	TokenCountedCalls          int64    `json:"token_counted_calls"`
	NormalizedCalls            int64    `json:"normalized_calls"`
	RecordedInput              *int64   `json:"recorded_input_tokens"`
	Input                      *int64   `json:"input_tokens"`
	UncachedInput              *int64   `json:"uncached_input_tokens"`
	CacheRead                  *int64   `json:"cache_read_input_tokens"`
	CacheWrite                 *int64   `json:"cache_write_input_tokens"`
	Output                     *int64   `json:"output_tokens"`
	Reasoning                  *int64   `json:"reasoning_tokens"`
	Total                      *int64   `json:"total_tokens"`
	CacheHitRate               *float64 `json:"token_cache_hit_rate"`
	MeanTokensPerCountedCall   *float64 `json:"mean_tokens_per_counted_call"`
	MeanTokensPerLinkedArticle *float64 `json:"mean_tokens_per_linked_article"`
}

type llmTokenUsageRow struct {
	Bucket string `json:"bucket"`
	llmSpendDimensions
	PricingSource string            `json:"pricing_source"`
	Tokens        llmObservedTokens `json:"tokens"`
}

type llmTokenUsageResult struct {
	llmSpendMetadata
	Period      llmSpendPeriod       `json:"period"`
	Granularity string               `json:"granularity"`
	Totals      llmObservedTokens    `json:"totals"`
	Rows        []llmTokenUsageRow   `json:"rows"`
	Coverage    llmAnalyticsCoverage `json:"coverage"`
	Rules       []string             `json:"normalization_rules"`
}

func (a llmAnalytics) tokenUsage(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmTokenUsageResult, error) {
	granularity := input.Granularity
	if granularity == "" {
		granularity = "total"
	}
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, granularity, input.llmSpendFilters)
	if err != nil {
		return llmTokenUsageResult{}, err
	}
	rows, err := a.usage.QueryMCPUsage(ctx, userID, query)
	if err != nil {
		return llmTokenUsageResult{}, llmSpendQueryError(err)
	}
	overview, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return llmTokenUsageResult{}, err
	}
	result := llmTokenUsageResult{
		llmSpendMetadata: newLLMSpendMetadata(now, query), Period: period, Granularity: granularity,
		Totals: observedTokens(overview.Totals), Coverage: analyticsCoverage(overview), Rows: make([]llmTokenUsageRow, 0, len(rows)),
		Rules: []string{"Anthropic input excludes separate cache reads and writes. For compatible input counters, cached tokens are already included when documented by Sifto's provider adapter.", "The total is normalized prompt plus output. Separate reasoning breakdown is unavailable and is never added to output.", "Zero-only legacy usage rows do not establish token measurement.", "Per-article averages use only usage logs with a linked article, and are available only for article-only groups where every log is linked."},
	}
	for _, row := range rows {
		result.Rows = append(result.Rows, llmTokenUsageRow{Bucket: row.Bucket, llmSpendDimensions: dimensionsForLLMSpendRow(row), PricingSource: row.PricingSource, Tokens: observedTokens(row)})
	}
	return result, nil
}

func observedTokens(row repository.MCPUsageRow) llmObservedTokens {
	result := llmObservedTokens{Calls: row.Calls, TokenCountedCalls: row.TokenCountedCalls, NormalizedCalls: row.NormalizedTokenCalls}
	if row.TokenCountedCalls == 0 {
		return result
	}
	result.RecordedInput, result.Output = &row.InputTokens, &row.OutputTokens
	result.CacheRead, result.CacheWrite = &row.CacheReadInputTokens, &row.CacheCreationInputTokens
	if row.NormalizedTokenCalls != row.TokenCountedCalls {
		return result
	}
	result.Input, result.UncachedInput = &row.PromptTokens, &row.UncachedInputTokens
	total := row.PromptTokens + row.OutputTokens
	result.Total = &total
	result.CacheHitRate = ratio(float64(row.CacheReadInputTokens), float64(row.PromptTokens))
	result.MeanTokensPerCountedCall = ratio(float64(total), float64(row.NormalizedTokenCalls))
	if row.ItemLinkedCalls == row.Calls {
		result.MeanTokensPerLinkedArticle = ratio(float64(total), float64(row.ItemCount))
	}
	return result
}

type llmCostSimulationInput struct {
	llmSpendDetailInput
	TargetModel    string `json:"target_model" jsonschema:"Exact model ID in the Sifto catalog."`
	TargetProvider string `json:"target_provider,omitempty" jsonschema:"Optional provider that must match the catalog model."`
}

type llmUsageTokenTierReader interface {
	QueryMCPUsageTokenTiers(context.Context, string, repository.MCPUsageQuery, int64) (repository.MCPUsageTokenTiers, error)
}

type llmCostSimulationResult struct {
	llmSpendMetadata
	Period            llmSpendPeriod        `json:"period"`
	TargetModel       string                `json:"target_model"`
	TargetProvider    string                `json:"target_provider"`
	CurrentLoggedUSD  float64               `json:"current_logged_usd"`
	SimulatedUSD      *float64              `json:"simulated_usd"`
	SimulatedNanoUSD  *int64                `json:"simulated_nano_usd"`
	DeltaUSD          *float64              `json:"delta_usd"`
	ChangeRate        *float64              `json:"change_rate"`
	CostPerItemUSD    *float64              `json:"simulated_cost_per_linked_article_usd"`
	MonthlyRunRateUSD *float64              `json:"simulated_30_day_run_rate_usd"`
	Usage             llmObservedTokens     `json:"observed_tokens"`
	Pricing           *llmSimulationPricing `json:"catalog_pricing"`
	PricingReadAt     time.Time             `json:"catalog_read_at"`
	Coverage          llmAnalyticsCoverage  `json:"coverage"`
	Limitations       []string              `json:"limitations"`
}

type llmSimulationPricing struct {
	Source                  string                         `json:"source"`
	InputUSDPerMillion      float64                        `json:"input_usd_per_million"`
	OutputUSDPerMillion     float64                        `json:"output_usd_per_million"`
	CacheReadUSDPerMillion  float64                        `json:"cache_read_usd_per_million"`
	CacheWriteUSDPerMillion float64                        `json:"cache_write_usd_per_million"`
	LongContext             *service.LLMLongContextPricing `json:"long_context"`
	EffectiveAt             *time.Time                     `json:"effective_at"`
}

func simulationPricing(pricing *service.LLMModelPricing, now time.Time) *llmSimulationPricing {
	result := &llmSimulationPricing{
		Source: pricing.PricingSource, InputUSDPerMillion: pricing.InputPerMTokUSD, OutputUSDPerMillion: pricing.OutputPerMTokUSD,
		CacheReadUSDPerMillion: pricing.CacheReadPerMTokUSD, CacheWriteUSDPerMillion: pricing.CacheWritePerMTokUSD, LongContext: pricing.LongContext,
	}
	for _, rate := range pricing.Scheduled {
		if rate.Pricing != nil && !rate.EffectiveAt.IsZero() && !rate.EffectiveAt.After(now) && (result.EffectiveAt == nil || rate.EffectiveAt.After(*result.EffectiveAt)) {
			result.EffectiveAt = &rate.EffectiveAt
		}
	}
	return result
}

func (a llmAnalytics) simulateCost(ctx context.Context, userID string, now time.Time, input llmCostSimulationInput) (llmCostSimulationResult, error) {
	model := strings.TrimSpace(input.TargetModel)
	if model == "" {
		return llmCostSimulationResult{}, errors.New("target_model is required")
	}
	query, period, err := llmSpendQuery(now, input.StartDate, input.EndDate, "total", input.llmSpendFilters)
	if err != nil {
		return llmCostSimulationResult{}, err
	}
	overview, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return llmCostSimulationResult{}, err
	}
	row := overview.Totals
	result := llmCostSimulationResult{
		llmSpendMetadata: newLLMSpendMetadata(now, query), Period: period, TargetModel: model,
		TargetProvider: input.TargetProvider, CurrentLoggedUSD: float64(row.EstimatedCostNanoUSD) / 1e9,
		Usage: observedTokens(row), PricingReadAt: now.UTC(), Coverage: analyticsCoverage(overview),
		Limitations: []string{"Reuses recorded prompt and output token counts with current Sifto catalog rates. A different model may produce different token counts or outcomes.", "The estimate uses the target's uncached rate for all prompt tokens. Cache hit and write behavior cannot be carried across providers. Fixed subscription fees, non-token charges and tax are excluded."},
	}
	entry := service.CatalogModelByID(model)
	if entry == nil || entry.Pricing == nil {
		result.Limitations = append(result.Limitations, "The Sifto catalog has no verified pricing record for the requested model.")
		return result, nil
	}
	if result.TargetProvider != "" && result.TargetProvider != entry.Provider {
		return llmCostSimulationResult{}, errors.New("target_provider does not match the catalog model")
	}
	result.TargetModel, result.TargetProvider = entry.ID, entry.Provider
	result.Pricing = simulationPricing(entry.Pricing, now)
	if entry.Provider == "xiaomi_mimo_token_plan" || strings.Contains(entry.Pricing.PricingSource, "subscription") {
		result.Limitations = append(result.Limitations, "The target is a subscription model. A per-token usage charge cannot be verified from these catalog rates.")
		return result, nil
	}
	if result.Usage.Input == nil || result.Usage.Output == nil {
		result.Limitations = append(result.Limitations, "Observed prompt and output token counts are insufficient for this period.")
		return result, nil
	}
	if result.Usage.TokenCountedCalls < result.Usage.Calls {
		result.Limitations = append(result.Limitations, "The estimate covers only calls with recorded tokens; changes against the complete logged cost are not computed.")
	}
	var nanos int64
	if tier := entry.Pricing.LongContext; tier != nil && *result.Usage.Input > int64(tier.InputTokenThreshold) {
		tierReader, ok := a.usage.(llmUsageTokenTierReader)
		if !ok {
			return llmCostSimulationResult{}, errors.New("token tier data is unavailable")
		}
		tierQuery := query
		tierQuery.GroupBy = nil
		tiers, tierErr := tierReader.QueryMCPUsageTokenTiers(ctx, userID, tierQuery, int64(tier.InputTokenThreshold))
		if tierErr != nil {
			return llmCostSimulationResult{}, llmSpendQueryError(tierErr)
		}
		if tiers.Unknown.TokenCountedCalls != 0 {
			result.Limitations = append(result.Limitations, "Long-context pricing cannot be determined for merged or historical usage rows above the tier threshold without a measured per-request split.")
			return result, nil
		}
		base, tierErr := estimateCatalogNanoUSD(tiers.WithinThreshold.PromptTokens, tiers.WithinThreshold.OutputTokens, entry.Pricing)
		if tierErr != nil {
			return llmCostSimulationResult{}, tierErr
		}
		higherRate := &service.LLMModelPricing{InputPerMTokUSD: tier.InputPerMTokUSD, OutputPerMTokUSD: tier.OutputPerMTokUSD}
		higher, tierErr := estimateCatalogNanoUSD(tiers.AboveThreshold.PromptTokens, tiers.AboveThreshold.OutputTokens, higherRate)
		if tierErr != nil {
			return llmCostSimulationResult{}, tierErr
		}
		if higher > int64(^uint64(0)>>1)-base {
			return llmCostSimulationResult{}, errors.New("simulated cost is outside the supported range")
		}
		nanos = base + higher
	} else {
		nanos, err = estimateCatalogNanoUSD(*result.Usage.Input, *result.Usage.Output, entry.Pricing)
	}
	if err != nil {
		return llmCostSimulationResult{}, err
	}
	cost := float64(nanos) / 1e9
	result.SimulatedUSD, result.SimulatedNanoUSD = &cost, &nanos
	if result.Usage.Calls == result.Usage.TokenCountedCalls && row.UnpricedCalls == 0 {
		delta := float64(nanos-row.EstimatedCostNanoUSD) / 1e9
		result.DeltaUSD, result.ChangeRate = &delta, ratio(delta, result.CurrentLoggedUSD)
	}
	if row.ItemLinkedCalls == row.Calls {
		result.CostPerItemUSD = ratio(cost, float64(row.ItemCount))
	}
	result.MonthlyRunRateUSD = ratio(cost*30, float64(period.Days))
	return result, nil
}

func estimateCatalogNanoUSD(input, output int64, pricing *service.LLMModelPricing) (int64, error) {
	total := new(big.Rat)
	for _, line := range []struct {
		tokens int64
		rate   float64
	}{{input, pricing.InputPerMTokUSD}, {output, pricing.OutputPerMTokUSD}} {
		rate, ok := new(big.Rat).SetString(strconv.FormatFloat(line.rate, 'f', -1, 64))
		if !ok || rate.Sign() < 0 || line.tokens < 0 {
			return 0, errors.New("invalid catalog price or token count")
		}
		total.Add(total, rate.Mul(rate, new(big.Rat).SetInt64(line.tokens)))
	}
	// Rates are USD per million tokens, so multiply by 1000 to obtain nanodollars.
	total.Mul(total, big.NewRat(1000, 1)).Add(total, big.NewRat(1, 2))
	value := new(big.Int).Quo(total.Num(), total.Denom())
	if !value.IsInt64() {
		return 0, errors.New("simulated cost is outside the supported range")
	}
	return value.Int64(), nil
}
