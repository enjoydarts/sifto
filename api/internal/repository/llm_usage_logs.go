package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type LLMUsageLogRepo struct{ db *pgxpool.Pool }

func NewLLMUsageLogRepo(db *pgxpool.Pool) *LLMUsageLogRepo { return &LLMUsageLogRepo{db: db} }

type LLMUsageLogInput struct {
	IdempotencyKey           *string
	UserID                   *string
	SourceID                 *string
	ItemID                   *string
	DigestID                 *string
	PromptKey                string
	PromptSource             string
	PromptVersionID          *string
	PromptVersionNumber      *int
	PromptExperimentID       *string
	PromptExperimentArmID    *string
	Provider                 string
	Model                    string
	RequestedModel           string
	ResolvedModel            string
	PricingModelFamily       string
	PricingSource            string
	OpenRouterCostUSD        *float64
	OpenRouterGenerationID   string
	Purpose                  string
	InputTokens              int
	OutputTokens             int
	CacheCreationInputTokens int
	CacheReadInputTokens     int
	EstimatedCostUSD         float64
	RequestCount             int
}

type LLMUsageLog struct {
	ID                       string    `json:"id"`
	UserID                   *string   `json:"user_id,omitempty"`
	SourceID                 *string   `json:"source_id,omitempty"`
	ItemID                   *string   `json:"item_id,omitempty"`
	DigestID                 *string   `json:"digest_id,omitempty"`
	Provider                 string    `json:"provider"`
	Model                    string    `json:"model"`
	RequestedModel           *string   `json:"requested_model,omitempty"`
	ResolvedModel            *string   `json:"resolved_model,omitempty"`
	PricingModelFamily       *string   `json:"pricing_model_family,omitempty"`
	PricingSource            string    `json:"pricing_source"`
	OpenRouterCostUSD        *float64  `json:"openrouter_cost_usd,omitempty"`
	OpenRouterGenerationID   *string   `json:"openrouter_generation_id,omitempty"`
	Purpose                  string    `json:"purpose"`
	InputTokens              int       `json:"input_tokens"`
	OutputTokens             int       `json:"output_tokens"`
	CacheCreationInputTokens int       `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int       `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64   `json:"estimated_cost_usd"`
	CreatedAt                time.Time `json:"created_at"`
}

type LLMUsageDailySummary struct {
	DateJST                  string  `json:"date_jst"`
	Provider                 string  `json:"provider"`
	Purpose                  string  `json:"purpose"`
	PricingSource            string  `json:"pricing_source"`
	Calls                    int     `json:"calls"`
	InputTokens              int64   `json:"input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CacheCreationInputTokens int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64   `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64 `json:"estimated_cost_usd"`
}

type LLMUsageModelSummary struct {
	Provider                 string  `json:"provider"`
	Model                    string  `json:"model"`
	PricingSource            string  `json:"pricing_source"`
	Calls                    int     `json:"calls"`
	InputTokens              int64   `json:"input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CacheCreationInputTokens int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64   `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64 `json:"estimated_cost_usd"`
}

type LLMUsageProviderMonthSummary struct {
	MonthJST                 string  `json:"month_jst"`
	Provider                 string  `json:"provider"`
	Calls                    int     `json:"calls"`
	InputTokens              int64   `json:"input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CacheCreationInputTokens int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64   `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64 `json:"estimated_cost_usd"`
}

type LLMUsagePurposeMonthSummary struct {
	MonthJST                 string  `json:"month_jst"`
	Purpose                  string  `json:"purpose"`
	Calls                    int     `json:"calls"`
	InputTokens              int64   `json:"input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CacheCreationInputTokens int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64   `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64 `json:"estimated_cost_usd"`
}

type LLMUsageAnalysisSummary struct {
	Provider                 string  `json:"provider"`
	Model                    string  `json:"model"`
	Purpose                  string  `json:"purpose"`
	PricingSource            string  `json:"pricing_source"`
	Calls                    int     `json:"calls"`
	InputTokens              int64   `json:"input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CacheCreationInputTokens int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64   `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64 `json:"estimated_cost_usd"`
}

func nullIfEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func shouldBackfillOpenRouterUsageLog(v LLMUsageLog) bool {
	if strings.TrimSpace(v.Provider) != "openrouter" {
		return false
	}
	if v.OpenRouterCostUSD != nil {
		return false
	}
	if v.EstimatedCostUSD < 0 {
		return true
	}
	requestedModel := ""
	if v.RequestedModel != nil {
		requestedModel = strings.TrimSpace(*v.RequestedModel)
	}
	resolvedModel := ""
	if v.ResolvedModel != nil {
		resolvedModel = strings.TrimSpace(*v.ResolvedModel)
	}
	return requestedModel == "openrouter::auto" && resolvedModel != ""
}

func (r *LLMUsageLogRepo) Insert(ctx context.Context, in LLMUsageLogInput) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO llm_usage_logs (
			idempotency_key, user_id, source_id, item_id, digest_id,
			prompt_key, prompt_source, prompt_version_id, prompt_version_number, prompt_experiment_id, prompt_experiment_arm_id,
			provider, model, requested_model, resolved_model, pricing_model_family, pricing_source, openrouter_cost_usd, openrouter_generation_id, purpose,
			input_tokens, output_tokens,
			cache_creation_input_tokens, cache_read_input_tokens,
			estimated_cost_usd, request_count
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,NULLIF($26::integer, 0))
		ON CONFLICT (idempotency_key) DO NOTHING
	`,
		in.IdempotencyKey, in.UserID, in.SourceID, in.ItemID, in.DigestID,
		in.PromptKey, in.PromptSource, in.PromptVersionID, in.PromptVersionNumber, in.PromptExperimentID, in.PromptExperimentArmID,
		in.Provider, in.Model, nullIfEmpty(in.RequestedModel), nullIfEmpty(in.ResolvedModel), in.PricingModelFamily, in.PricingSource, in.OpenRouterCostUSD, nullIfEmpty(in.OpenRouterGenerationID), in.Purpose,
		in.InputTokens, in.OutputTokens,
		in.CacheCreationInputTokens, in.CacheReadInputTokens,
		in.EstimatedCostUSD, in.RequestCount,
	)
	return err
}

func (r *LLMUsageLogRepo) ListByUser(ctx context.Context, userID string, limit int) ([]LLMUsageLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, user_id, source_id, item_id, digest_id,
		       provider, model, requested_model, resolved_model, pricing_model_family, pricing_source, openrouter_cost_usd, openrouter_generation_id, purpose,
		       input_tokens, output_tokens, cache_creation_input_tokens, cache_read_input_tokens,
		       estimated_cost_usd, created_at
		FROM llm_usage_logs
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageLog
	for rows.Next() {
		var v LLMUsageLog
		if err := rows.Scan(
			&v.ID, &v.UserID, &v.SourceID, &v.ItemID, &v.DigestID,
			&v.Provider, &v.Model, &v.RequestedModel, &v.ResolvedModel, &v.PricingModelFamily, &v.PricingSource, &v.OpenRouterCostUSD, &v.OpenRouterGenerationID, &v.Purpose,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens, &v.CacheReadInputTokens,
			&v.EstimatedCostUSD, &v.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) ListByUserMonth(ctx context.Context, userID string, limit int, month time.Time) ([]LLMUsageLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	loc, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		loc = time.FixedZone("JST", 9*60*60)
	}
	monthJST := month.In(loc)
	monthStart := time.Date(monthJST.Year(), monthJST.Month(), 1, 0, 0, 0, 0, loc)
	nextMonthStart := monthStart.AddDate(0, 1, 0)
	rows, err := r.db.Query(ctx, `
		SELECT id, user_id, source_id, item_id, digest_id,
		       provider, model, requested_model, resolved_model, pricing_model_family, pricing_source, openrouter_cost_usd, openrouter_generation_id, purpose,
		       input_tokens, output_tokens, cache_creation_input_tokens, cache_read_input_tokens,
		       estimated_cost_usd, created_at
		FROM llm_usage_logs
		WHERE user_id = $1
		  AND (created_at AT TIME ZONE 'Asia/Tokyo') >= $2
		  AND (created_at AT TIME ZONE 'Asia/Tokyo') < $3
		ORDER BY created_at DESC
		LIMIT $4`, userID, monthStart, nextMonthStart, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageLog
	for rows.Next() {
		var v LLMUsageLog
		if err := rows.Scan(
			&v.ID, &v.UserID, &v.SourceID, &v.ItemID, &v.DigestID,
			&v.Provider, &v.Model, &v.RequestedModel, &v.ResolvedModel, &v.PricingModelFamily, &v.PricingSource, &v.OpenRouterCostUSD, &v.OpenRouterGenerationID, &v.Purpose,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens, &v.CacheReadInputTokens,
			&v.EstimatedCostUSD, &v.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) ListOpenRouterBackfillCandidates(ctx context.Context, userID *string, limit int, from, to *time.Time) ([]LLMUsageLog, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, user_id, source_id, item_id, digest_id,
		       provider, model, requested_model, resolved_model, pricing_model_family, pricing_source, openrouter_cost_usd, openrouter_generation_id, purpose,
		       input_tokens, output_tokens, cache_creation_input_tokens, cache_read_input_tokens,
		       estimated_cost_usd, created_at
		FROM llm_usage_logs
		WHERE provider = 'openrouter'
		  AND ($1::uuid IS NULL OR user_id = $1)
		  AND ($2::timestamptz IS NULL OR created_at >= $2)
		  AND ($3::timestamptz IS NULL OR created_at < $3)
		  AND (
			estimated_cost_usd < 0
			OR (requested_model = 'openrouter::auto' AND resolved_model IS NOT NULL AND openrouter_cost_usd IS NULL)
		  )
		ORDER BY created_at DESC
		LIMIT $4`, userID, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LLMUsageLog, 0)
	for rows.Next() {
		var v LLMUsageLog
		if err := rows.Scan(
			&v.ID, &v.UserID, &v.SourceID, &v.ItemID, &v.DigestID,
			&v.Provider, &v.Model, &v.RequestedModel, &v.ResolvedModel, &v.PricingModelFamily, &v.PricingSource, &v.OpenRouterCostUSD, &v.OpenRouterGenerationID, &v.Purpose,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens, &v.CacheReadInputTokens,
			&v.EstimatedCostUSD, &v.CreatedAt,
		); err != nil {
			return nil, err
		}
		if shouldBackfillOpenRouterUsageLog(v) {
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) UpdateOpenRouterBackfill(ctx context.Context, id string, pricingModelFamily *string, pricingSource string, estimatedCostUSD float64) error {
	_, err := r.db.Exec(ctx, `
		UPDATE llm_usage_logs
		SET pricing_model_family = $2,
		    pricing_source = $3,
		    estimated_cost_usd = $4
		WHERE id = $1`, id, pricingModelFamily, pricingSource, estimatedCostUSD)
	return err
}

func (r *LLMUsageLogRepo) DailySummaryByUser(ctx context.Context, userID string, days int) ([]LLMUsageDailySummary, error) {
	if days <= 0 || days > 365 {
		days = 14
	}
	rows, err := r.db.Query(ctx, `
		WITH bounds AS (
			SELECT
				date_trunc('day', NOW() AT TIME ZONE 'Asia/Tokyo') - (($2::int - 1) * INTERVAL '1 day') AS since_jst,
				date_trunc('day', NOW() AT TIME ZONE 'Asia/Tokyo') + INTERVAL '1 day' AS until_jst
		)
		SELECT (l.created_at AT TIME ZONE 'Asia/Tokyo')::date::text AS date_jst,
		       l.provider,
		       l.purpose,
		       l.pricing_source,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		CROSS JOIN bounds b
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= b.since_jst
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < b.until_jst
		GROUP BY 1,2,3,4
		ORDER BY date_jst DESC, provider ASC, purpose ASC, pricing_source ASC`, userID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageDailySummary
	for rows.Next() {
		var v LLMUsageDailySummary
		if err := rows.Scan(
			&v.DateJST, &v.Provider, &v.Purpose, &v.PricingSource, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) DailySummaryByUserMonth(ctx context.Context, userID string, month time.Time) ([]LLMUsageDailySummary, error) {
	loc, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		loc = time.FixedZone("JST", 9*60*60)
	}
	monthJST := month.In(loc)
	monthStart := time.Date(monthJST.Year(), monthJST.Month(), 1, 0, 0, 0, 0, loc)
	nextMonthStart := monthStart.AddDate(0, 1, 0)
	rows, err := r.db.Query(ctx, `
		SELECT (l.created_at AT TIME ZONE 'Asia/Tokyo')::date::text AS date_jst,
		       l.provider,
		       l.purpose,
		       l.pricing_source,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= $2
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < $3
		GROUP BY 1,2,3,4
		ORDER BY date_jst DESC, provider ASC, purpose ASC, pricing_source ASC`, userID, monthStart, nextMonthStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageDailySummary
	for rows.Next() {
		var v LLMUsageDailySummary
		if err := rows.Scan(
			&v.DateJST, &v.Provider, &v.Purpose, &v.PricingSource, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) ModelSummaryByUser(ctx context.Context, userID string, days int) ([]LLMUsageModelSummary, error) {
	if days <= 0 || days > 365 {
		days = 14
	}
	rows, err := r.db.Query(ctx, `
		WITH bounds AS (
			SELECT
				date_trunc('day', NOW() AT TIME ZONE 'Asia/Tokyo') - (($2::int - 1) * INTERVAL '1 day') AS since_jst,
				date_trunc('day', NOW() AT TIME ZONE 'Asia/Tokyo') + INTERVAL '1 day' AS until_jst
		)
		SELECT l.provider,
		       l.model,
		       l.pricing_source,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		CROSS JOIN bounds b
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= b.since_jst
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < b.until_jst
		GROUP BY l.provider, l.model, l.pricing_source
		ORDER BY estimated_cost_usd DESC, calls DESC, provider ASC, model ASC`, userID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageModelSummary
	for rows.Next() {
		var v LLMUsageModelSummary
		if err := rows.Scan(
			&v.Provider, &v.Model, &v.PricingSource, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) ModelSummaryByUserMonth(ctx context.Context, userID string, month time.Time) ([]LLMUsageModelSummary, error) {
	loc, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		loc = time.FixedZone("JST", 9*60*60)
	}
	monthJST := month.In(loc)
	monthStart := time.Date(monthJST.Year(), monthJST.Month(), 1, 0, 0, 0, 0, loc)
	nextMonthStart := monthStart.AddDate(0, 1, 0)
	rows, err := r.db.Query(ctx, `
		SELECT l.provider,
		       l.model,
		       l.pricing_source,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= $2
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < $3
		GROUP BY l.provider, l.model, l.pricing_source
		ORDER BY estimated_cost_usd DESC, calls DESC, provider ASC, model ASC`, userID, monthStart, nextMonthStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageModelSummary
	for rows.Next() {
		var v LLMUsageModelSummary
		if err := rows.Scan(
			&v.Provider, &v.Model, &v.PricingSource, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) SumEstimatedCostByUserBetween(ctx context.Context, userID string, since, until time.Time) (float64, error) {
	var total float64
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(estimated_cost_usd), 0)::double precision
		FROM llm_usage_logs
		WHERE user_id = $1
		  AND created_at >= $2
		  AND created_at < $3`,
		userID, since, until,
	).Scan(&total)
	return total, err
}

func (r *LLMUsageLogRepo) ProviderSummaryCurrentMonthByUser(ctx context.Context, userID string) ([]LLMUsageProviderMonthSummary, error) {
	return r.ProviderSummaryByUserMonth(ctx, userID, time.Now())
}

func (r *LLMUsageLogRepo) ProviderSummaryByUserMonth(ctx context.Context, userID string, month time.Time) ([]LLMUsageProviderMonthSummary, error) {
	loc, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		loc = time.FixedZone("JST", 9*60*60)
	}
	monthJST := month.In(loc)
	monthStart := time.Date(monthJST.Year(), monthJST.Month(), 1, 0, 0, 0, 0, loc)
	nextMonthStart := monthStart.AddDate(0, 1, 0)
	monthKey := monthStart.Format("2006-01")
	rows, err := r.db.Query(ctx, `
		SELECT $2 AS month_jst,
		       l.provider,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= $3
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < $4
		GROUP BY 1,2
		ORDER BY estimated_cost_usd DESC, calls DESC, provider ASC`, userID, monthKey, monthStart, nextMonthStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageProviderMonthSummary
	for rows.Next() {
		var v LLMUsageProviderMonthSummary
		if err := rows.Scan(
			&v.MonthJST, &v.Provider, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *LLMUsageLogRepo) PurposeSummaryCurrentMonthByUser(ctx context.Context, userID string) ([]LLMUsagePurposeMonthSummary, error) {
	return r.PurposeSummaryByUserMonth(ctx, userID, time.Now())
}

func (r *LLMUsageLogRepo) PurposeSummaryByUserMonth(ctx context.Context, userID string, month time.Time) ([]LLMUsagePurposeMonthSummary, error) {
	loc, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		loc = time.FixedZone("JST", 9*60*60)
	}
	monthJST := month.In(loc)
	monthStart := time.Date(monthJST.Year(), monthJST.Month(), 1, 0, 0, 0, 0, loc)
	nextMonthStart := monthStart.AddDate(0, 1, 0)
	monthKey := monthStart.Format("2006-01")
	rows, err := r.db.Query(ctx, `
		SELECT $2 AS month_jst,
		       l.purpose,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= $3
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < $4
		GROUP BY 1,2
		ORDER BY estimated_cost_usd DESC, calls DESC, purpose ASC`, userID, monthKey, monthStart, nextMonthStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsagePurposeMonthSummary
	for rows.Next() {
		var v LLMUsagePurposeMonthSummary
		if err := rows.Scan(
			&v.MonthJST, &v.Purpose, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func ParseMonthJST(month string) (time.Time, error) {
	loc, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		loc = time.FixedZone("JST", 9*60*60)
	}
	parsed, err := time.ParseInLocation("2006-01", strings.TrimSpace(month), loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid month")
	}
	return time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, loc), nil
}

func (r *LLMUsageLogRepo) AnalysisSummaryByUser(ctx context.Context, userID string, days int) ([]LLMUsageAnalysisSummary, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	rows, err := r.db.Query(ctx, `
		WITH bounds AS (
			SELECT
				date_trunc('day', NOW() AT TIME ZONE 'Asia/Tokyo') - (($2::int - 1) * INTERVAL '1 day') AS since_jst,
				date_trunc('day', NOW() AT TIME ZONE 'Asia/Tokyo') + INTERVAL '1 day' AS until_jst
		)
		SELECT l.provider,
		       l.model,
		       l.purpose,
		       l.pricing_source,
		       COUNT(*)::int AS calls,
		       COALESCE(SUM(l.input_tokens),0)::bigint AS input_tokens,
		       COALESCE(SUM(l.output_tokens),0)::bigint AS output_tokens,
		       COALESCE(SUM(l.cache_creation_input_tokens),0)::bigint AS cache_creation_input_tokens,
		       COALESCE(SUM(l.cache_read_input_tokens),0)::bigint AS cache_read_input_tokens,
		       COALESCE(SUM(l.estimated_cost_usd),0)::double precision AS estimated_cost_usd
		FROM llm_usage_logs l
		CROSS JOIN bounds b
		WHERE l.user_id = $1
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') >= b.since_jst
		  AND (l.created_at AT TIME ZONE 'Asia/Tokyo') < b.until_jst
		GROUP BY l.provider, l.model, l.purpose, l.pricing_source
		ORDER BY estimated_cost_usd DESC, calls DESC, provider ASC, model ASC, purpose ASC`, userID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LLMUsageAnalysisSummary
	for rows.Next() {
		var v LLMUsageAnalysisSummary
		if err := rows.Scan(
			&v.Provider, &v.Model, &v.Purpose, &v.PricingSource, &v.Calls,
			&v.InputTokens, &v.OutputTokens, &v.CacheCreationInputTokens,
			&v.CacheReadInputTokens, &v.EstimatedCostUSD,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
