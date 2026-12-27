package handler

import (
	"context"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type newsReaderStub struct {
	owner string
	full  bool
}

func (s *newsReaderStub) LatestNews(_ context.Context, owner string, now time.Time, full bool) ([]repository.PixovueNewsItem, error) {
	s.owner = owner
	s.full = full
	return []repository.PixovueNewsItem{{ID: "synthetic", Title: "Title", Summary: "Summary", SummaryComplete: full, Publisher: "Publisher", PublishedAt: &now, IngestedAt: now}}, nil
}
func TestPixovueNewsResponseIsOwnerScoped(t *testing.T) {
	reader := &newsReaderStub{}
	h := NewPixovueNewsHandler(reader)
	request := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/news", nil)
	request = request.WithContext(context.WithValue(request.Context(), middleware.UserIDKey, "owner"))
	result := httptest.NewRecorder()
	h.News(result, request)
	if result.Code != 200 || reader.owner != "owner" || !strings.Contains(result.Body.String(), `"publisher":"Publisher"`) ||
		!strings.Contains(result.Body.String(), `"published_at":`) || !strings.Contains(result.Body.String(), `"ingested_at":`) {
		t.Fatalf("unexpected result %d", result.Code)
	}
	result = httptest.NewRecorder()
	h.News(result, httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/news", nil))
	if result.Code != 401 {
		t.Fatalf("unauthenticated status %d", result.Code)
	}
}

func TestPixovueNewsFullSummaryOptIn(t *testing.T) {
	for _, tc := range []struct {
		header string
		full   bool
	}{{"", false}, {"full", true}, {"FULL", false}, {"other", false}} {
		reader := &newsReaderStub{}
		req := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/news", nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "owner"))
		if tc.header != "" {
			req.Header.Set("X-Pixovue-Summary", tc.header)
		}
		result := httptest.NewRecorder()
		NewPixovueNewsHandler(reader).News(result, req)
		if result.Code != http.StatusOK || reader.owner != "owner" || reader.full != tc.full {
			t.Fatalf("header %q status %d full %v", tc.header, result.Code, reader.full)
		}
		if strings.Contains(result.Body.String(), `"summary_complete":true`) != tc.full {
			t.Fatalf("unexpected marker for header %q: %s", tc.header, result.Body.String())
		}
	}
}
