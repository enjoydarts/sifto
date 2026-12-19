package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PixovueIntegrationRepo struct{ db *pgxpool.Pool }

func NewPixovueIntegrationRepo(db *pgxpool.Pool) *PixovueIntegrationRepo {
	return &PixovueIntegrationRepo{db: db}
}

type PixovueTokenStatus struct {
	LastFour  string    `json:"last_four"`
	CreatedAt time.Time `json:"created_at"`
}

type PixovueUsageSummary struct {
	Calls            int64   `json:"calls"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
}

type PixovueProcessingSummary struct {
	ArticlesCreated    int64 `json:"articles_created"`
	ArticlesSummarized int64 `json:"articles_summarized"`
}

func (r *LLMUsageLogRepo) PixovueProcessingSummary(ctx context.Context, userID string, since, until time.Time) (PixovueProcessingSummary, error) {
	var summary PixovueProcessingSummary
	err := r.db.QueryRow(ctx, `
		SELECT
		  (SELECT COUNT(*) FROM items i JOIN sources s ON s.id=i.source_id
		   WHERE s.user_id=$1 AND i.deleted_at IS NULL AND i.created_at >= $2 AND i.created_at < $3),
		  (SELECT COUNT(*) FROM item_summaries sm JOIN items i ON i.id=sm.item_id JOIN sources s ON s.id=i.source_id
		   WHERE s.user_id=$1 AND i.deleted_at IS NULL AND sm.summarized_at >= $2 AND sm.summarized_at < $3)`,
		userID, since, until).Scan(&summary.ArticlesCreated, &summary.ArticlesSummarized)
	return summary, err
}

func (r *LLMUsageLogRepo) PixovueQualitySummary(ctx context.Context, userID string, since, until time.Time) ([]MCPQualityMetrics, error) {
	rows, err := r.db.Query(ctx, `
		SELECT q.kind, q.provider, q.model,
		       COUNT(*)::bigint AS evaluations,
		       COUNT(DISTINCT q.item_id)::bigint AS articles,
		       COUNT(*) FILTER (WHERE q.decision='accepted')::bigint AS accepted,
		       COUNT(*) FILTER (WHERE q.decision='escalated')::bigint AS escalated,
		       COUNT(*) FILTER (WHERE q.decision='error')::bigint AS errors,
		       (COUNT(*) FILTER (WHERE q.decision='accepted') * 100.0 / NULLIF(COUNT(*),0))::double precision AS accepted_rate_pct,
		       (COUNT(*) FILTER (WHERE q.decision='escalated') * 100.0 / NULLIF(COUNT(*),0))::double precision AS escalated_rate_pct,
		       (COUNT(*) FILTER (WHERE q.decision='error') * 100.0 / NULLIF(COUNT(*),0))::double precision AS error_rate_pct
		FROM item_quality_evaluations q
		JOIN items i ON i.id=q.item_id
		JOIN sources s ON s.id=i.source_id
		WHERE s.user_id=$1 AND i.deleted_at IS NULL AND q.created_at >= $2 AND q.created_at < $3
		GROUP BY q.kind,q.provider,q.model ORDER BY q.kind,q.provider,q.model`, userID, since, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]MCPQualityMetrics, 0)
	for rows.Next() {
		var item MCPQualityMetrics
		if err := rows.Scan(&item.Kind, &item.Provider, &item.Model, &item.Evaluations, &item.Articles,
			&item.Accepted, &item.Escalated, &item.Errors, &item.AcceptedRatePct, &item.EscalatedRatePct, &item.ErrorRatePct); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (r *LLMUsageLogRepo) UsageSummary(ctx context.Context, userID string, since, until time.Time) (PixovueUsageSummary, error) {
	var summary PixovueUsageSummary
	err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)::bigint, COALESCE(SUM(estimated_cost_usd), 0)::double precision
		FROM llm_usage_logs
		WHERE user_id=$1 AND created_at >= $2 AND created_at < $3`, userID, since, until).
		Scan(&summary.Calls, &summary.EstimatedCostUSD)
	return summary, err
}

func (r *PixovueIntegrationRepo) ReplaceToken(ctx context.Context, userID string, tokenHash []byte, lastFour string) (PixovueTokenStatus, error) {
	var status PixovueTokenStatus
	err := r.db.QueryRow(ctx, `
		INSERT INTO pixovue_integration_tokens(user_id, token_hash, last_four)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET token_hash = EXCLUDED.token_hash, last_four = EXCLUDED.last_four, created_at = NOW()
		RETURNING last_four, created_at`, userID, tokenHash, lastFour).Scan(&status.LastFour, &status.CreatedAt)
	return status, err
}

func (r *PixovueIntegrationRepo) TokenStatus(ctx context.Context, userID string) (*PixovueTokenStatus, error) {
	var status PixovueTokenStatus
	err := r.db.QueryRow(ctx, `SELECT last_four, created_at FROM pixovue_integration_tokens WHERE user_id=$1`, userID).
		Scan(&status.LastFour, &status.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &status, nil
}

func (r *PixovueIntegrationRepo) RevokeToken(ctx context.Context, userID string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM pixovue_integration_tokens WHERE user_id=$1`, userID)
	return err
}

func (r *PixovueIntegrationRepo) UserIDForTokenHash(ctx context.Context, tokenHash []byte) (string, error) {
	var userID string
	err := r.db.QueryRow(ctx, `SELECT user_id::text FROM pixovue_integration_tokens WHERE token_hash=$1`, tokenHash).Scan(&userID)
	return userID, err
}
