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
	paged bool
	calls int
	found bool
	part  int
}

func (s *newsReaderStub) LatestNews(_ context.Context, owner string, now time.Time, paged bool) ([]repository.PixovueNewsItem, error) {
	s.owner = owner
	s.paged = paged
	s.calls++
	p, n := 0, 2
	item := repository.PixovueNewsItem{ID: "synthetic", Summary: "Summary", Publisher: "Publisher", PublishedAt: &now, IngestedAt: now}
	if paged {
		item.SummaryPart = &p
		item.SummaryParts = &n
		item.SummaryRevision = strings.Repeat("a", 64)
	}
	return []repository.PixovueNewsItem{item}, nil
}
func (s *newsReaderStub) NewsPart(_ context.Context, owner string, _ time.Time, _ string, part int, _ string) ([]repository.PixovueNewsItem, error) {
	s.owner = owner
	s.part = part
	s.calls++
	if !s.found {
		return nil, nil
	}
	return []repository.PixovueNewsItem{{Summary: "tail"}}, nil
}
func TestPixovueNewsRequests(t *testing.T) {
	id := "01234567-89ab-cdef-0123-456789abcdef"
	rev := strings.Repeat("a", 64)
	tests := []struct {
		name, header, query string
		found               bool
		status              int
		calls               int
		paged               bool
	}{
		{"legacy", "", "", false, 200, 1, false}, {"former-full", "full", "", false, 200, 1, false},
		{"paged", "paged", "", false, 200, 1, true}, {"part", "paged", "?id=" + id + "&part=1&revision=" + rev, true, 200, 1, false},
		{"missing", "paged", "?id=" + id + "&part=1&revision=" + rev, false, 404, 1, false},
		{"legacy-query", "", "?id=" + id + "&part=1&revision=" + rev, false, 400, 0, false},
		{"overflow", "paged", "?id=" + id + "&part=1048576&revision=" + rev, false, 400, 0, false},
		{"negative", "paged", "?id=" + id + "&part=-1&revision=" + rev, false, 400, 0, false},
		{"duplicate", "paged", "?id=" + id + "&part=1&part=2&revision=" + rev, false, 400, 0, false},
		{"revision", "paged", "?id=" + id + "&part=1&revision=" + strings.ToUpper(rev), false, 400, 0, false},
		{"bad-uuid", "paged", "?id=bad&part=1&revision=" + rev, false, 400, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reader := &newsReaderStub{found: tc.found}
			req := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/news"+tc.query, nil)
			req = req.WithContext(context.WithValue(req.Context(), middleware.UserIDKey, "owner"))
			req.Header.Set("X-Pixovue-Summary", tc.header)
			result := httptest.NewRecorder()
			NewPixovueNewsHandler(reader).News(result, req)
			if result.Code != tc.status || reader.calls != tc.calls || reader.paged != tc.paged {
				t.Fatalf("status=%d calls=%d paged=%v", result.Code, reader.calls, reader.paged)
			}
			if tc.calls > 0 && reader.owner != "owner" {
				t.Fatal("owner not forwarded")
			}
			if tc.name == "paged" && !strings.Contains(result.Body.String(), `"summary_part":0`) {
				t.Fatal("missing zero part")
			}
			if tc.name == "legacy" && strings.Contains(result.Body.String(), `"summary_part"`) {
				t.Fatal("legacy format changed")
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/api/integrations/pixovue/news", nil)
	result := httptest.NewRecorder()
	NewPixovueNewsHandler(&newsReaderStub{}).News(result, req)
	if result.Code != 401 {
		t.Fatal("unauthorized request accepted")
	}
}
