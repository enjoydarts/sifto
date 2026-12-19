package main

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/go-chi/chi/v5"
)

type pixovueRouteTokenLookup struct {
	hash []byte
}

func (f pixovueRouteTokenLookup) UserIDForTokenHash(_ context.Context, hash []byte) (string, error) {
	if string(hash) == string(f.hash) {
		return "tenant-a", nil
	}
	return "", context.Canceled
}

func TestPixovueSummaryAndClerkAPIRoutesDoNotConflict(t *testing.T) {
	token := "pxv_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	hash := sha256.Sum256([]byte(token))
	r := chi.NewRouter()
	r.With(middleware.PixovueIntegrationAuth(pixovueRouteTokenLookup{hash: hash[:]})).
		Get("/api/integrations/pixovue/summary", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
	r.Route("/api", func(api chi.Router) {
		api.Use(func(next http.Handler) http.Handler { return next }) // Same authenticated /api group used by the production router.
		api.Get("/integrations/pixovue/token", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	})

	request := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/summary", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("summary route status = %d", response.Code)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/token", nil)
	response = httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("management route status = %d", response.Code)
	}
}
