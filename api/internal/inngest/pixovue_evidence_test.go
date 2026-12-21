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

func TestClassifyPixovueExplicitHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    string
	}{
		{"upstream status=503", "http5xx"},
		{"HTTP 502", "http5xx"},
		{"status 429", "rate_limited"},
		{"worker /extract: status 500 detail=internal", ""},
		{"internal error 500", ""},
	} {
		if got := classifyPixovueEvidenceFailure("", tc.message); got != tc.want {
			t.Errorf("classifyPixovueEvidenceFailure(%q)=%q, want %q", tc.message, got, tc.want)
		}
	}
}

func TestPixovueEvidenceProviderMapsXiaomiMimo(t *testing.T) {
	if got := pixovueEvidenceProvider("xiaomi_mimo"); got != "mimo" {
		t.Fatalf("pixovueEvidenceProvider(xiaomi_mimo)=%q", got)
	}
	if got := pixovueEvidenceProvider("gemini"); got != "gemini" {
		t.Fatalf("pixovueEvidenceProvider(gemini)=%q", got)
	}
}

func TestClassifyPixovueEvidenceFailureStripsWorkerWrapper(t *testing.T) {
	for _, tc := range []struct {
		name, kind, message, want string
	}{
		{"worker status is not upstream", "worker_error", "worker /extract-facts: status 500 detail=internal worker failure", ""},
		{"nested upstream status is retained", "worker_error", "worker /extract-facts: status 500 detail=provider request failed status=503", "http5xx"},
		{"known wrapped parse kind", "parse_error", "worker /extract-facts: status 500 detail=invalid output", "invalid_data"},
		{"wrapper status does not become rate limit", "rate_limit", "worker /extract-facts: status 429 detail=worker admission limit", ""},
		{"explicit upstream rate limit", "worker_error", "worker /extract-facts: status 500 detail=provider status=429", "rate_limited"},
		{"known timeout kind", "timeout", "worker /extract-facts: status 500 detail=request failed", "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyPixovueEvidenceFailure(tc.kind, tc.message); got != tc.want {
				t.Fatalf("classification=%q, want %q", got, tc.want)
			}
		})
	}
}

func TestPixovueEvidenceBucketUsesInngestEventTimestamp(t *testing.T) {
	scheduled := time.Date(2026, 12, 21, 2, 10, 0, 0, time.UTC)
	want := time.Date(2026, 12, 21, 2, 5, 0, 0, time.UTC)
	first := pixovueEvidenceBucketEnd(scheduled.UnixMilli(), scheduled.Add(2*time.Minute))
	retry := pixovueEvidenceBucketEnd(scheduled.UnixMilli(), scheduled.Add(40*time.Minute))
	if !first.Equal(want) || !retry.Equal(want) {
		t.Fatalf("bucket end differs across retries: first=%s retry=%s want=%s", first, retry, want)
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
