package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const evalLabTestDeliveryID = "6c1a4aac-48cb-4c16-b567-ea29753a05d0"

func TestEvalLabResendUsesStableIdempotencyAndSafeProviderErrors(t *testing.T) {
	calls := 0
	var firstBody string
	client := &ResendClient{apiKey: "fixture", from: "sender@example.test", http: &http.Client{
		Transport: oneSignalRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPost || req.URL.Host != "api.resend.com" || req.Header.Get("Idempotency-Key") != evalLabTestDeliveryID {
				t.Fatal("missing Resend delivery key or unexpected path")
			}
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			calls++
			if calls == 1 {
				firstBody = string(body)
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"120"}}, Body: io.NopCloser(strings.NewReader(`{"message":"private payload"}`))}, nil
			}
			if string(body) != firstBody {
				t.Fatal("the same delivery produced a different Resend request")
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"fixture-email-id"}`))}, nil
		}),
	}}
	_, err := client.SendEvalLabAlert(context.Background(), "recipient@example.test", "Evaluation Lab", "Fixture alert", evalLabTestDeliveryID)
	var deliveryErr *EvalLabDeliveryError
	if !errors.As(err, &deliveryErr) || deliveryErr.Code != "provider_rate_limited" || !deliveryErr.Retry || deliveryErr.RetryAfter != 2*time.Minute || deliveryErr.HTTPStatus == nil || *deliveryErr.HTTPStatus != 429 {
		t.Fatalf("unexpected rate limit result: %#v", err)
	}
	id, err := client.SendEvalLabAlert(context.Background(), "recipient@example.test", "Evaluation Lab", "Fixture alert", evalLabTestDeliveryID)
	if err != nil || id != "fixture-email-id" || calls != 2 {
		t.Fatalf("retry result: id=%s calls=%d err=%v", id, calls, err)
	}
}

func TestEvalLabPushUsesAuthenticatedAliasAndIdempotency(t *testing.T) {
	t.Setenv("INTERNAL_API_SECRET", strings.Repeat("b", 32))
	var payload map[string]any
	client := &OneSignalClient{appID: "fixture", apiKey: "fixture", base: "https://push.example.test", http: &http.Client{
		Transport: oneSignalRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":""}`))}, nil
		}),
	}}
	target := "https://app.example.test/eval-lab?alert=" + evalLabTestDeliveryID
	result, err := client.SendEvalLabAlert(context.Background(), "recipient@example.test", "Sifto", "Fixture alert", target, evalLabTestDeliveryID)
	if err != nil || result == nil || result.ID != "" {
		t.Fatalf("no subscriber response: %#v, %v", result, err)
	}
	alias := payload["include_aliases"].(map[string]any)["external_id"].([]any)[0].(string)
	if !strings.HasPrefix(alias, "sifto_v2_") || payload["idempotency_key"] != evalLabTestDeliveryID || payload["target_channel"] != "push" || payload["url"] != target {
		t.Fatal("push must use Sifto's authenticated alias, stable delivery key and alert link")
	}
}

func TestEvalLabResendSafeAuthenticationAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		transport error
		code      string
		retry     bool
	}{
		{name: "authentication", status: 401, code: "provider_authentication"},
		{name: "forbidden", status: 403, code: "provider_authentication"},
		{name: "timeout HTTP", status: 504, code: "provider_timeout", retry: true},
		{name: "timeout transport", transport: context.DeadlineExceeded, code: "provider_timeout", retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &ResendClient{apiKey: "secret-key", from: "sender@example.test", http: &http.Client{Transport: oneSignalRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				if tc.transport != nil {
					return nil, tc.transport
				}
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"message":"secret-key recipient@example.test"}`))}, nil
			})}}
			_, err := client.SendEvalLabAlert(context.Background(), "recipient@example.test", "Fixture", "Fixture", evalLabTestDeliveryID)
			var deliveryErr *EvalLabDeliveryError
			if !errors.As(err, &deliveryErr) || deliveryErr.Code != tc.code || deliveryErr.Retry != tc.retry || err.Error() != tc.code {
				t.Fatalf("unsafe or unexpected provider error: %v", err)
			}
			if tc.status == 0 && deliveryErr.HTTPStatus != nil || tc.status != 0 && (deliveryErr.HTTPStatus == nil || *deliveryErr.HTTPStatus != tc.status) {
				t.Fatalf("HTTP status: %+v", deliveryErr)
			}
		})
	}
}
