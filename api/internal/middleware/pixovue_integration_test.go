package middleware

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"testing"
)

type pixovueTokenLookupFake struct {
	hash   []byte
	userID string
}

func (f pixovueTokenLookupFake) UserIDForTokenHash(_ context.Context, hash []byte) (string, error) {
	if string(hash) == string(f.hash) {
		return f.userID, nil
	}
	return "", context.Canceled
}

func TestPixovueIntegrationAuthBindsTenantFromStoredTokenHash(t *testing.T) {
	token := "pxv_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	hash := sha256.Sum256([]byte(token))
	lookup := pixovueTokenLookupFake{hash: hash[:], userID: "tenant-safe"}
	handler := PixovueIntegrationAuth(lookup)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(GetUserID(r)))
	}))
	request := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/summary?user_id=attacker", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "tenant-safe" {
		t.Fatalf("auth response = %d %q", response.Code, response.Body.String())
	}
}

func TestPixovueIntegrationAuthRejectsMalformedToken(t *testing.T) {
	called := false
	handler := PixovueIntegrationAuth(pixovueTokenLookupFake{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	request := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/summary", nil)
	request.Header.Set("Authorization", "Bearer pxv_short")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || called {
		t.Fatalf("malformed token result = status %d, handler called=%v", response.Code, called)
	}
}
