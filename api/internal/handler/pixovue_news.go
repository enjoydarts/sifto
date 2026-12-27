package handler

import (
	"context"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/google/uuid"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

type pixovueNewsReader interface {
	LatestNews(context.Context, string, time.Time, bool) ([]repository.PixovueNewsItem, error)
	NewsPart(context.Context, string, time.Time, string, int, string) ([]repository.PixovueNewsItem, error)
}

type PixovueNewsHandler struct{ news pixovueNewsReader }

func NewPixovueNewsHandler(news pixovueNewsReader) *PixovueNewsHandler {
	return &PixovueNewsHandler{news: news}
}

func (h *PixovueNewsHandler) News(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	paged := r.Header.Get("X-Pixovue-Summary") == "paged"
	var id, revision string
	var part int
	if r.URL.RawQuery != "" {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if !paged || err != nil || len(query) != 3 || len(query["id"]) != 1 || len(query["part"]) != 1 || len(query["revision"]) != 1 {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		id, revision = query.Get("id"), query.Get("revision")
		parsedID, err := uuid.Parse(id)
		partText := query.Get("part")
		if err != nil || parsedID.String() != id || !regexp.MustCompile(`^(0|[1-9][0-9]*)$`).MatchString(partText) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(revision) {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		n, err := strconv.ParseUint(partText, 10, 31)
		if err != nil || n > 1048575 {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		part = int(n)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var items []repository.PixovueNewsItem
	var err error
	if id != "" {
		items, err = h.news.NewsPart(ctx, userID, time.Now().UTC(), id, part, revision)
	} else {
		items, err = h.news.LatestNews(ctx, userID, time.Now().UTC(), paged)
	}
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if id != "" && len(items) != 1 {
		http.NotFound(w, r)
		return
	}

	if items == nil {
		items = []repository.PixovueNewsItem{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, map[string]any{"items": items})
}
