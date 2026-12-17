package inngest

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEvalLabAlertDeliveryOutboxWithMockProviders(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	user, other := uuid.NewString(), uuid.NewString()
	email := user + "@eval-alert.test"
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2),($3,$4)`, user, email, other, other+"@eval-alert.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1 OR id=$2`, user, other) })
	if _, err := pool.Exec(ctx, `INSERT INTO user_identities(user_id,provider,provider_user_id,email) VALUES($1,'clerk',$2,$3)`, user, "fixture-"+user, email); err != nil {
		t.Fatal(err)
	}
	repo := repository.NewEvalLabAlertDeliveryRepo(pool)
	insertAlert := func(owner string, seen time.Time) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO eval_change_points (id,user_id,signal_source,series_key,metric_key,detector_version,
			algorithm,direction,suspected_start_day,detected_at,pre_rate,post_rate,delta_pp,sample_count,evidence_snapshot,dedupe_key)
			VALUES($1,$2,'production','fixture','pass_rate_large_shift','v1','step','down','2026-11-21',$3,.9,.6,-30,150,
			'{"severity":"critical","observed_local_date":"2026-11-21"}'::jsonb,$4)`, id, owner, seen, "fixture-"+id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := insertAlert(user, time.Now().Add(-time.Hour))
	initial, err := repo.GetEvalLabAlertChannelSettings(ctx, user)
	if err != nil || initial.EmailEnabledAt != nil || initial.PushEnabledAt != nil {
		t.Fatalf("channels must start disabled: %+v %v", initial, err)
	}
	for _, channel := range []string{"email", "push"} {
		if _, err := repo.SetEvalLabAlertChannel(ctx, user, channel, true); err != nil {
			t.Fatal(err)
		}
	}
	newID := insertAlert(user, time.Now())
	insertAlert(other, time.Now())
	var firstKey, firstText string
	var emailCalls, pushCalls int
	dispatcher := evalLabAlertDispatcher{
		store: repo, admins: service.NewPromptAdminAuthService([]string{email}), url: "https://sifto.example.test/eval-lab",
		mail: evalLabAlertMailerFunc(func(_ context.Context, to, _ string, text, key string) (string, error) {
			if to != email {
				t.Fatal("email dispatch must use the verified recipient in its tenant")
			}
			emailCalls++
			if emailCalls == 1 {
				firstKey, firstText = key, text
				return "", &service.EvalLabDeliveryError{Code: "provider_unavailable", Retry: true}
			}
			if firstKey != key || firstText != text {
				t.Fatal("retry changed the provider key or immutable alert snapshot")
			}
			return "fixture-mail-ref", nil
		}),
		push: evalLabAlertPusherFunc(func(_ context.Context, to, _, _, _, _ string) (*service.OneSignalSendResult, error) {
			if to != email {
				t.Fatal("Push dispatch must use the verified identity in its tenant")
			}
			pushCalls++
			return &service.OneSignalSendResult{ID: "fixture-push-ref"}, nil
		}),
	}
	now := time.Now()
	t.Setenv("EVAL_LAB_JOB_TELEMETRY_DISABLED", "false")
	observations := repository.NewEvalLabJobObservationRepo(pool)
	invocation := repository.EvalLabJobInvocation{JobName: "deliver-evaluation-lab-alerts", RunID: uuid.NewString(), Segment: "dispatch"}
	if summary, err := dispatcher.runObserved(ctx, now, repo, observations, invocation); err != nil || summary.Queued != 2 || summary.Accepted != 1 || summary.Retried != 1 {
		t.Fatalf("initial dispatch: %+v %v", summary, err)
	}
	var observed, partial, otherObserved int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE user_id=$1),
			count(*) FILTER (WHERE user_id=$1 AND status='partial' AND succeeded_targets=1 AND failed_targets=1 AND error_codes=ARRAY['delivery_retry']::text[]),
			count(*) FILTER (WHERE user_id=$2)
		FROM eval_lab_job_observations WHERE user_id IN ($1,$2) AND job_name='deliver-evaluation-lab-alerts'`, user, other).
		Scan(&observed, &partial, &otherObserved); err != nil || observed != 2 || partial != 1 || otherObserved != 0 {
		t.Fatalf("delivery observations=%d partial=%d other=%d err=%v", observed, partial, otherObserved, err)
	}
	if summary, err := dispatcher.run(ctx, now.Add(10*time.Minute)); err != nil || summary.Queued != 0 || summary.Accepted != 1 || emailCalls != 2 || pushCalls != 1 {
		t.Fatalf("resumed dispatch: %+v %v email=%d push=%d", summary, err, emailCalls, pushCalls)
	}
	rows, err := repo.ListEvalLabAlertDeliveries(ctx, user, 20)
	if err != nil || len(rows) != 2 {
		t.Fatalf("delivery history: %+v %v", rows, err)
	}
	for _, row := range rows {
		if row.AlertID == old || row.AlertID != newID || row.Status != "accepted" {
			t.Fatalf("unexpected delivery in alert history: %+v", row)
		}
	}
	if rows, err = repo.ListEvalLabAlertDeliveries(ctx, other, 20); err != nil || len(rows) != 0 {
		t.Fatalf("notifications for a tenant that did not opt in: %+v %v", rows, err)
	}

	if _, err := repo.SetEvalLabAlertChannel(ctx, user, "email", false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		insertAlert(user, time.Now())
	}
	now = time.Now()
	if count, err := repo.DiscoverEvalLabAlertDeliveries(ctx, now, 100); err != nil || count != 12 {
		t.Fatalf("push-only discovery: %d %v", count, err)
	}
	claimed, err := repo.ClaimEvalLabAlertDeliveries(ctx, now, time.Minute, 20)
	if err != nil || len(claimed) != 9 {
		t.Fatalf("one accepted delivery should leave nine Push reservations: %d %v", len(claimed), err)
	}
	if second, err := repo.ClaimEvalLabAlertDeliveries(ctx, now, time.Minute, 20); err != nil || len(second) != 0 {
		t.Fatalf("daily cap must include active leases: %d %v", len(second), err)
	}
	if _, err := repo.SetEvalLabAlertChannel(ctx, user, "push", false); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.EvalLabAlertDeliveryRecipient(ctx, claimed[0].ID, claimed[0].LeaseToken); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("opting out must invalidate a previous lease: %v", err)
	}
}
