package inngest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContainsHTTP5xxRequiresExplicitHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"upstream status=503", true},
		{"HTTP 502", true},
		{"status 429", false},
		{"worker status=500", true},
		{"internal error 500", false},
	} {
		if got := containsHTTP5xx(tc.message); got != tc.want {
			t.Errorf("containsHTTP5xx(%q)=%v, want %v", tc.message, got, tc.want)
		}
	}
}

func TestPostPixovueEvidenceSignsExactRawBody(t *testing.T) {
	const key = "integration-test-secret"
	var capturedBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		capturedBody = string(body)
		timestamp := r.Header.Get("x-pixovue-timestamp")
		mac := hmac.New(sha256.New, []byte(key))
		_, _ = mac.Write([]byte(timestamp + "."))
		_, _ = mac.Write(body)
		if got, want := r.Header.Get("x-pixovue-signature"), hex.EncodeToString(mac.Sum(nil)); got != want {
			t.Errorf("signature=%s, want %s", got, want)
		}
		if r.Header.Get("x-pixovue-producer") != "sifto" {
			t.Errorf("unexpected producer header")
		}
		if r.Header.Get("User-Agent") != "Pixovue/2.0" {
			t.Errorf("unexpected user agent")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	last := "2026-12-21T02:00:00.000Z"
	rows := []pixovueEvidenceWindow{{Producer: "sifto", Provider: "gemini", Route: "other", Region: "nrt", Tier: "production", Operation: "llm", Model: "gemini-3", BucketID: "20261221T020500Z", WindowEnd: "2026-12-21T02:05:00.000Z", SuccessCount: 1, LastSuccess: &last, SampledAt: "2026-12-21T02:10:00.000Z"}}
	if err := postPixovueEvidence(context.Background(), server.URL, key, time.Date(2026, 12, 21, 2, 5, 2, 0, time.UTC), rows); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(capturedBody, "error_message") || strings.Contains(capturedBody, "user_id") {
		t.Fatalf("private event fields included: %s", capturedBody)
	}
}

func TestPixovueEvidenceTimeUsesReceiverISOPrecision(t *testing.T) {
	got := isoEvidenceTime(time.Date(2026, 12, 21, 2, 10, 0, 456_000_000, time.UTC))
	if got != "2026-12-21T02:10:00.456Z" {
		t.Fatalf("isoEvidenceTime=%q", got)
	}
}
