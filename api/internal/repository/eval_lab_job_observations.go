package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	evalLabJobWriteTimeout     = 700 * time.Millisecond
	evalLabJobRetention        = 90 * 24 * time.Hour
	evalLabJobWriteBackoff     = 30 * time.Second
	evalLabFinishWriteAttempts = 2
)

var (
	evalLabRevisionSHA   = regexp.MustCompile(`^[a-f0-9]{40}$`)
	evalLabJobErrorCodes = []string{
		"queue_daily_failed", "queue_processing_failed", "signal_backfill_failed",
		"change_detection_failed", "article_cost_failed", "delivery_retry", "delivery_failed",
		"delivery_finalize_failed", "shadow_evaluation_failed", "shadow_persistence_failed",
		"unknown", "app_url_unavailable", "channel_unavailable", "recipient_lookup_failed", "invalid_delivery",
		"provider_rate_limited", "provider_unavailable", "provider_authentication", "provider_rejected", "provider_timeout", "invalid_provider_response",
		"shadow_timeout", "shadow_rate_limited", "shadow_provider_authentication", "shadow_provider_unavailable",
		"shadow_provider_rejected", "shadow_transport_error", "shadow_configuration_error", "shadow_provider_error",
		"shadow_schema_invalid", "shadow_canceled", "shadow_failure_unknown", "shadow_persistence_database_error", "shadow_key_lookup_failed",
	}
)

type EvalLabJobObservationRepo struct {
	db       *pgxpool.Pool
	revision string
	disabled bool
	resumeAt atomic.Int64
}

type EvalLabJobInvocation struct {
	JobName       string
	RunID         string
	Segment       string
	Attempt       int
	ScheduledSlot *time.Time
	StartedAt     time.Time
}

func NewEvalLabJobObservationRepo(db *pgxpool.Pool) *EvalLabJobObservationRepo {
	revision := strings.ToLower(strings.TrimSpace(os.Getenv("APP_COMMIT_SHA")))
	if !evalLabRevisionSHA.MatchString(revision) {
		revision = ""
	}
	disabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("EVAL_LAB_JOB_TELEMETRY_DISABLED")))
	return &EvalLabJobObservationRepo{db: db, revision: revision, disabled: disabled}
}

func (r *EvalLabJobObservationRepo) Enabled() bool {
	return !r.disabled && time.Now().UnixNano() >= r.resumeAt.Load()
}

func (r *EvalLabJobObservationRepo) backoff(ctx context.Context, inv EvalLabJobInvocation, runKey, operation string, err error) {
	if ctx.Err() == nil {
		r.resumeAt.Store(time.Now().Add(evalLabJobWriteBackoff).UnixNano())
		attrs := []any{"job", inv.JobName, "operation", operation, "run_key", runKey, "segment", inv.Segment, "attempt", inv.Attempt, "revision", r.revision}
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &pgErr):
			attrs = append(attrs, "sqlstate", pgErr.Code, "constraint", pgErr.ConstraintName)
		case errors.Is(err, context.DeadlineExceeded):
			attrs = append(attrs, "error_kind", "timeout")
		case errors.Is(err, context.Canceled):
			attrs = append(attrs, "error_kind", "canceled")
		default:
			attrs = append(attrs, "error_kind", "database_write_failed")
		}
		// Never log database error messages: constraint details can contain row data.
		slog.Warn("Evaluation Lab job observation write unavailable", attrs...)
	}
}

// Start writes a best-effort receipt for a tenant whose participation has
// already been established. The returned function can finish that receipt
// once. Retries use separate attempts and never overwrite prior outcomes.
func (r *EvalLabJobObservationRepo) Start(ctx context.Context, user string, inv EvalLabJobInvocation, planned int) func(string, int, int, int, ...string) {
	return r.start(ctx, user, "", inv, planned)
}

// StartForItem confirms current tenant ownership inside the insert for work
// identified by event data.
func (r *EvalLabJobObservationRepo) StartForItem(ctx context.Context, user, item string, inv EvalLabJobInvocation, planned int) func(string, int, int, int, ...string) {
	if _, err := uuid.Parse(item); err != nil {
		return discardEvalLabJobObservation
	}
	return r.start(ctx, user, item, inv, planned)
}

func discardEvalLabJobObservation(string, int, int, int, ...string) {}

func validEvalLabJobInvocation(inv EvalLabJobInvocation) bool {
	return inv.JobName != "" && ValidEvalLabAuditJobName(inv.JobName) &&
		inv.RunID != "" && len(inv.RunID) <= 256 && len(inv.Segment) <= 64 &&
		inv.Attempt >= 0
}

func evalLabObservationRunKey(user string, inv EvalLabJobInvocation) string {
	key := sha256.Sum256([]byte(strings.Join([]string{user, inv.RunID, inv.Segment}, "\x00")))
	return hex.EncodeToString(key[:])
}

func (r *EvalLabJobObservationRepo) start(ctx context.Context, user, item string, inv EvalLabJobInvocation, planned int) func(string, int, int, int, ...string) {
	if !r.Enabled() || !validEvalLabJobInvocation(inv) || planned < 0 || ctx.Err() != nil {
		return discardEvalLabJobObservation
	}
	if _, err := uuid.Parse(user); err != nil {
		return discardEvalLabJobObservation
	}
	runKey := evalLabObservationRunKey(user, inv)
	var startedAt *time.Time
	if !inv.StartedAt.IsZero() {
		startedAt = &inv.StartedAt
	}
	qctx, cancel := context.WithTimeout(ctx, evalLabJobWriteTimeout)
	inserted, err := r.db.Exec(qctx, `
		INSERT INTO eval_lab_job_observations(user_id,job_name,scheduled_slot,run_key,attempt,started_at,status,planned_targets,revision)
		SELECT $1::uuid,$2,$3,$4,$5,least(COALESCE($9::timestamptz,clock_timestamp()),clock_timestamp()),'running',$6,NULLIF($7,'')
		WHERE NULLIF($8::text,'') IS NULL OR EXISTS (
		  SELECT 1 FROM items i JOIN sources s ON s.id=i.source_id WHERE i.id=NULLIF($8,'')::uuid AND s.user_id=$1
		)
		ON CONFLICT(user_id,job_name,run_key,attempt) DO NOTHING`, user, inv.JobName, inv.ScheduledSlot, runKey,
		inv.Attempt, planned, r.revision, item, startedAt)
	cancel()
	if err != nil {
		r.backoff(ctx, inv, runKey, "start", err)
		return discardEvalLabJobObservation
	}
	if inserted.RowsAffected() == 0 {
		return discardEvalLabJobObservation
	}
	return func(status string, processed, succeeded, failed int, codes ...string) {
		r.finish(ctx, user, item, inv, planned, "direct", status, processed, succeeded, failed, codes...)
	}
}

// ConfirmShadowRequest finishes an existing request receipt from an immutable
// completed durable step result. It neither starts a new receipt nor calls the
// provider. The original transport/application attempt is carried by that step.
func (r *EvalLabJobObservationRepo) ConfirmShadowRequest(ctx context.Context, user, item string, inv EvalLabJobInvocation, status string, processed, succeeded, failed int, codes ...string) {
	if r.disabled || inv.JobName != auditD1ShadowJob || inv.Segment != "request" || !validEvalLabJobInvocation(inv) {
		return
	}
	if _, err := uuid.Parse(user); err != nil {
		return
	}
	if _, err := uuid.Parse(item); err != nil {
		return
	}
	r.finish(ctx, user, item, inv, 1, "durable_step_result", status, processed, succeeded, failed, codes...)
}

func (r *EvalLabJobObservationRepo) finish(ctx context.Context, user, item string, inv EvalLabJobInvocation, planned int, source, status string, processed, succeeded, failed int, codes ...string) {
	runKey := evalLabObservationRunKey(user, inv)
	if !slices.Contains([]string{"succeeded", "noop", "partial", "failed"}, status) ||
		processed < 0 || processed > planned || succeeded < 0 || failed < 0 || succeeded+failed > processed {
		slog.Warn("Evaluation Lab invalid job observation outcome", "job", inv.JobName)
		return
	}
	known := make([]string, 0, len(evalLabJobErrorCodes))
	for _, code := range evalLabJobErrorCodes {
		if inv.JobName == "deliver-evaluation-lab-alerts" {
			// Each failed delivery attempt contributes one cause, even when several
			// attempts in this job invocation have the same failure code.
			for _, observed := range codes {
				if observed == code {
					known = append(known, code)
				}
			}
		} else if slices.Contains(codes, code) {
			known = append(known, code)
		}
	}
	finishCtx := context.WithoutCancel(ctx)
	err := retryEvalLabObservationFinish(finishCtx, evalLabFinishWriteAttempts, func(attemptCtx context.Context) error {
		fctx, finish := context.WithTimeout(attemptCtx, evalLabJobWriteTimeout)
		defer finish()
		_, err := r.db.Exec(fctx, `
			UPDATE eval_lab_job_observations
			SET status=$5,finished_at=clock_timestamp(),processed_targets=$6,
			    succeeded_targets=$7,failed_targets=$8,error_codes=$9,finish_source=$11
			WHERE user_id=$1 AND job_name=$2 AND run_key=$3 AND attempt=$4 AND status='running'
			  AND (NULLIF($10::text,'') IS NULL OR EXISTS (
			    SELECT 1 FROM items i JOIN sources s ON s.id=i.source_id WHERE i.id=NULLIF($10,'')::uuid AND s.user_id=$1
			  ))`, user, inv.JobName, runKey, inv.Attempt, status, processed, succeeded, failed, known, item, source)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		r.backoff(finishCtx, inv, runKey, "finish", err)
	}
}

// Finish updates are idempotent and best-effort. Retry once for a transient
// receipt write failure; never retry the underlying job or its evaluation.
func retryEvalLabObservationFinish(ctx context.Context, maxAttempts int, update func(context.Context) error) error {
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err = update(ctx); err == nil {
			return nil
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23") {
			// Retrying an integrity constraint failure cannot repair the input.
			return err
		}
	}
	return err
}

// ObserveIdle samples known, configured tenants at most once per hour when the
// caller successfully completed its whole scan without selecting any work.
// Each receipt uses the real invocation's slot rather than a synthetic success.
func (r *EvalLabJobObservationRepo) ObserveIdle(ctx context.Context, inv EvalLabJobInvocation) {
	if !r.Enabled() || ctx.Err() != nil || !validEvalLabJobInvocation(inv) || inv.ScheduledSlot == nil {
		return
	}
	var scope string
	switch inv.JobName {
	case auditProcessJob:
		scope = "SELECT user_id FROM eval_schedules WHERE enabled AND dataset_version_id IS NOT NULL"
	case auditDeliveryJob:
		scope = "SELECT user_id FROM eval_lab_alert_channel_settings WHERE email_enabled_at IS NOT NULL OR push_enabled_at IS NOT NULL"
	default:
		return
	}
	// The hourly uniqueness constraint also prevents duplicate idle receipts
	// under concurrency while preserving the sampled invocation's identity.
	hour := inv.ScheduledSlot.UTC().Truncate(time.Hour)
	var startedAt *time.Time
	if !inv.StartedAt.IsZero() {
		startedAt = &inv.StartedAt
	}
	qctx, cancel := context.WithTimeout(ctx, evalLabJobWriteTimeout)
	defer cancel()
	if _, err := r.db.Exec(qctx, `
		WITH scoped AS (`+scope+`), receipt AS (SELECT clock_timestamp() AS received_at)
		INSERT INTO eval_lab_job_observations
			(user_id,job_name,scheduled_slot,idle_bucket,run_key,attempt,started_at,finished_at,status,planned_targets,revision)
		SELECT scoped.user_id,$1,$2,$3,encode(digest(scoped.user_id::text || ':idle:' || $6::text,'sha256'),'hex'),
		       $4,least(coalesce($7::timestamptz,received_at),received_at),received_at,'noop',0,NULLIF($5,'')
		FROM scoped CROSS JOIN receipt
		WHERE NOT EXISTS (
		  SELECT 1 FROM eval_lab_job_observations o
		  WHERE o.user_id=scoped.user_id AND o.job_name=$1 AND o.idle_bucket=$3
		)
		ON CONFLICT DO NOTHING`,
		inv.JobName, inv.ScheduledSlot, hour, inv.Attempt, r.revision, inv.RunID, startedAt); err != nil {
		r.backoff(ctx, inv, "", "idle", err)
	}
}

// Prune is called from an existing daily function. Each batch and the total
// time are bounded so telemetry retention cannot block production processing.
func (r *EvalLabJobObservationRepo) Prune(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cutoff := time.Now().Add(-evalLabJobRetention)
	// Individual detector receipts share the existing 90-day observation
	// policy. Bound the cleanup independently of the larger job receipt table.
	if _, err := r.db.Exec(qctx, `DELETE FROM eval_detector_check_receipts
		WHERE id IN (SELECT id FROM eval_detector_check_receipts WHERE completed_at<$1 ORDER BY completed_at LIMIT 10000)`, cutoff); err != nil {
		slog.Warn("Evaluation Lab detector check retention unavailable")
	}
	for range 8 {
		result, err := r.db.Exec(qctx, `
			DELETE FROM eval_lab_job_observations
			WHERE id IN (SELECT id FROM eval_lab_job_observations WHERE started_at<$1 ORDER BY started_at LIMIT 10000)`, cutoff)
		if err != nil {
			slog.Warn("Evaluation Lab job observation retention unavailable")
			return
		}
		if result.RowsAffected() < 10000 {
			return
		}
	}
}
