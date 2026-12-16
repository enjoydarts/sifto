package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/service"
)

type otariSettings interface {
	Get(ctx context.Context, userID string) (*service.OtariCatalogSnapshot, error)
	Refresh(ctx context.Context, userID string) (*service.OtariCatalogSnapshot, error)
}

type OtariModelsHandler struct{ settings otariSettings }

func NewOtariModelsHandler(settings otariSettings) *OtariModelsHandler {
	return &OtariModelsHandler{settings: settings}
}

func (h *OtariModelsHandler) List(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, h.settings.Get)
}

func (h *OtariModelsHandler) Sync(w http.ResponseWriter, r *http.Request) {
	h.respond(w, r, h.settings.Refresh)
}

func (h *OtariModelsHandler) respond(w http.ResponseWriter, r *http.Request, load func(context.Context, string) (*service.OtariCatalogSnapshot, error)) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	snapshot, err := load(r.Context(), userID)
	if err != nil {
		if errors.Is(err, service.ErrOtariAPIKeyRequired) {
			http.Error(w, err.Error(), http.StatusPreconditionRequired)
			return
		}
		http.Error(w, "failed to fetch Otari.ai models", http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{
		"models": otariModelResponseEntries(snapshot.Models), "fetched_at": snapshot.FetchedAt,
		"recent_changes": snapshot.RecentChanges, "changes_detected_at": snapshot.ChangesDetectedAt,
	})
}

type otariModelListEntry struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Description          string   `json:"description,omitempty"`
	ContextLength        *int     `json:"context_length,omitempty"`
	InputPerMTokUSD      *float64 `json:"input_per_mtok_usd"`
	OutputPerMTokUSD     *float64 `json:"output_per_mtok_usd"`
	CacheReadPerMTokUSD  *float64 `json:"cache_read_per_mtok_usd,omitempty"`
	CacheWritePerMTokUSD *float64 `json:"cache_write_per_mtok_usd,omitempty"`
	SupportedParameters  []string `json:"supported_parameters,omitempty"`
}

func otariModelResponseEntries(models []service.OtariModel) []otariModelListEntry {
	out := make([]otariModelListEntry, 0, len(models))
	for _, m := range models {
		out = append(out, otariModelListEntry{
			ID: service.OtariAliasModelID(m.ID), Name: m.Name, Description: m.Description,
			ContextLength: m.ContextLength, InputPerMTokUSD: m.PromptUSD, OutputPerMTokUSD: m.CompletionUSD,
			CacheReadPerMTokUSD: m.CacheReadUSD, CacheWritePerMTokUSD: m.CacheWriteUSD, SupportedParameters: m.SupportedParams,
		})
	}
	return out
}
