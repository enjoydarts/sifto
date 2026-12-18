package repository

import (
	"context"
	"encoding/json"
	"time"
)

// ArticleTaskCostDay reports linked production work by article creation cohort.
// Costs come from usage logs, task runtime comes from execution events, and
// article completion time comes from the persisted summary timestamp.
type ArticleTaskCostDay struct {
	PriorDayPricingChanges   []string            `json:"prior_day_pricing_changes"`
	PricingSourceCostsUSD    map[string]*float64 `json:"pricing_source_costs_usd"`
	Scope                    string              `json:"scope"`
	CostMonitoringState      string              `json:"cost_monitoring_state"`
	CostMonitoringReason     string              `json:"cost_monitoring_reason"`
	PricingDefinitionVersion string              `json:"pricing_definition_version"`
	RecordedPricingBasis     string              `json:"recorded_pricing_basis"`
	ModelMixCalls            map[string]int64    `json:"model_mix_calls"`
	PricingChanges           []string            `json:"pricing_changes"`
	RegimeEligibleDays       int                 `json:"regime_eligible_days"`
	RegimeWindowStart        string              `json:"regime_window_start,omitempty"`
	RegimeWindowEnd          string              `json:"regime_window_end,omitempty"`
	ReferenceCostDeltaPct    *float64            `json:"reference_cost_delta_pct"`

	LocalDate                         string                   `json:"local_date"`
	Purpose                           string                   `json:"purpose"`
	Articles                          int64                    `json:"articles"`         // N: all articles created in the JST cohort, including unrun articles
	ReachedArticles                   int64                    `json:"reached_articles"` // M: articles with at least one call for this purpose
	ReachedRate                       *float64                 `json:"reached_rate"`
	Calls                             int64                    `json:"calls"` // request_count when known, otherwise one per usage row
	CallCountIsProxy                  bool                     `json:"call_count_is_proxy"`
	DetailedReviewLogs                *int64                   `json:"detailed_review_logs"`
	DetailedReviewLogsPer100          *float64                 `json:"detailed_review_logs_per_100_articles"`
	Retries                           int64                    `json:"retries"`
	InputTokens                       int64                    `json:"input_tokens"`
	OutputTokens                      int64                    `json:"output_tokens"`
	KnownCostUSD                      *float64                 `json:"known_cost_usd"`
	CostBasis                         string                   `json:"cost_basis"`
	PricingSources                    map[string]int64         `json:"pricing_sources"`
	PricedCalls                       int64                    `json:"priced_calls"`
	UnpricedCalls                     int64                    `json:"unpriced_calls"`
	TokenObservedCalls                int64                    `json:"token_observed_calls"`
	TokenCoverage                     *float64                 `json:"token_coverage"`
	PriceCoverage                     *float64                 `json:"price_coverage"`
	CostPerArticleUSD                 *float64                 `json:"cost_per_article_usd"`
	CostPerReachedUSD                 *float64                 `json:"cost_per_reached_article_usd"`
	InputTokensPerItem                *float64                 `json:"input_tokens_per_article"`
	OutputTokensPerItem               *float64                 `json:"output_tokens_per_article"`
	InputTokensPerReached             *float64                 `json:"input_tokens_per_reached_article"`
	OutputTokensPerReached            *float64                 `json:"output_tokens_per_reached_article"`
	RuntimeObservedArticles           int64                    `json:"runtime_observed_articles"`
	RuntimeCoverage                   *float64                 `json:"runtime_coverage"`
	CompletedArticles                 int64                    `json:"completed_articles"`
	CompletionRate                    *float64                 `json:"completion_rate"`
	RuntimeP50MS                      *float64                 `json:"runtime_p50_ms"`
	RuntimeP95MS                      *float64                 `json:"runtime_p95_ms"`
	ArticleCompletionObservedArticles *int64                   `json:"article_completion_observed_articles"`
	ArticleCompletionCoverage         *float64                 `json:"article_completion_coverage"`
	ArticleCompletionP50MS            *float64                 `json:"article_completion_p50_ms"`
	ArticleCompletionP95MS            *float64                 `json:"article_completion_p95_ms"`
	ArticleCompletionSource           string                   `json:"article_completion_source"`
	CallsPerItem                      *float64                 `json:"calls_per_article"`
	RetriesPerItem                    *float64                 `json:"retries_per_article"`
	Mature                            bool                     `json:"mature"`
	AsOf                              string                   `json:"as_of"`
	BaselineID                        string                   `json:"baseline_id,omitempty"`
	BaselineState                     string                   `json:"baseline_state"`
	BaselineCostPerArticleUSD         *float64                 `json:"baseline_cost_per_article_usd"`
	CostDeltaPct                      *float64                 `json:"cost_delta_pct"`
	CostAlertReasonCode               string                   `json:"cost_alert_reason_code,omitempty"`
	CostEligibility                   string                   `json:"cost_eligibility"`
	CostEligibilityReason             string                   `json:"cost_eligibility_reason,omitempty"`
	MetricAlerts                      []ArticleTaskMetricAlert `json:"metric_alerts,omitempty"`
	MetricEligibility                 map[string]string        `json:"metric_eligibility"`
}

type ArticleTaskCostBaseline struct {
	PricingDefinitionVersion  string             `json:"pricing_definition_version"`
	ID                        string             `json:"id"`
	Purpose                   string             `json:"purpose"`
	PeriodStart               string             `json:"period_start"`
	PeriodEnd                 string             `json:"period_end"`
	EligibleDayCount          int                `json:"eligible_day_count"`
	BaselineCostPerArticleUSD float64            `json:"baseline_cost_per_article_usd"`
	BaselineMetrics           map[string]float64 `json:"baseline_metrics"`
	PricingSignature          map[string]bool    `json:"pricing_signature"`
	Status                    string             `json:"status"`
	CreatedAt                 time.Time          `json:"created_at"`
	CreatedBy                 *string            `json:"created_by,omitempty"`
	ReviewedAt                *time.Time         `json:"reviewed_at,omitempty"`
	ReviewedBy                *string            `json:"reviewed_by,omitempty"`
	ReviewReason              *string            `json:"review_reason,omitempty"`
}

type ArticleTaskMetricAlert struct {
	MetricKey     string  `json:"metric_key"`
	Value         float64 `json:"value"`
	BaselineValue float64 `json:"baseline_value"`
	DeltaPct      float64 `json:"delta_pct"`
	ReasonCode    string  `json:"reason_code,omitempty"`
}

// ListArticleTaskCosts returns task-purpose usage for each JST article-created
// day. It derives cohorts from existing items and linked production usage; it
// does not issue model calls or mutate production records.
func (r *EvaluationLabProductionRepo) ListArticleTaskCosts(ctx context.Context, user string, since, until time.Time) ([]ArticleTaskCostDay, error) {
	return r.ListArticleTaskCostsAsOf(ctx, user, since, until, time.Now())
}

// ListArticleTaskCostsAsOf is the deterministic read-only entrypoint for replay/backtesting.
func (r *EvaluationLabProductionRepo) ListArticleTaskCostsAsOf(ctx context.Context, user string, since, until, asOf time.Time) ([]ArticleTaskCostDay, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		WITH days AS (
		 SELECT generate_series($2::date,$3::date,'1 day'::interval)::date AS local_date
		), cohort AS (
		 SELECT i.id,i.created_at,(i.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date
		 FROM items i JOIN sources s ON s.id=i.source_id
		 WHERE s.user_id=$1::uuid
		   AND i.created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
		   AND i.created_at < (($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		   AND i.created_at <= $4::timestamptz
		), articles AS (
		 SELECT local_date,count(*) AS n FROM cohort GROUP BY local_date
		), article_completion AS (
		 SELECT c.local_date,count(*) AS observed_articles,
		   percentile_cont(.50) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM sm.summarized_at-c.created_at)*1000) AS p50_ms,
		   percentile_cont(.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM sm.summarized_at-c.created_at)*1000) AS p95_ms
		 FROM cohort c JOIN item_summaries sm ON sm.item_id=c.id
		 WHERE sm.summarized_at>=c.created_at AND sm.summarized_at<=$4::timestamptz
		   AND NULLIF(BTRIM(sm.summary),'') IS NOT NULL
		 GROUP BY c.local_date
		), purposes AS (
		 SELECT unnest(ARRAY['facts','facts_localization','facts_check','facts_check_precheck','faithfulness_check','faithfulness_check_precheck','summary']::text[]) AS purpose
		 UNION SELECT DISTINCT l.purpose FROM llm_usage_logs l JOIN items i ON i.id=l.item_id JOIN sources s ON s.id=i.source_id
		   WHERE s.user_id=$1::uuid AND l.user_id=$1::uuid AND l.execution_scope='production'
		     AND l.purpose NOT IN ('digest','evaluation_lab','audio_briefing_script','fish_preprocess','gemini_tts_preprocess','elevenlabs_tts_preprocess','xai_tts_preprocess','azure_speech_tts_preprocess')
		     AND i.created_at >= ($5::date::timestamp AT TIME ZONE 'Asia/Tokyo') AND i.created_at < (($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		     AND i.created_at <= $4::timestamptz AND l.created_at <= $4::timestamptz
		 UNION SELECT DISTINCT e.purpose FROM llm_execution_events e JOIN items i ON i.id=e.item_id JOIN sources s ON s.id=i.source_id
		   WHERE s.user_id=$1::uuid AND e.user_id=$1::uuid
		     AND e.purpose NOT IN ('digest','evaluation_lab','audio_briefing_script','fish_preprocess','gemini_tts_preprocess','elevenlabs_tts_preprocess','xai_tts_preprocess','azure_speech_tts_preprocess')
		     AND i.created_at >= ($5::date::timestamp AT TIME ZONE 'Asia/Tokyo') AND i.created_at < (($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		     AND i.created_at <= $4::timestamptz AND e.created_at <= $4::timestamptz
		), logs AS (
		 SELECT (i.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,l.purpose,
		   count(DISTINCT i.id)::bigint AS reached,
		   count(*) FILTER (WHERE l.purpose IN ('facts_check','faithfulness_check')) AS detailed_review_logs,
		   sum(COALESCE(l.request_count,1))::bigint AS calls,
		   bool_or(l.request_count IS NULL) AS has_proxy_calls,
		   sum(CASE WHEN l.request_count IS NULL THEN 0 ELSE greatest(l.request_count-1,0) END)::bigint AS retries,
		   sum(l.input_tokens)::bigint AS input_tokens,sum(l.output_tokens)::bigint AS output_tokens,
		   sum(l.estimated_cost_usd) FILTER (WHERE l.estimated_cost_usd>=0 AND coalesce(nullif(lower(trim(l.pricing_source)),''),'unknown') NOT LIKE 'unknown%') AS known_cost,
		   sum(COALESCE(l.request_count,1)) FILTER (WHERE l.estimated_cost_usd>=0 AND coalesce(nullif(lower(trim(l.pricing_source)),''),'unknown') NOT LIKE 'unknown%')::bigint AS priced_calls,
		   sum(COALESCE(l.request_count,1)) FILTER (WHERE coalesce(nullif(lower(trim(l.pricing_source)),''),'unknown') LIKE 'unknown%' OR l.estimated_cost_usd IS NULL OR l.estimated_cost_usd<0)::bigint AS unpriced_calls,
		   sum(COALESCE(l.request_count,1)) FILTER (WHERE l.input_tokens>0 OR l.output_tokens>0)::bigint AS token_observed_calls
		 FROM llm_usage_logs l JOIN items i ON i.id=l.item_id JOIN sources s ON s.id=i.source_id
		 WHERE s.user_id=$1::uuid AND l.user_id=$1::uuid AND l.execution_scope='production'
		   AND l.purpose NOT IN ('digest','evaluation_lab','audio_briefing_script','fish_preprocess','gemini_tts_preprocess','elevenlabs_tts_preprocess','xai_tts_preprocess','azure_speech_tts_preprocess')
		   AND i.created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
		   AND i.created_at < (($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		   AND i.created_at <= $4::timestamptz AND l.created_at <= $4::timestamptz
		 GROUP BY 1,2
		), pricing AS (
		 SELECT local_date,purpose,jsonb_object_agg(price_key,calls) AS pricing_sources,jsonb_object_agg(price_key,recorded_cost) AS pricing_source_costs
		 FROM (
		   SELECT (i.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,l.purpose,concat_ws('/',l.provider,l.model,coalesce(nullif(trim(l.pricing_source),''),'unknown')) AS price_key,sum(COALESCE(l.request_count,1))::bigint AS calls,
            sum(l.estimated_cost_usd) FILTER (WHERE l.estimated_cost_usd>=0 AND coalesce(nullif(lower(trim(l.pricing_source)),''),'unknown') NOT LIKE 'unknown%') AS recorded_cost
		   FROM llm_usage_logs l JOIN items i ON i.id=l.item_id JOIN sources s ON s.id=i.source_id
		   WHERE s.user_id=$1::uuid AND l.user_id=$1::uuid AND l.execution_scope='production'
		     AND l.purpose NOT IN ('digest','evaluation_lab','audio_briefing_script','fish_preprocess','gemini_tts_preprocess','elevenlabs_tts_preprocess','xai_tts_preprocess','azure_speech_tts_preprocess')
		     AND i.created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo') AND i.created_at < (($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		     AND i.created_at <= $4::timestamptz AND l.created_at <= $4::timestamptz
		   GROUP BY 1,2,3
		 ) source_counts GROUP BY local_date,purpose
		), item_runtime AS (
		 SELECT (i.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,e.purpose,i.id AS item_id,
		   sum(e.worker_elapsed_ms)::bigint AS duration_ms,bool_or(e.status='success') AS completed
		 FROM llm_execution_events e JOIN items i ON i.id=e.item_id JOIN sources s ON s.id=i.source_id
		 WHERE s.user_id=$1::uuid AND e.user_id=$1::uuid AND e.purpose NOT IN ('digest','evaluation_lab','audio_briefing_script','fish_preprocess','gemini_tts_preprocess','elevenlabs_tts_preprocess','xai_tts_preprocess','azure_speech_tts_preprocess')
		   AND i.created_at >= ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
		   AND i.created_at < (($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		   AND i.created_at <= $4::timestamptz AND e.created_at <= $4::timestamptz
		 GROUP BY 1,2,3
		), runtime AS (
		 SELECT local_date,purpose,count(*)::bigint AS observed_articles,
		   count(*) FILTER(WHERE completed)::bigint AS completed_articles,
		   percentile_cont(.50) WITHIN GROUP (ORDER BY duration_ms) FILTER(WHERE duration_ms IS NOT NULL)::float8 AS p50_ms,
		   percentile_cont(.95) WITHIN GROUP (ORDER BY duration_ms) FILTER(WHERE duration_ms IS NOT NULL)::float8 AS p95_ms
		 FROM item_runtime GROUP BY 1,2
		)
		SELECT d.local_date::text,p.purpose,coalesce(a.n,0),coalesce(l.reached,0),l.calls,NULLIF(l.detailed_review_logs,0),
		 coalesce(l.has_proxy_calls,false),l.retries,l.input_tokens,l.output_tokens,l.known_cost,
		 coalesce(l.priced_calls,0),coalesce(l.unpriced_calls,0),coalesce(l.token_observed_calls,0),pricing.pricing_sources,pricing.pricing_source_costs,coalesce(rt.observed_articles,0),rt.p50_ms,rt.p95_ms,coalesce(rt.completed_articles,0),
		 ac.observed_articles,ac.p50_ms,ac.p95_ms
		FROM days d CROSS JOIN purposes p LEFT JOIN articles a USING(local_date)
		LEFT JOIN article_completion ac ON ac.local_date=d.local_date
		LEFT JOIN logs l ON l.local_date=d.local_date AND l.purpose=p.purpose
		LEFT JOIN pricing ON pricing.local_date=d.local_date AND pricing.purpose=p.purpose
		LEFT JOIN runtime rt ON rt.local_date=d.local_date AND rt.purpose=p.purpose
		WHERE coalesce(a.n,0)>0 OR coalesce(l.reached,0)>0
		ORDER BY d.local_date,p.purpose`, user, since.AddDate(0, 0, -6).Format(time.DateOnly), until.Format(time.DateOnly), asOf, since.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArticleTaskCostDay, 0)
	for rows.Next() {
		var x ArticleTaskCostDay
		var calls, retries, inputTokens, outputTokens, priced, unpriced, tokenObserved, runtimeObserved *int64
		var cost, runtimeP50, runtimeP95 *float64
		var pricingSources, pricingCosts []byte
		var completed *int64
		if err := rows.Scan(&x.LocalDate, &x.Purpose, &x.Articles, &x.ReachedArticles, &calls, &x.DetailedReviewLogs, &x.CallCountIsProxy, &retries, &inputTokens, &outputTokens, &cost, &priced, &unpriced, &tokenObserved, &pricingSources, &pricingCosts, &runtimeObserved, &runtimeP50, &runtimeP95, &completed,
			&x.ArticleCompletionObservedArticles, &x.ArticleCompletionP50MS, &x.ArticleCompletionP95MS); err != nil {
			return nil, err
		}
		x.Mature = articleCohortMature(x.LocalDate, asOf)
		x.Calls = valI64(calls)
		x.Retries = valI64(retries)
		x.InputTokens = valI64(inputTokens)
		x.OutputTokens = valI64(outputTokens)
		x.KnownCostUSD = cost
		x.CostBasis = "usage_log_estimate; subscription fees are not apportioned"
		if len(pricingCosts) > 0 {
			if err := json.Unmarshal(pricingCosts, &x.PricingSourceCostsUSD); err != nil {
				return nil, err
			}
		}
		if len(pricingSources) > 0 {
			if err := json.Unmarshal(pricingSources, &x.PricingSources); err != nil {
				return nil, err
			}
		}
		x.RuntimeObservedArticles = valI64(runtimeObserved)
		x.RuntimeP50MS = runtimeP50
		x.RuntimeP95MS = runtimeP95
		x.CompletedArticles = valI64(completed)
		x.ArticleCompletionSource = "item_summaries.summarized_at"
		x.PricedCalls = valI64(priced)
		x.UnpricedCalls = valI64(unpriced)
		x.TokenObservedCalls = valI64(tokenObserved)
		x.AsOf = asOf.UTC().Format(time.RFC3339)
		if x.Articles > 0 {
			x.ReachedRate = ptrFloat(float64(x.ReachedArticles) / float64(x.Articles))
			x.InputTokensPerItem = ptrFloat(float64(x.InputTokens) / float64(x.Articles))
			x.OutputTokensPerItem = ptrFloat(float64(x.OutputTokens) / float64(x.Articles))
			x.CallsPerItem = ptrFloat(float64(x.Calls) / float64(x.Articles))
			x.RetriesPerItem = ptrFloat(float64(x.Retries) / float64(x.Articles))
			if x.DetailedReviewLogs != nil {
				x.DetailedReviewLogsPer100 = ptrFloat(100 * float64(*x.DetailedReviewLogs) / float64(x.Articles))
			}
			if x.ArticleCompletionObservedArticles != nil {
				x.ArticleCompletionCoverage = ptrFloat(float64(*x.ArticleCompletionObservedArticles) / float64(x.Articles))
			}
		}
		if x.ReachedArticles > 0 {
			x.InputTokensPerReached = ptrFloat(float64(x.InputTokens) / float64(x.ReachedArticles))
			x.OutputTokensPerReached = ptrFloat(float64(x.OutputTokens) / float64(x.ReachedArticles))
		}
		if x.ReachedArticles > 0 && x.RuntimeObservedArticles > 0 {
			x.RuntimeCoverage = ptrFloat(float64(x.RuntimeObservedArticles) / float64(x.ReachedArticles))
		}
		if x.RuntimeObservedArticles > 0 {
			x.CompletionRate = ptrFloat(float64(x.CompletedArticles) / float64(x.RuntimeObservedArticles))
		}
		if x.ReachedArticles > 0 && cost != nil {
			x.CostPerReachedUSD = ptrFloat(*cost / float64(x.ReachedArticles))
		}
		if x.Articles > 0 && cost != nil {
			x.CostPerArticleUSD = ptrFloat(*cost / float64(x.Articles))
		}
		if denom := x.PricedCalls + x.UnpricedCalls; denom > 0 {
			x.PriceCoverage = ptrFloat(float64(x.PricedCalls) / float64(denom))
		}
		if x.Calls > 0 {
			x.TokenCoverage = ptrFloat(float64(x.TokenObservedCalls) / float64(x.Calls))
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.applyArticleTaskCostBaselines(ctx, user, out, asOf); err != nil {
		return nil, err
	}
	startDay := since.Format(time.DateOnly)
	for i := range out {
		if out[i].LocalDate >= startDay {
			return out[i:], nil
		}
	}
	return []ArticleTaskCostDay{}, nil
}

func valI64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}
func ptrFloat(v float64) *float64 { return &v }

func articleCohortMature(localDate string, asOf time.Time) bool {
	day, err := time.ParseInLocation(time.DateOnly, localDate, time.FixedZone("Asia/Tokyo", 9*60*60))
	if err != nil {
		return false
	}
	return !asOf.Before(day.AddDate(0, 0, 2))
}
