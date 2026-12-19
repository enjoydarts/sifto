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
