package repository

import (
	"context"
	"time"
)

type ModelChangeHistoryEntry struct {
	SettingKey string    `json:"setting_key"`
	OldModel   *string   `json:"old_model,omitempty"`
	NewModel   *string   `json:"new_model,omitempty"`
	ChangedAt  time.Time `json:"changed_at"`
}

type SubscriptionUsageEntry struct {
	Provider                 string     `json:"provider"`
	PlanName                 string     `json:"plan_name"`
	ContractFee              string     `json:"contract_fee"`
	AllocatedFee             *string    `json:"allocated_fee,omitempty"`
	Currency                 string     `json:"currency"`
	BillingCycle             string     `json:"billing_cycle"`
	IncludedTokens           *int64     `json:"included_tokens,omitempty"`
	BillingTimezone          string     `json:"billing_timezone"`
	EffectiveFrom            time.Time  `json:"effective_from"`
	EffectiveUntil           *time.Time `json:"effective_until,omitempty"`
	ObservedEstimatedCostUSD float64    `json:"observed_estimated_cost_usd"`
	ObservedReportedCostUSD  float64    `json:"observed_openrouter_reported_cost_usd"`
	ObservedRequests         int64      `json:"observed_requests"`
	DistinctLinkedItems      int64      `json:"distinct_linked_items"`
	InputTokens              int64      `json:"input_tokens"`
	OutputTokens             int64      `json:"output_tokens"`
	CacheCreationInputTokens int64      `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64      `json:"cache_read_input_tokens"`
	TotalObservedTokens      int64      `json:"total_observed_tokens"`
	ObservedPricedRequests   int64      `json:"observed_priced_requests"`
	ObservedUnpricedRequests int64      `json:"observed_unpriced_requests"`
}

// GetModelChangeHistory returns changes observed after the audit trigger was installed.
func (r *LLMUsageLogRepo) GetModelChangeHistory(ctx context.Context, userID string, since, until time.Time, limit int) ([]ModelChangeHistoryEntry, error) {
	if limit < 1 || limit > 500 {
		limit = 100
	}
	rows, err := r.db.Query(ctx, `
		SELECT setting_key, old_model, new_model, changed_at
		FROM llm_model_change_history
		WHERE user_id = $1 AND changed_at >= $2 AND changed_at < $3
		ORDER BY changed_at DESC, id DESC
		LIMIT $4`, userID, since, until, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]ModelChangeHistoryEntry, 0)
	for rows.Next() {
		var entry ModelChangeHistoryEntry
		if err := rows.Scan(&entry.SettingKey, &entry.OldModel, &entry.NewModel, &entry.ChangedAt); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// GetSubscriptionUsage lists configured plans active in the requested interval and
// observed LLM API usage for their provider. Contract amounts retain exact decimals.
func (r *LLMUsageLogRepo) GetSubscriptionUsage(ctx context.Context, userID string, since, until time.Time) ([]SubscriptionUsageEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT p.provider, p.plan_name, p.contract_fee::text, p.allocated_fee::text, p.currency,
		       p.billing_cycle, p.included_tokens, p.billing_timezone,
	       p.effective_from, p.effective_until,
		       COALESCE(u.estimated_cost_usd, 0),
	       COALESCE(u.reported_cost_usd, 0),
	       COALESCE(u.observed_requests, 0),
	       COALESCE(u.distinct_linked_items, 0),
	       COALESCE(u.input_tokens, 0),
	       COALESCE(u.output_tokens, 0),
	       COALESCE(u.cache_creation_input_tokens, 0),
	       COALESCE(u.cache_read_input_tokens, 0),
	       COALESCE(u.total_observed_tokens, 0),
	       COALESCE(u.priced_requests, 0),
	       COALESCE(u.unpriced_requests, 0)
		FROM llm_subscription_plans p
		LEFT JOIN LATERAL (
			SELECT SUM(l.estimated_cost_usd) FILTER (WHERE l.estimated_cost_usd >= 0) AS estimated_cost_usd,
			       SUM(l.openrouter_cost_usd) FILTER (WHERE l.openrouter_cost_usd >= 0) AS reported_cost_usd,
			       GREATEST(COUNT(*), 0)::bigint AS observed_requests,
			       COUNT(DISTINCT l.item_id)::bigint AS distinct_linked_items,
			       COALESCE(SUM(l.input_tokens), 0)::bigint AS input_tokens,
			       COALESCE(SUM(l.output_tokens), 0)::bigint AS output_tokens,
			       COALESCE(SUM(l.cache_creation_input_tokens), 0)::bigint AS cache_creation_input_tokens,
			       COALESCE(SUM(l.cache_read_input_tokens), 0)::bigint AS cache_read_input_tokens,
			       COALESCE(SUM(l.input_tokens + l.output_tokens), 0)::bigint AS total_observed_tokens,
			       COUNT(*) FILTER (WHERE NULLIF(BTRIM(l.pricing_source), '') IS NOT NULL AND l.estimated_cost_usd >= 0) AS priced_requests,
			       COUNT(*) FILTER (WHERE NULLIF(BTRIM(l.pricing_source), '') IS NULL OR l.estimated_cost_usd < 0) AS unpriced_requests
			FROM llm_usage_logs l
			WHERE l.user_id = p.user_id
			  AND l.provider = p.provider
			  AND l.created_at >= GREATEST($2::timestamptz, p.effective_from::timestamp AT TIME ZONE p.billing_timezone)
			  AND l.created_at < LEAST($3::timestamptz, COALESCE(p.effective_until::timestamp AT TIME ZONE p.billing_timezone, 'infinity'::timestamptz))
		) u ON TRUE
		WHERE p.user_id = $1
		  AND p.effective_from::timestamp AT TIME ZONE p.billing_timezone < $3::timestamptz
		  AND (p.effective_until IS NULL OR p.effective_until::timestamp AT TIME ZONE p.billing_timezone > $2::timestamptz)
		ORDER BY p.provider, p.effective_from DESC, p.plan_name`, userID, since, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]SubscriptionUsageEntry, 0)
	for rows.Next() {
		var entry SubscriptionUsageEntry
		if err := rows.Scan(
			&entry.Provider,
			&entry.PlanName,
			&entry.ContractFee,
			&entry.AllocatedFee,
			&entry.Currency,
			&entry.BillingCycle,
			&entry.IncludedTokens,
			&entry.BillingTimezone,
			&entry.EffectiveFrom,
			&entry.EffectiveUntil,
			&entry.ObservedEstimatedCostUSD,
			&entry.ObservedReportedCostUSD,
			&entry.ObservedRequests,
			&entry.DistinctLinkedItems,
			&entry.InputTokens,
			&entry.OutputTokens,
			&entry.CacheCreationInputTokens,
			&entry.CacheReadInputTokens,
			&entry.TotalObservedTokens,
			&entry.ObservedPricedRequests,
			&entry.ObservedUnpricedRequests,
		); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
