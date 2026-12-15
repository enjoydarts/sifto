package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/go-chi/chi/v5"
)

func TestEvalLabAdminRoutesRejectForgedEmail(t *testing.T) {
	r := chi.NewRouter()
	users := &fakeAdminUserStore{user: &model.User{Email: "reader@example.test"}}
	RegisterEvalLabRoutes(r, evaluationlab.Store{}, nil, users, service.NewPromptAdminAuthService([]string{"admin@example.test"}))
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/admin/eval-lab/runs"},
		{http.MethodGet, "/admin/eval-lab/versions/snapshot/items"},
		{http.MethodPatch, "/admin/eval-lab/leading-settings"},
	} {
		request := httptest.NewRequest(route.method, route.path, strings.NewReader("{}"))
		request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, "authenticated_reader"))
		request.Header.Set("X-User-Email", "admin@example.test")
		response := httptest.NewRecorder()
		r.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s %s: status=%d, want 403", route.method, route.path, response.Code)
		}
	}
}

func TestEvalLabRejectsUnknownFieldsBeforeDatasetWrite(t *testing.T) {
	r := chi.NewRouter()
	users := &fakeAdminUserStore{user: &model.User{Email: "admin@example.test"}}
	RegisterEvalLabRoutes(r, evaluationlab.Store{}, nil, users, service.NewPromptAdminAuthService([]string{"admin@example.test"}))
	request := httptest.NewRequest(http.MethodPost, "/admin/eval-lab/datasets", strings.NewReader(`{"name":"test","evaluation_type":"faithfulness","user_id":"other"}`))
	request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, "authenticated_admin"))
	response := httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", response.Code)
	}
}
