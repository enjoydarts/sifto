package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrOtariCredentialChanged = errors.New("Otari credential changed during model sync")

type OtariModelRepo struct{ db *pgxpool.Pool }

func NewOtariModelRepo(db *pgxpool.Pool) *OtariModelRepo { return &OtariModelRepo{db: db} }

type OtariSnapshot struct {
	Models            json.RawMessage
	FetchedAt         time.Time
	RecentChanges     json.RawMessage
	ChangesDetectedAt *time.Time
}

type OtariModelNotification struct {
	ID          string
	Changes     json.RawMessage
	PushSentAt  *time.Time
	EmailSentAt *time.Time
}

func otariCredentialFingerprint(encryptedKey string) string {
	digest := sha256.Sum256([]byte(encryptedKey))
	return hex.EncodeToString(digest[:])
}

func (r *OtariModelRepo) ListUserIDsWithOtariKey(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT user_id::text FROM user_settings WHERE otari_api_key_enc IS NOT NULL AND otari_api_key_enc <> '' ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *OtariModelRepo) GetSnapshot(ctx context.Context, userID, encryptedKey string) (*OtariSnapshot, error) {
	return getOtariSnapshot(r.db.QueryRow(ctx, `
		SELECT models, fetched_at, recent_changes, changes_detected_at
		FROM otari_model_snapshots
		WHERE user_id = $1 AND credential_fingerprint = $2
	`, userID, otariCredentialFingerprint(encryptedKey)))
}

func getOtariSnapshot(row pgx.Row) (*OtariSnapshot, error) {
	var value OtariSnapshot
	err := row.Scan(&value.Models, &value.FetchedAt, &value.RecentChanges, &value.ChangesDetectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &value, err
}

// SaveSnapshot stores a successful fetch and queues its changes in the same
// transaction. Locking the settings row serializes two refreshes and rotations.
func (r *OtariModelRepo) SaveSnapshot(ctx context.Context, userID, encryptedKey string, fetchedAt time.Time, models json.RawMessage, compare func(json.RawMessage) (json.RawMessage, error)) (*OtariSnapshot, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var storedKey *string
	err = tx.QueryRow(ctx, `SELECT otari_api_key_enc FROM user_settings WHERE user_id = $1 FOR UPDATE`, userID).Scan(&storedKey)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (storedKey == nil || *storedKey != encryptedKey)) {
		return nil, ErrOtariCredentialChanged
	}
	if err != nil {
		return nil, err
	}
	fingerprint := otariCredentialFingerprint(encryptedKey)
	previous, err := getOtariSnapshot(tx.QueryRow(ctx, `
		SELECT models, fetched_at, recent_changes, changes_detected_at
		FROM otari_model_snapshots
		WHERE user_id = $1 AND credential_fingerprint = $2
	`, userID, fingerprint))
	if err != nil {
		return nil, err
	}
	if previous != nil && !fetchedAt.After(previous.FetchedAt) {
		return previous, nil
	}
	recentChanges := json.RawMessage("[]")
	var detectedAt *time.Time
	if previous != nil {
		recentChanges, detectedAt = previous.RecentChanges, previous.ChangesDetectedAt
		changes, err := compare(previous.Models)
		if err != nil {
			return nil, err
		}
		if len(changes) > 0 {
			recentChanges, detectedAt = changes, &fetchedAt
			if _, err := tx.Exec(ctx, `
				INSERT INTO otari_model_notifications (user_id, credential_fingerprint, changes, detected_at)
				VALUES ($1, $2, $3, $4)
			`, userID, fingerprint, changes, fetchedAt); err != nil {
				return nil, err
			}
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO otari_model_snapshots (user_id, credential_fingerprint, models, fetched_at, recent_changes, changes_detected_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (user_id) DO UPDATE
		SET credential_fingerprint = EXCLUDED.credential_fingerprint, models = EXCLUDED.models, fetched_at = EXCLUDED.fetched_at,
		    recent_changes = EXCLUDED.recent_changes, changes_detected_at = EXCLUDED.changes_detected_at
	`, userID, fingerprint, models, fetchedAt, recentChanges, detectedAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &OtariSnapshot{Models: models, FetchedAt: fetchedAt, RecentChanges: recentChanges, ChangesDetectedAt: detectedAt}, nil
}

func (r *OtariModelRepo) ListPendingNotifications(ctx context.Context, userID, encryptedKey string, push, email bool) ([]OtariModelNotification, error) {
	rows, err := r.db.Query(ctx, `
		SELECT n.id::text, n.changes, n.push_sent_at, n.email_sent_at
		FROM otari_model_notifications n
		JOIN user_settings s ON s.user_id = n.user_id
		WHERE n.user_id = $1 AND n.credential_fingerprint = $2 AND s.otari_api_key_enc = $3
		  AND (($4 AND n.push_sent_at IS NULL) OR ($5 AND n.email_sent_at IS NULL))
		ORDER BY n.detected_at, n.id
		LIMIT 30
	`, userID, otariCredentialFingerprint(encryptedKey), encryptedKey, push, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OtariModelNotification, 0)
	for rows.Next() {
		var item OtariModelNotification
		if err := rows.Scan(&item.ID, &item.Changes, &item.PushSentAt, &item.EmailSentAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *OtariModelRepo) MarkNotificationDelivered(ctx context.Context, id string, push bool) error {
	_, err := r.db.Exec(ctx, `
		UPDATE otari_model_notifications
		SET push_sent_at = CASE WHEN $2 THEN COALESCE(push_sent_at, NOW()) ELSE push_sent_at END,
		    email_sent_at = CASE WHEN $2 THEN email_sent_at ELSE COALESCE(email_sent_at, NOW()) END
		WHERE id = $1
	`, id, push)
	return err
}
