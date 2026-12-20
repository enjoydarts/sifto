package repository

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEvalLabAuditDeliveryFiltersAndProjectsTenantHistory(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	loc := time.FixedZone("JST", 9*60*60)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, loc)
	asOf := start.Add(12 * time.Hour)
	created := asOf.Add(-30 * time.Minute)
	user, otherUser := uuid.NewString(), uuid.NewString()
	for _, id := range []string{user, otherUser} {
		exec(`INSERT INTO users(id,email) VALUES($1,$2)`, id, id+"@eval-audit-delivery.test")
		exec(`INSERT INTO eval_lab_alert_channel_settings(user_id,email_enabled_at) VALUES($1,$2)`, id, asOf.Add(-3*time.Hour))
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id IN ($1,$2)`, user, otherUser)
	})
	addAlert := func(owner, state, severity string, observed time.Time) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO eval_change_points(id,user_id,signal_source,series_key,metric_key,detector_version,algorithm,direction,
                 suspected_start_day,detected_at,state,evidence_snapshot,dedupe_key)
 VALUES($1,$2,'production','evaluation-test','pass_rate','v1','step','down',$3,$4,$5,jsonb_build_object('severity',$6::text),$1::uuid::text)`,
			id, owner, start, observed, state, severity)
		return id
	}
	addDelivery := func(owner, alert, scope, status string, at time.Time, failure *string) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO eval_lab_alert_deliveries(id,user_id,scope,alert_id,channel,status,created_at,updated_at,next_attempt_at,accepted_at,
                 lease_token,lease_until,failure_code,attempt_count,first_claimed_at,snapshot,provider_reference,recipient_fingerprint)
 VALUES($1,$2,$3,$4,'email',$5,$6,$6,$6, CASE WHEN $5='accepted' THEN $6::timestamptz END,
        CASE WHEN $5='leased' THEN gen_random_uuid() END, CASE WHEN $5='leased' THEN $6::timestamptz+interval '1 minute' END,
        $7,1,$6,'{"private_marker":"hidden-delivery-payload"}','hidden-provider-reference','hidden-recipient')`,
			id, owner, scope, alert, status, at, failure)
		return id
	}
	accepted := addAlert(user, "open", "warning", created)
	leased := addAlert(user, "acknowledged", "critical", created)
	missing := addAlert(user, "open", "critical", created)
	addAlert(user, "resolved", "critical", created)
	addAlert(user, "open", "info", created)
	addAlert(user, "open", "critical", asOf.Add(-4*time.Hour))
	otherAlert := addAlert(otherUser, "open", "critical", created)
	addDelivery(user, accepted, "production_change_point", "accepted", created, nil)
	addDelivery(user, leased, "production_change_point", "leased", created, nil)
	failure := "recipient_unavailable"
	addDelivery(user, uuid.NewString(), "golden_drift", "suppressed", created, &failure)
	addDelivery(otherUser, otherAlert, "production_change_point", "accepted", created, nil)
	addDelivery(user, uuid.NewString(), "production_change_point", "accepted", start.Add(-time.Microsecond), nil)

	filter := EvalLabAuditDeliveryFilter{Window: EvalLabAuditWindow{From: start, Until: start.AddDate(0, 0, 1), AsOf: asOf},
		Scope: "production_change_point", Channel: "email", Limit: 1}
	repo := NewEvalLabAlertDeliveryRepo(pool)
	audit := func(f EvalLabAuditDeliveryFilter) EvalLabAuditDeliveryReport {
		t.Helper()
		result, err := repo.AuditDeliveries(ctx, user, f)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := audit(filter)
	s := first.Summary
	if len(first.Entries) != 1 || !first.Truncated || s.Total != 2 || s.EligibleCount != 3 ||
		s.MissingEligibleCount != 1 || s.OverdueMissingCount != 1 || s.AcceptedCount != 1 ||
		s.LeasedCount != 1 || s.ExpiredLeaseCount != 1 || s.EmailEnabledAt == nil || s.PushEnabledAt != nil {
		t.Fatalf("unexpected delivery page: %+v", first)
	}
	filter.AfterCreatedAt, filter.AfterID = first.Entries[0].CreatedAt, first.Entries[0].ID
	second := audit(filter)
	if len(second.Entries) != 1 || second.Truncated || second.Entries[0].ID == filter.AfterID || second.Summary.Total != 2 {
		t.Fatalf("unstable delivery page: %+v", second)
	}
	payload, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"snapshot", "user_id", "lease_token", "provider_reference", "provider_idempotency_key",
		"recipient_fingerprint", "hidden-", user, otherUser, second.Entries[0].ID} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("auditor projection exposes %q in %s", forbidden, payload)
		}
	}
	filter.AfterCreatedAt, filter.AfterID = time.Time{}, ""
	filter.AlertID = missing
	if result := audit(filter); result.Summary.MissingEligibleCount != 1 || len(result.Entries) != 0 {
		t.Fatalf("missing outbox row not visible: %+v", result)
	}
	filter.AlertID = otherAlert
	if result := audit(filter); result.Summary.EligibleCount != 0 || result.Summary.Total != 0 {
		t.Fatalf("cross-tenant lookup exposed a row: %+v", result)
	}
	filter.AlertID, filter.Scope, filter.Status = "", "golden_drift", "suppressed"
	if result := audit(filter); result.Summary.SuppressedCount != 1 || len(result.Summary.Reasons) != 1 ||
		result.Summary.Reasons[0].Code == nil || *result.Summary.Reasons[0].Code != failure {
		t.Fatalf("suppression reasons missing: %+v", result)
	}
	// Same-channel acceptances outside this scope still consume the JST-day quota.
	for i := 0; i < 9; i++ {
		addDelivery(user, uuid.NewString(), "golden_drift", "accepted", created, nil)
	}
	retry := addAlert(user, "open", "warning", created)
	addDelivery(user, retry, "production_change_point", "pending", created, nil)
	futureRetry := addAlert(user, "open", "warning", created)
	futureID := addDelivery(user, futureRetry, "production_change_point", "pending", created, nil)
	exec(`UPDATE eval_lab_alert_deliveries SET next_attempt_at=$2 WHERE id=$1`, futureID, asOf.Add(time.Hour))
	filter.Scope, filter.Status = "production_change_point", "pending"
	if result := audit(filter); result.Summary.PendingCount != 2 || result.Summary.DueRetryCount != 1 ||
		result.Summary.QuotaBlockedCount != 1 || result.Summary.OverduePendingCount != 0 ||
		result.Summary.OverdueMissingCount != 1 {
		t.Fatalf("quota and overdue evidence mixed: %+v", result)
	}

}

func TestEvalLabDeliveryChannelStatus(t *testing.T) {
	enabledAt := time.Now()
	for _, tc := range []struct {
		name    string
		channel EvalLabAuditDeliveryChannel
		want    string
	}{
		{"disabled", EvalLabAuditDeliveryChannel{}, "disabled"},
		{"no target", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt}, "no_target"},
		{"daily quota", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, CurrentQuotaBlockedCount: 2}, "daily_quota"},
		{"pending retry", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, CurrentRetryPendingCount: 1}, "retry_pending"},
		{"configuration stopped", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, ConfigurationStoppedCount: 1, CurrentConfigurationStoppedCount: 1, CurrentFailureCount: 1}, "configuration_stop"},
		{"exhausted", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, ExhaustedCount: 1, CurrentExhaustedCount: 1, CurrentFailureCount: 1}, "attempts_exhausted"},
		{"historical exhausted with subsequent acceptance", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, ExhaustedCount: 1, FailedCount: 1, HistoricalFailureCount: 1, AcceptedSinceFixCount: 1, LastAcceptedAt: &enabledAt}, "provider_accepted"},
		{"historical exhausted with no recovery evidence", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, ExhaustedCount: 1, FailedCount: 1, HistoricalFailureCount: 1, LifecycleDeliveryCount: 1}, "no_success_since_fix"},
		{"historical failure outside history filter", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, LifecycleDeliveryCount: 1}, "no_success_since_fix"},
		{"current subscription absence", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, SuppressedCount: 1, CurrentSuppressedCount: 1}, "suppressed"},
		{"no successful post-fix acceptance", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, AcceptedCount: 1, LifecycleDeliveryCount: 1}, "no_success_since_fix"},
		{"provider accepted", EvalLabAuditDeliveryChannel{EnabledAt: &enabledAt, AcceptedCount: 1, AcceptedSinceFixCount: 1, LastAcceptedAt: &enabledAt}, "provider_accepted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := evalLabDeliveryChannelStatus(tc.channel); got != tc.want {
				t.Fatalf("status=%s want=%s", got, tc.want)
			}
		})
	}
}

func TestEvalLabDeliverySeparatesRecoveredFailureFromNewFailure(t *testing.T) {
	ctx, production, user, _ := evaluationV3TestRepo(t)
	var policy time.Time
	if err := production.db.QueryRow(ctx, `SELECT installed_at FROM eval_lab_delivery_failure_policy WHERE id`).Scan(&policy); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := production.db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO eval_lab_alert_channel_settings(user_id,email_enabled_at,push_enabled_at) VALUES($1,$2,$2)`, user, policy.Add(-time.Hour))
	insert := func(channel, status string, at time.Time, code *string) {
		exec(`INSERT INTO eval_lab_alert_deliveries(user_id,scope,alert_id,channel,status,created_at,updated_at,next_attempt_at,accepted_at,failure_code,attempt_count,first_claimed_at,snapshot)
		VALUES($1,'golden_drift',gen_random_uuid(),$2,$3,$4,$4,$4,CASE WHEN $3='accepted' THEN $4::timestamptz END,$5,1,$4,'{}')`, user, channel, status, at, code)
	}
	exhausted := "attempts_exhausted"
	missing := "push_subscription_missing"
	insert("email", "failed", policy.Add(time.Minute), &exhausted)
	insert("email", "accepted", policy.Add(2*time.Minute), nil)
	insert("push", "failed", policy.Add(-time.Minute), &exhausted)
	// A pre-instrumentation failure has no structured last_failure_at. The
	// current state must still reflect the lifecycle when history excludes it.
	oldFailureOnly, err := NewEvalLabAlertDeliveryRepo(production.db).AuditDeliveries(ctx, user, EvalLabAuditDeliveryFilter{Window: EvalLabAuditWindow{From: policy, Until: policy.Add(12 * time.Hour), AsOf: policy.Add(time.Minute)}, Channel: "push", Status: "accepted", Limit: 100})
	if err != nil || len(oldFailureOnly.Summary.Channels) != 1 || oldFailureOnly.Summary.Channels[0].CurrentStatus != "no_success_since_fix" {
		t.Fatalf("historical-only state hidden by filtered history: %+v %v", oldFailureOnly.Summary.Channels, err)
	}
	insert("push", "suppressed", policy.Add(2*time.Minute), &missing)
	repo := NewEvalLabAlertDeliveryRepo(production.db)
	read := func() EvalLabAuditDeliverySummary {
		t.Helper()
		result, err := repo.AuditDeliveries(ctx, user, EvalLabAuditDeliveryFilter{Window: EvalLabAuditWindow{From: policy.Add(-12 * time.Hour), Until: policy.Add(12 * time.Hour), AsOf: policy.Add(4 * time.Minute)}, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return result.Summary
	}
	recovered := read()
	if len(recovered.Channels) != 2 || recovered.Channels[0].CurrentStatus != "provider_accepted" || recovered.Channels[0].CurrentFailureCount != 0 || recovered.Channels[0].HistoricalFailureCount != 1 || recovered.Channels[1].CurrentStatus != "suppressed" || recovered.Channels[1].HistoricalFailureCount != 1 {
		t.Fatalf("incorrect recovered state: %+v", recovered.Channels)
	}
	insert("email", "failed", policy.Add(3*time.Minute), &exhausted)
	failed := read().Channels[0]
	if failed.CurrentStatus != "attempts_exhausted" || failed.CurrentFailureCount != 1 || failed.HistoricalFailureCount != 1 {
		t.Fatalf("new failure hidden by prior acceptance: %+v", failed)
	}
	filtered, err := repo.AuditDeliveries(ctx, user, EvalLabAuditDeliveryFilter{Window: EvalLabAuditWindow{From: policy.Add(-12 * time.Hour), Until: policy, AsOf: policy.Add(4 * time.Minute)}, Status: "accepted", Limit: 100})
	if err != nil || filtered.Summary.Channels[0].CurrentFailureCount != 1 || filtered.Summary.Channels[0].CurrentStatus != "attempts_exhausted" {
		t.Fatalf("history filters changed current channel status: %+v %v", filtered.Summary.Channels, err)
	}
}
