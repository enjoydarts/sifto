package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/google/uuid"
)

func TestOtariSyncKeepsUserScopeAndRetriesOnlyUnsentChannels(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL is not configured")
	}
	t.Setenv("USER_SECRET_ENCRYPTION_KEY", "otari-catalog-test-secret")
	t.Setenv("INTERNAL_API_SECRET", strings.Repeat("s", 32))
	t.Setenv("NEXTAUTH_URL", "https://sifto.example")
	ctx := context.Background()
	db, err := repository.NewPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	userID := uuid.NewString()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email) VALUES ($1,$2)`, userID, userID+"@example.com"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)

	cipher := NewSecretCipher()
	settings := repository.NewUserSettingsRepo(db)
	encrypted, err := cipher.EncryptString("otari-test-original")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.SetOtariAPIKey(ctx, userID, encrypted, "inal"); err != nil {
		t.Fatal(err)
	}

	var price atomic.Int64
	price.Store(2)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer otari-test-original":
			fmt.Fprintf(w, `{"data":[{"id":"workspace-chat","type":"chat","pricing_source":"configured","pricing":{"unit":"token","input_price_per_million":%d,"output_price_per_million":4}}]}`, price.Load())
		case "Bearer otari-test-rotated":
			fmt.Fprint(w, `{"data":[{"id":"other-workspace-chat","type":"chat"}]}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer gateway.Close()

	pushCalls, emailCalls := 0, 0
	var firstEmailToken string
	push := &OneSignalClient{appID: "test-app", apiKey: "test-key", base: "https://push.example", http: &http.Client{
		Transport: oneSignalRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			pushCalls++
			var payload struct {
				Key  string         `json:"idempotency_key"`
				URL  string         `json:"url"`
				Data map[string]any `json:"data"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload.Key == "" || payload.URL != "https://sifto.example/otari-models" || payload.Data["type"] != "otari_model_update" || payload.Data["pricing_changed"] != float64(1) {
				t.Fatalf("unexpected push payload %+v", payload)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"push-test","recipients":1}`))}, nil
		}),
	}}
	email := &ResendClient{apiKey: "test-key", from: "sender@example.com", http: &http.Client{
		Transport: oneSignalRoundTripperFunc(func(r *http.Request) (*http.Response, error) {
			emailCalls++
			token := r.Header.Get("Idempotency-Key")
			if emailCalls == 1 {
				firstEmailToken = token
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
			if token == "" || token != firstEmailToken {
				t.Fatalf("email retry changed its idempotency key: %q", token)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"email-test"}`))}, nil
		}),
	}}
	modelRepo := repository.NewOtariModelRepo(db)
	syncer := NewOtariModelSyncService(settings, modelRepo, repository.NewUserRepo(db), cipher, push, email)
	syncer.catalog.modelsURL = gateway.URL
	first, err := syncer.Get(ctx, userID)
	if err != nil || len(first.Models) != 1 || len(first.RecentChanges) != 0 {
		t.Fatalf("unexpected initial snapshot: %+v, %v", first, err)
	}
	if err := syncer.deliverNotifications(ctx, userID); err != nil || pushCalls != 0 || emailCalls != 0 {
		t.Fatalf("initial catalog should establish a quiet baseline: push=%d email=%d error=%v", pushCalls, emailCalls, err)
	}
	price.Store(3)
	cached, err := syncer.Get(ctx, userID)
	if err != nil || *cached.Models[0].PromptUSD != 2 {
		t.Fatalf("listing should read saved snapshot: %+v, %v", cached, err)
	}
	next, err := syncer.Refresh(ctx, userID)
	if err != nil || len(next.RecentChanges) != 1 || next.RecentChanges[0].ChangeType != "pricing_changed" {
		t.Fatalf("unexpected refresh: %+v, %v", next, err)
	}
	if _, err := syncer.Refresh(ctx, userID); err != nil {
		t.Fatal(err)
	}
	if err := syncer.deliverNotifications(ctx, userID); err == nil || pushCalls != 1 || emailCalls != 1 {
		t.Fatalf("expected one push and a failed first email: push=%d email=%d error=%v", pushCalls, emailCalls, err)
	}
	if err := syncer.deliverNotifications(ctx, userID); err != nil || pushCalls != 1 || emailCalls != 2 {
		t.Fatalf("expected only email retry: push=%d email=%d error=%v", pushCalls, emailCalls, err)
	}
	rotated, err := cipher.EncryptString("otari-test-rotated")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.SetOtariAPIKey(ctx, userID, rotated, "ated"); err != nil {
		t.Fatal(err)
	}
	latest, err := syncer.Get(ctx, userID)
	if err != nil || len(latest.Models) != 1 || latest.Models[0].ID != "other-workspace-chat" || len(latest.RecentChanges) != 0 {
		t.Fatalf("rotating the key should start a new workspace baseline: %+v, %v", latest, err)
	}
}
