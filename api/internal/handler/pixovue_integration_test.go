package handler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
)

type pixovueTokenRepoFake struct {
	hash   []byte
	status *repository.PixovueTokenStatus
}

func (f *pixovueTokenRepoFake) ReplaceToken(_ context.Context, _ string, hash []byte, lastFour string) (repository.PixovueTokenStatus, error) {
	f.hash = append([]byte(nil), hash...)
	status := repository.PixovueTokenStatus{LastFour: lastFour, CreatedAt: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)}
	f.status = &status
	return status, nil
}

func (f *pixovueTokenRepoFake) TokenStatus(context.Context, string) (*repository.PixovueTokenStatus, error) {
	return f.status, nil
}

func (f *pixovueTokenRepoFake) RevokeToken(context.Context, string) error {
	f.hash = nil
	f.status = nil
	return nil
}

func TestPixovueTokenLifecycleReturnsSecretOnlyOnce(t *testing.T) {
	tokens := &pixovueTokenRepoFake{}
	h := NewPixovueIntegrationHandler(tokens, nil)

	request := httptest.NewRequest(http.MethodPost, "/api/integrations/pixovue/token", nil)
	request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, "tenant-a"))
	response := httptest.NewRecorder()
	h.CreateToken(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("create status = %d, body=%s", response.Code, response.Body.String())
	}
	var created struct {
		Token    string `json:"token"`
		LastFour string `json:"last_four"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Token, "pxv_") || len(created.Token) != 47 || created.LastFour != created.Token[len(created.Token)-4:] {
		t.Fatalf("unexpected token response: %#v", created)
	}
	if _, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(created.Token, "pxv_")); err != nil {
		t.Fatalf("token random part is not base64url: %v", err)
	}
	hash := sha256.Sum256([]byte(created.Token))
	if string(tokens.hash) != string(hash[:]) || strings.Contains(string(tokens.hash), created.Token) {
		t.Fatal("repository did not retain only the SHA-256 token hash")
	}

	statusResponse := httptest.NewRecorder()
	h.TokenStatus(statusResponse, request)
	if strings.Contains(statusResponse.Body.String(), created.Token) || !strings.Contains(statusResponse.Body.String(), created.LastFour) {
		t.Fatalf("status response leaked secret or omitted suffix: %s", statusResponse.Body.String())
	}

	revokeResponse := httptest.NewRecorder()
	h.RevokeToken(revokeResponse, request)
	if revokeResponse.Code != http.StatusOK || tokens.status != nil || len(tokens.hash) != 0 {
		t.Fatalf("revoke failed: status=%d body=%s", revokeResponse.Code, revokeResponse.Body.String())
	}
}

type pixovueUsageRepoFake struct{ userIDs []string }

func (f *pixovueUsageRepoFake) UsageSummary(_ context.Context, userID string, start, end time.Time) (repository.PixovueUsageSummary, error) {
	f.userIDs = append(f.userIDs, userID)
	if !end.After(start) {
		return repository.PixovueUsageSummary{}, context.Canceled
	}
	return repository.PixovueUsageSummary{Calls: 2, EstimatedCostUSD: 0.25}, nil
}

func (f *pixovueUsageRepoFake) GetMCPProcessingStats(_ context.Context, userID string, query repository.MCPOperationsQuery) (repository.MCPProcessingStats, error) {
	f.userIDs = append(f.userIDs, userID)
	if query.Timezone != "Asia/Tokyo" || !query.Until.After(query.Since) {
		return repository.MCPProcessingStats{}, context.Canceled
	}
	return repository.MCPProcessingStats{ArticlesCreated: 3, ArticlesSummarized: 2}, nil
}

func (f *pixovueUsageRepoFake) GetMCPQualityMetrics(_ context.Context, userID string, query repository.MCPOperationsQuery) ([]repository.MCPQualityMetrics, error) {
	f.userIDs = append(f.userIDs, userID)
	if query.Timezone != "Asia/Tokyo" || !query.Until.After(query.Since) {
		return nil, context.Canceled
	}
	return []repository.MCPQualityMetrics{{Evaluations: 4, Accepted: 3}}, nil
}

func TestPixovueSummaryUsesAuthenticatedTenantAndJSTPeriods(t *testing.T) {
	usage := &pixovueUsageRepoFake{}
	h := NewPixovueIntegrationHandler(nil, usage)
	request := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/summary?user_id=another-tenant", nil)
	request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, "tenant-from-token"))
	response := httptest.NewRecorder()
	h.Summary(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("summary status = %d, body=%s", response.Code, response.Body.String())
	}
	for _, userID := range usage.userIDs {
		if userID != "tenant-from-token" {
			t.Fatalf("query was not tenant-bound: got user %q", userID)
		}
	}
	if len(usage.userIDs) != 6 {
		t.Fatalf("repository call count=%d, want 6", len(usage.userIDs))
	}
	if strings.Contains(response.Body.String(), "another-tenant") || !strings.Contains(response.Body.String(), "\"estimated_cost_usd\":0.25") || !strings.Contains(response.Body.String(), `"as_of":"`) {
		t.Fatalf("unexpected summary body: %s", response.Body.String())
	}
}
