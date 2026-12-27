package handler

import (
	"context"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"net/http"
	"time"
)

type pixovueNewsReader interface {
	LatestNews(context.Context, string, time.Time, bool) ([]repository.PixovueNewsItem, error)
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
	if r.URL.RawQuery != "" {
		http.Error(w, "bad query", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	items, err := h.news.LatestNews(ctx, userID, time.Now().UTC(), r.Header.Get("X-Pixovue-Summary") == "full")
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if items == nil {
		items = []repository.PixovueNewsItem{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, map[string]any{"items": items})
}
