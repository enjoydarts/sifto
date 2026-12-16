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
	alertID := "e17e4514-0383-4775-aaf1-21584ae74e49"
	snapshot := []byte(`{"severity":"critical","metric":"pass_rate","observed_value":0.60,"sample_count":120,"raw_article":"private string"}`)
	store := &evalLabAlertDeliveryTestStore{results: make(map[string]repository.EvalLabDeliveryOutcome)}
	for _, row := range []struct{ id, channel string }{{"email-1", "email"}, {"push-1", "push"}, {"push-2", "push"}, {"disabled", "email"}, {"removed-admin", "push"}} {
		store.claimed = append(store.claimed, repository.EvalLabAlertDelivery{
			ID: row.id, Channel: row.channel, AlertID: alertID, LeaseToken: "lease", ProviderIdempotencyKey: row.id + "-key", Snapshot: snapshot,
		})
	}
	mailCalls, pushCalls := 0, 0
	dispatcher := evalLabAlertDispatcher{
		store: store, admins: service.NewPromptAdminAuthService([]string{"admin@example.test"}), url: "https://sifto.example.test/eval-lab",
		mail: evalLabAlertMailerFunc(func(_ context.Context, to, title, body, key string) (string, error) {
			mailCalls++
			if to != "admin@example.test" || key != "email-1-key" || !strings.Contains(title, "重大") || !strings.Contains(body, "?alert="+alertID) || strings.Contains(body, "private string") {
				t.Fatal("email must be tenant-bound, stable and use only the safe alert snapshot")
			}
			return "", &service.EvalLabDeliveryError{Code: "provider_rate_limited", Retry: true, RetryAfter: 2 * time.Minute}
		}),
		push: evalLabAlertPusherFunc(func(_ context.Context, to, _, body, link, key string) (*service.OneSignalSendResult, error) {
			pushCalls++
			if to != "admin@example.test" || !strings.Contains(link, "?alert="+alertID) || strings.Contains(body, "private string") {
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
