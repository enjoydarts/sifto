package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
		{http.MethodGet, "/admin/eval-lab/alert-channels"},
		{http.MethodPatch, "/admin/eval-lab/alert-channels"},
		{http.MethodGet, "/admin/eval-lab/alert-deliveries"},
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

func TestEvalLabAlertChannelRejectsInvalidChannelBeforeRepositoryAccess(t *testing.T) {
	r := chi.NewRouter()
	users := &fakeAdminUserStore{user: &model.User{Email: "admin@example.test"}}
	RegisterEvalLabRoutes(r, evaluationlab.Store{}, nil, users, service.NewPromptAdminAuthService([]string{"admin@example.test"}))
	for _, body := range []string{`{"channel":"sms","enabled":true}`, `{"channel":"email"}`, `{"channel":"push","enabled":"yes"}`} {
		request := httptest.NewRequest(http.MethodPatch, "/admin/eval-lab/alert-channels", strings.NewReader(body))
		request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, "authenticated_admin"))
		response := httptest.NewRecorder()
		r.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status=%d, want 400", body, response.Code)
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

func TestEvalAnalyticsDatesAcceptsStartEndAndAliases(t *testing.T) {
	for _, query := range []string{"?start_date=2026-01-01&end_date=2026-01-31", "?since=2026-01-01&until=2026-01-31"} {
		request := httptest.NewRequest(http.MethodGet, "/admin/eval-lab/article-task-costs"+query, nil)
		start, end, err := evalAnalyticsDates(request, "start_date", "end_date")
		if err != nil {
			t.Fatalf("query %q rejected: %v", query, err)
		}
		if start.Format(time.DateOnly) != "2026-01-01" || end.Format(time.DateOnly) != "2026-01-31" {
			t.Fatalf("unexpected range: %s - %s", start, end)
		}
	}
}

func TestEvalAnalyticsPeriodRejectsMissingOrInvalidDate(t *testing.T) {
	for _, query := range []string{"?before_since=2026-01-01", "?before_since=2026-02-01&before_until=2026-01-01", "?before_since=not-a-date&before_until=2026-01-02"} {
		request := httptest.NewRequest(http.MethodGet, "/admin/eval-lab/input-composition"+query, nil)
		if _, _, err := evalAnalyticsPeriod(request, "before_since", "before_until"); err == nil {
			t.Fatalf("query %q unexpectedly accepted", query)
		}
	}
}

func TestEvalAnalyticsDatesRejectsFuturePeriod(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/admin/eval-lab/backtests?start_date=2999-01-01&end_date=2999-01-02", nil)
	if _, _, err := evalAnalyticsDates(request, "start_date", "end_date"); err == nil {
		t.Fatal("future analytics range unexpectedly accepted")
	}
}
