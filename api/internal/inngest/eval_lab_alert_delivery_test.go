package inngest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/jackc/pgx/v5"
)

type evalLabAlertDeliveryTestStore struct {
	claimed []repository.EvalLabAlertDelivery
	results map[string]repository.EvalLabDeliveryOutcome
}

func (s *evalLabAlertDeliveryTestStore) DiscoverEvalLabAlertDeliveries(context.Context, time.Time, int) (int, error) {
	return len(s.claimed), nil
}

func (s *evalLabAlertDeliveryTestStore) ClaimEvalLabAlertDeliveries(context.Context, time.Time, time.Duration, int) ([]repository.EvalLabAlertDelivery, error) {
	return s.claimed, nil
}

func (s *evalLabAlertDeliveryTestStore) EvalLabAlertDeliveryRecipient(_ context.Context, id, token string) (string, error) {
	if token != "lease" || id == "disabled" {
		return "", pgx.ErrNoRows
	}
	if id == "removed-admin" {
		return "removed@example.test", nil
	}
	return "admin@example.test", nil
}

func (s *evalLabAlertDeliveryTestStore) FinalizeEvalLabAlertDelivery(_ context.Context, id, token string, outcome repository.EvalLabDeliveryOutcome) error {
	if token != "lease" {
		return pgx.ErrNoRows
	}
	s.results[id] = outcome
	return nil
}

type evalLabAlertMailerFunc func(context.Context, string, string, string, string) (string, error)

func (f evalLabAlertMailerFunc) SendEvalLabAlert(ctx context.Context, to, title, body, key string) (string, error) {
	return f(ctx, to, title, body, key)
}

type evalLabAlertPusherFunc func(context.Context, string, string, string, string, string) (*service.OneSignalSendResult, error)

func (f evalLabAlertPusherFunc) SendEvalLabAlert(ctx context.Context, to, title, body, link, key string) (*service.OneSignalSendResult, error) {
	return f(ctx, to, title, body, link, key)
}

func TestEvalLabAlertDispatcherTracksEachChannelAndRechecksPermission(t *testing.T) {
	t.Setenv("NEXT_PUBLIC_APP_URL", " https://sifto.example.test/ ")
	t.Setenv("NEXTAUTH_URL", "")
	t.Setenv("APP_BASE_URL", "https://api.example.test")
	alertID := "e17e4514-0383-4775-aaf1-21584ae74e49"
	wantLink := "https://sifto.example.test/eval-lab?alert=" + alertID
	snapshot := []byte(`{"severity":"critical","metric":"pass_rate","observed_value":0.60,"sample_count":120,"raw_article":"private string"}`)
	store := &evalLabAlertDeliveryTestStore{results: make(map[string]repository.EvalLabDeliveryOutcome)}
	for _, row := range []struct{ id, channel string }{{"email-1", "email"}, {"push-1", "push"}, {"push-2", "push"}, {"disabled", "email"}, {"removed-admin", "push"}} {
		store.claimed = append(store.claimed, repository.EvalLabAlertDelivery{
			ID: row.id, Channel: row.channel, AlertID: alertID, LeaseToken: "lease", ProviderIdempotencyKey: row.id + "-key", Snapshot: snapshot,
		})
	}
	mailCalls, pushCalls := 0, 0
	dispatcher := evalLabAlertDispatcher{
		store: store, admins: service.NewPromptAdminAuthService([]string{"admin@example.test"}), url: evalLabAlertPageURL(),
		mail: evalLabAlertMailerFunc(func(_ context.Context, to, title, body, key string) (string, error) {
			mailCalls++
			if to != "admin@example.test" || key != "email-1-key" || !strings.Contains(title, "重大") || !strings.HasSuffix(body, "\n"+wantLink) || strings.Contains(body, "private string") {
				t.Fatal("email must be tenant-bound, stable and use only the safe alert snapshot")
			}
			return "", &service.EvalLabDeliveryError{Code: "provider_rate_limited", Retry: true, RetryAfter: 2 * time.Minute}
		}),
		push: evalLabAlertPusherFunc(func(_ context.Context, to, _, body, link, key string) (*service.OneSignalSendResult, error) {
			pushCalls++
			if to != "admin@example.test" || link != wantLink || strings.Contains(body, "private string") {
				t.Fatal("push must be tenant-bound, stable and use only the safe alert snapshot")
			}
			if key == "push-2-key" {
				return &service.OneSignalSendResult{ID: "notification-2"}, nil
			}
			if key != "push-1-key" {
				t.Fatalf("unexpected push delivery key %s", key)
			}
			return &service.OneSignalSendResult{}, nil
		}),
	}
	summary, err := dispatcher.run(context.Background(), time.Now())
	if err != nil || mailCalls != 1 || pushCalls != 2 || summary.Queued != 5 || summary.Retried != 1 || summary.Skipped != 3 || summary.Accepted != 1 {
		t.Fatalf("summary=%+v, calls email=%d push=%d, err=%v", summary, mailCalls, pushCalls, err)
	}
	if result := store.results["email-1"]; !result.Retry || result.RetryAfter != 2*time.Minute || result.FailureCode != "provider_rate_limited" {
		t.Fatalf("email retry: %+v", result)
	}
	if result := store.results["push-1"]; !result.Skipped || result.FailureCode != "push_subscription_missing" {
		t.Fatalf("push no-recipient state: %+v", result)
	}
	if result := store.results["push-2"]; !result.Accepted || result.ProviderReference != "notification-2" {
		t.Fatalf("push acceptance: %+v", result)
	}
	if !store.results["disabled"].Skipped || store.results["removed-admin"].FailureCode != "administrator_access_required" {
		t.Fatalf("delivery exclusions: %+v", store.results)
	}
}

func TestEvalLabAlertPageURL(t *testing.T) {
	t.Setenv("APP_BASE_URL", "https://api.example.test")
	for _, test := range []struct{ name, publicURL, legacyURL, want string }{
		{"public URL preferred", "https://sifto.example.test", "https://legacy.example.test", "https://sifto.example.test/eval-lab"},
		{"legacy origin", "", "https://legacy.example.test/api/auth?old=1#auth", "https://legacy.example.test/eval-lab"},
		{"malformed public URL", "https://[::1", "https://legacy.example.test", "https://legacy.example.test/eval-lab"},
		{"HTTP public URL", "http://sifto.example.test", "https://legacy.example.test", "https://legacy.example.test/eval-lab"},
		{"public URL with credentials", "https://user:pass@sifto.example.test", "https://legacy.example.test", "https://legacy.example.test/eval-lab"},
		{"missing hostname", "https://:443", "https://legacy.example.test", "https://legacy.example.test/eval-lab"},
		{"only API URL", "", "", ""},
		{"no valid URL", "http://sifto.example.test", "https://user:pass@legacy.example.test", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("NEXT_PUBLIC_APP_URL", test.publicURL)
			t.Setenv("NEXTAUTH_URL", test.legacyURL)
			if got := evalLabAlertPageURL(); got != test.want {
				t.Fatalf("URL = %q, want %q", got, test.want)
			}
		})
	}
}

func TestEvalLabAlertDispatcherRetriesWithoutPublicURL(t *testing.T) {
	t.Setenv("NEXT_PUBLIC_APP_URL", "")
	t.Setenv("NEXTAUTH_URL", "http://localhost:3000")
	t.Setenv("APP_BASE_URL", "https://api.example.test")
	store := &evalLabAlertDeliveryTestStore{
		claimed: []repository.EvalLabAlertDelivery{
			{ID: "email-1", Channel: "email", LeaseToken: "lease"},
			{ID: "push-1", Channel: "push", LeaseToken: "lease"},
		},
		results: make(map[string]repository.EvalLabDeliveryOutcome),
	}
	dispatcher := evalLabAlertDispatcher{
		store: store, admins: service.NewPromptAdminAuthService([]string{"admin@example.test"}), url: evalLabAlertPageURL(),
		mail: evalLabAlertMailerFunc(func(context.Context, string, string, string, string) (string, error) {
			t.Fatal("email provider called without a valid notification URL")
			return "", nil
		}),
		push: evalLabAlertPusherFunc(func(context.Context, string, string, string, string, string) (*service.OneSignalSendResult, error) {
			t.Fatal("push provider called without a valid notification URL")
			return nil, nil
		}),
	}
	summary, err := dispatcher.run(context.Background(), time.Now())
	if err != nil || summary != (evalLabAlertDeliverySummary{Queued: 2, Retried: 2}) {
		t.Fatalf("summary=%+v, err=%v", summary, err)
	}
	for _, id := range []string{"email-1", "push-1"} {
		if outcome := store.results[id]; !outcome.Retry || outcome.FailureCode != "app_url_unavailable" {
			t.Fatalf("attempt %s: %+v", id, outcome)
		}
	}
}

func TestEvalLabAlertDispatchObservationSeparatesTenantOutcomes(t *testing.T) {
	store := &evalLabAlertDeliveryTestStore{
		results: make(map[string]repository.EvalLabDeliveryOutcome),
	}
	snapshot := []byte(`{"severity":"warning","metric":"pass_rate"}`)
	dispatcher := evalLabAlertDispatcher{
		store: store, admins: service.NewPromptAdminAuthService([]string{"admin@example.test"}), url: "https://sifto.example.test/eval-lab",
		mail: evalLabAlertMailerFunc(func(_ context.Context, _, _, _, key string) (string, error) {
			if key == "retry" {
				return "", &service.EvalLabDeliveryError{Code: "provider_rate_limited", Retry: true}
			}
			return "accepted", nil
		}),
	}
	type outcome struct {
		status                      string
		processed, accepted, failed int
	}
	got := make(map[string]outcome)
	batch := make(map[string]*deliveryJobObservation)
	for userID, planned := range map[string]int{"first": 2, "other": 1} {
		batch[userID] = &deliveryJobObservation{planned: planned, complete: func(status string, processed, accepted, failed int, codes ...string) {
			got[userID] = outcome{status, processed, accepted, failed}
			if userID == "first" && (len(codes) != 1 || codes[0] != "provider_rate_limited") {
				t.Fatalf("unexpected retry codes: %v", codes)
			}
		}}
	}
	deliveries := []repository.EvalLabAlertDelivery{
		{ID: "1", UserID: "first", Channel: "email", LeaseToken: "lease", Snapshot: snapshot},
		{ID: "2", UserID: "first", Channel: "email", LeaseToken: "lease", Snapshot: snapshot, ProviderIdempotencyKey: "retry"},
		{ID: "3", UserID: "other", Channel: "email", LeaseToken: "lease", Snapshot: snapshot},
	}
	summary, err := dispatcher.dispatch(context.Background(), deliveries, evalLabAlertDeliverySummary{}, batch)
	for _, entry := range batch {
		entry.finish()
	}
	if err != nil || summary.Accepted != 2 || summary.Retried != 1 ||
		got["first"] != (outcome{"partial", 2, 1, 1}) || got["other"] != (outcome{"succeeded", 1, 1, 0}) {
		t.Fatalf("summary=%+v observations=%v err=%v", summary, got, err)
	}
}
