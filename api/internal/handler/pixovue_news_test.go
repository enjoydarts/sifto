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

type newsReaderStub struct{ owner string }

func (s *newsReaderStub) LatestNews(_ context.Context, owner string, now time.Time) ([]repository.PixovueNewsItem, error) {
	s.owner = owner
	return []repository.PixovueNewsItem{{ID: "synthetic", Title: "Title", Summary: "Summary", Publisher: "Publisher", PublishedAt: &now, IngestedAt: now}}, nil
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
