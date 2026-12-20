package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/repository"
)

type pixovueTokenRepo interface {
	ReplaceToken(context.Context, string, []byte, string) (repository.PixovueTokenStatus, error)
	TokenStatus(context.Context, string) (*repository.PixovueTokenStatus, error)
	RevokeToken(context.Context, string) error
}

type pixovueUsageRepo interface {
	UsageSummary(context.Context, string, time.Time, time.Time) (repository.PixovueUsageSummary, error)
	PixovueProcessingSummary(context.Context, string, time.Time, time.Time) (repository.PixovueProcessingSummary, error)
	PixovueQualitySummary(context.Context, string, time.Time, time.Time) ([]repository.MCPQualityMetrics, error)
}

type PixovueIntegrationHandler struct {
	tokens pixovueTokenRepo
	usage  pixovueUsageRepo
	prefix string
}

func NewPixovueIntegrationHandler(tokens pixovueTokenRepo, usage pixovueUsageRepo) *PixovueIntegrationHandler {
	return &PixovueIntegrationHandler{tokens: tokens, usage: usage, prefix: "pxv_"}
}

func NewPixovueNewsTokenHandler(tokens pixovueTokenRepo) *PixovueIntegrationHandler {
	return &PixovueIntegrationHandler{tokens: tokens, prefix: "pxn_"}
}

type pixovueTokenResponse struct {
	Configured bool       `json:"configured"`
	CreatedAt  *time.Time `json:"created_at,omitempty"`
	LastFour   string     `json:"last_four,omitempty"`
}

func (h *PixovueIntegrationHandler) CreateToken(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	randomPart := make([]byte, 32)
	if _, err := rand.Read(randomPart); err != nil {
		writeRepoError(w, err)
		return
	}
	token := h.prefix + base64.RawURLEncoding.EncodeToString(randomPart)
	hash := sha256.Sum256([]byte(token))
	lastFour := token[len(token)-4:]
	status, err := h.tokens.ReplaceToken(r.Context(), userID, hash[:], lastFour)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, map[string]any{"token": token, "created_at": status.CreatedAt, "last_four": status.LastFour})
}

func (h *PixovueIntegrationHandler) TokenStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.tokens.TokenStatus(r.Context(), middleware.GetUserID(r))
	if err != nil {
		writeRepoError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	response := pixovueTokenResponse{Configured: status != nil}
	if status != nil {
		response.CreatedAt = &status.CreatedAt
		response.LastFour = status.LastFour
	}
	writeJSON(w, response)
}

func (h *PixovueIntegrationHandler) RevokeToken(w http.ResponseWriter, r *http.Request) {
	if err := h.tokens.RevokeToken(r.Context(), middleware.GetUserID(r)); err != nil {
		writeRepoError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, map[string]bool{"revoked": true})
}

type pixovuePeriodSummary struct {
	PeriodJST          string                         `json:"period_jst"`
	UsageCalls         int64                          `json:"usage_calls"`
	EstimatedCostUSD   float64                        `json:"estimated_cost_usd"`
	ArticlesCreated    int64                          `json:"articles_created"`
	ArticlesSummarized int64                          `json:"articles_summarized"`
	Quality            []repository.MCPQualityMetrics `json:"quality_evaluations"`
}

type pixovueSummaryResponse struct {
	AsOf    string               `json:"as_of"`
	AsOfJST string               `json:"as_of_jst"`
	Today   pixovuePeriodSummary `json:"today"`
	Month   pixovuePeriodSummary `json:"month"`
}

func (h *PixovueIntegrationHandler) Summary(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	location, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		writeRepoError(w, err)
		return
	}
	now := time.Now().In(location)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, location)
	today, err := h.periodSummary(ctx, userID, now.Format("2006-01-02"), todayStart, now)
	if err != nil {
		writePixovueSummaryError(w, err)
		return
	}
	month, err := h.periodSummary(ctx, userID, now.Format("2006-01"), monthStart, now)
	if err != nil {
		writePixovueSummaryError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, pixovueSummaryResponse{AsOf: now.Format(time.RFC3339), AsOfJST: now.Format("2006-01-02"), Today: today, Month: month})
}

func (h *PixovueIntegrationHandler) periodSummary(ctx context.Context, userID, periodKey string, start, end time.Time) (pixovuePeriodSummary, error) {
	usage, err := h.usage.UsageSummary(ctx, userID, start, end)
	if err != nil {
		return pixovuePeriodSummary{}, &pixovueSummaryQueryError{stage: "usage", err: err}
	}
	stats, err := h.usage.PixovueProcessingSummary(ctx, userID, start, end)
	if err != nil {
		return pixovuePeriodSummary{}, &pixovueSummaryQueryError{stage: "processing", err: err}
	}
	quality, err := h.usage.PixovueQualitySummary(ctx, userID, start, end)
	if err != nil {
		return pixovuePeriodSummary{}, &pixovueSummaryQueryError{stage: "quality", err: err}
	}
	return pixovuePeriodSummary{
		PeriodJST: periodKey, UsageCalls: usage.Calls, EstimatedCostUSD: usage.EstimatedCostUSD,
		ArticlesCreated: stats.ArticlesCreated, ArticlesSummarized: stats.ArticlesSummarized, Quality: quality,
	}, nil
}

type pixovueSummaryQueryError struct {
	stage string
	err   error
}

func (e *pixovueSummaryQueryError) Error() string { return e.stage + " summary query failed" }
func (e *pixovueSummaryQueryError) Unwrap() error { return e.err }

func writePixovueSummaryError(w http.ResponseWriter, err error) {
	stage := "unknown"
	var queryErr *pixovueSummaryQueryError
	if errors.As(err, &queryErr) {
		stage = queryErr.stage
	}
	if errors.Is(err, context.DeadlineExceeded) {
		log.Printf("Pixovue summary failed stage=%s timeout=true", stage)
		http.Error(w, "summary temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	log.Printf("Pixovue summary failed stage=%s timeout=false", stage)
	writeRepoError(w, fmt.Errorf("Pixovue summary %s query error", stage))
}
