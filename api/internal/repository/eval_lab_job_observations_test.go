package repository

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRetryEvalLabObservationFinishIsBoundedAndIdempotent(t *testing.T) {
	attempts := 0
	err := retryEvalLabObservationFinish(context.Background(), 2, func(context.Context) error {
		attempts++
		if attempts == 1 {
			return errors.New("transient finish write error")
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("finish should recover after one bounded retry: attempts=%d err=%v", attempts, err)
	}
	attempts = 0
	err = retryEvalLabObservationFinish(context.Background(), 2, func(context.Context) error {
		attempts++
		return errors.New("persistent finish write error")
	})
	if err == nil || attempts != 2 {
		t.Fatalf("persistent failure should stop after the configured limit: attempts=%d err=%v", attempts, err)
	}
}

func TestEvalLabJobObservationWriters(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL must identify a disposable local database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	owner, other := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO users(id,email) VALUES($1,$3),($2,$4)",
		owner, other, owner+"@obs.test", other+"@obs.test"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id=ANY($1::uuid[])", []string{owner, other})
	}()
	if _, err := pool.Exec(ctx, "INSERT INTO eval_lab_alert_channel_settings(user_id,push_enabled_at) VALUES($1,now()),($2,NULL)", owner, other); err != nil {
		t.Fatal(err)
	}
	source, item := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, "INSERT INTO sources(id,user_id,url,type,title) VALUES($1,$2,$3,'rss','Fixture')", source, owner, "https://obs.test/feed/"+source); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO items(id,source_id,url,status) VALUES($1,$2,$3,'fetched')", item, source, "https://obs.test/item/"+item); err != nil {
		t.Fatal(err)
	}

	t.Setenv("APP_COMMIT_SHA", strings.Repeat("a", 40))
	t.Setenv("EVAL_LAB_JOB_TELEMETRY_DISABLED", "false")
	store := NewEvalLabJobObservationRepo(pool)
	at := time.Now().UTC().Truncate(5 * time.Minute)
	inv := EvalLabJobInvocation{JobName: auditQueueJob, RunID: "scheduler-private-id", ScheduledSlot: &at,
		StartedAt: at.Add(-time.Second)}
	finish := store.Start(ctx, owner, inv, 2)
	finish("failed", 2, 0, 2, "private-error-body", "queue_daily_failed", "queue_daily_failed")
	finish("succeeded", 2, 2, 0)
	store.Start(ctx, owner, inv, 2)("succeeded", 2, 2, 0)
	inv.Attempt++
	store.Start(ctx, owner, inv, 2)("succeeded", 2, 2, 0)
	var attempts, safeCodes, successes int
	var startRecorded bool
	err = pool.QueryRow(ctx, `
		SELECT count(*),count(*) FILTER (WHERE attempt=0 AND status='failed' AND error_codes=ARRAY['queue_daily_failed']::text[]),
		       count(*) FILTER (WHERE attempt=1 AND status='succeeded' AND succeeded_targets=2),
		       bool_and(started_at=$3 AND scheduled_slot=$4 AND revision=$5 AND run_key !~ 'scheduler')
		FROM eval_lab_job_observations WHERE user_id=$1 AND job_name=$2`,
		owner, auditQueueJob, inv.StartedAt, at, strings.Repeat("a", 40)).Scan(&attempts, &safeCodes, &successes, &startRecorded)
	if err != nil || attempts != 2 || safeCodes != 1 || successes != 1 || !startRecorded {
		t.Fatalf("retry history lost or exposed a private field: %d %d %d %v %v", attempts, safeCodes, successes, startRecorded, err)
	}

	event := EvalLabJobInvocation{JobName: auditD1ShadowJob, RunID: "event-identity", Segment: "request-1"}
	store.StartForItem(ctx, other, item, event, 1)("succeeded", 1, 1, 0)
	store.StartForItem(ctx, owner, item, event, 1)("noop", 1, 0, 0)
	idle := EvalLabJobInvocation{JobName: auditDeliveryJob, RunID: "actual-first", Attempt: 1, ScheduledSlot: &at}
	store.ObserveIdle(ctx, idle)
	idle.RunID = "actual-second"
	store.ObserveIdle(ctx, idle)
	t.Setenv("EVAL_LAB_JOB_TELEMETRY_DISABLED", "true")
	stopped := NewEvalLabJobObservationRepo(pool)
	inv.Attempt++
	stopped.Start(ctx, owner, inv, 2)("succeeded", 2, 2, 0)
	var ownShadow, idleCount, foreignCount, queueCount int
	err = pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE user_id=$1 AND job_name=$3 AND status='noop' AND scheduled_slot IS NULL),
		       count(*) FILTER (WHERE user_id=$1 AND job_name=$4 AND status='noop' AND scheduled_slot=$5
		           AND attempt=1 AND idle_bucket IS NOT NULL),
		       count(*) FILTER (WHERE user_id=$2),
		       count(*) FILTER (WHERE user_id=$1 AND job_name=$6)
		FROM eval_lab_job_observations WHERE user_id IN ($1,$2)`,
		owner, other, auditD1ShadowJob, auditDeliveryJob, at, auditQueueJob).Scan(&ownShadow, &idleCount, &foreignCount, &queueCount)
	if err != nil || ownShadow != 1 || idleCount != 1 || foreignCount != 0 || queueCount != 2 {
		t.Fatalf("invalid scope, idle sampling or disabled recording: %d %d %d %d %v", ownShadow, idleCount, foreignCount, queueCount, err)
	}
}
