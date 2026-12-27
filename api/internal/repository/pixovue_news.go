package repository

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"time"
)

type PixovueNewsRepo struct{ db *pgxpool.Pool }

func NewPixovueNewsRepo(db *pgxpool.Pool) *PixovueNewsRepo { return &PixovueNewsRepo{db: db} }

type PixovueNewsItem struct {
	ID              string     `json:"id"`
	Title           string     `json:"title"`
	Summary         string     `json:"summary"`
	SummaryComplete bool       `json:"summary_complete,omitempty"`
	Publisher       string     `json:"publisher"`
	PublishedAt     *time.Time `json:"published_at"`
	IngestedAt      time.Time  `json:"ingested_at"`
}

func (r *PixovueNewsRepo) LatestNews(ctx context.Context, userID string, now time.Time, fullSummary bool) ([]PixovueNewsItem, error) {
	rows, err := r.db.Query(ctx, `SELECT i.id::text,
        left(COALESCE(NULLIF(sm.translated_title, ''), i.title), 192),
        CASE WHEN $4 THEN sm.summary ELSE left(sm.summary, 512) END, left(s.title, 96), i.published_at, i.created_at
        FROM items i JOIN sources s ON s.id = i.source_id
        JOIN item_summaries sm ON sm.item_id = i.id
        WHERE s.user_id=$1 AND i.deleted_at IS NULL AND i.status='summarized'
          AND i.created_at >= $2 AND i.created_at <= $3
          AND NULLIF(BTRIM(COALESCE(NULLIF(sm.translated_title, ''), i.title)), '') IS NOT NULL
          AND NULLIF(BTRIM(sm.summary), '') IS NOT NULL AND NULLIF(BTRIM(s.title), '') IS NOT NULL
          AND (NOT $4 OR char_length(sm.summary) <= 4096)
        ORDER BY i.created_at DESC, i.id DESC LIMIT 10`, userID, now.Add(-24*time.Hour), now, fullSummary)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]PixovueNewsItem, 0, 10)
	for rows.Next() {
		var item PixovueNewsItem
		if err := rows.Scan(&item.ID, &item.Title, &item.Summary, &item.Publisher, &item.PublishedAt, &item.IngestedAt); err != nil {
			return nil, err
		}
		item.SummaryComplete = fullSummary
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *PixovueNewsRepo) ReplaceToken(ctx context.Context, userID string, tokenHash []byte, lastFour string) (PixovueTokenStatus, error) {
	var status PixovueTokenStatus
	err := r.db.QueryRow(ctx, `
		INSERT INTO pixovue_news_tokens(user_id, token_hash, last_four)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET token_hash = EXCLUDED.token_hash, last_four = EXCLUDED.last_four, created_at = NOW()
		RETURNING last_four, created_at`, userID, tokenHash, lastFour).Scan(&status.LastFour, &status.CreatedAt)
	return status, err
}

func (r *PixovueNewsRepo) TokenStatus(ctx context.Context, userID string) (*PixovueTokenStatus, error) {
	var status PixovueTokenStatus
	err := r.db.QueryRow(ctx, `SELECT last_four, created_at FROM pixovue_news_tokens WHERE user_id=$1`, userID).
		Scan(&status.LastFour, &status.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &status, nil
}

func (r *PixovueNewsRepo) RevokeToken(ctx context.Context, userID string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM pixovue_news_tokens WHERE user_id=$1`, userID)
	return err
}

func (r *PixovueNewsRepo) UserIDForTokenHash(ctx context.Context, tokenHash []byte) (string, error) {
	var userID string
	err := r.db.QueryRow(ctx, `SELECT user_id::text FROM pixovue_news_tokens WHERE token_hash=$1`, tokenHash).Scan(&userID)
	return userID, err
}
