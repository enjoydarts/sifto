package repository

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMCPOperationsQueriesUsePersistedUserScopedCohorts(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool := testItemQualityEvaluationRepoDB(t)
	userID := uuid.NewString()
	cleanupUser := func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) }
	cleanupUser()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email) VALUES ($1, $2)`, userID, userID+"@mcp-operations.test"); err != nil {
		t.Fatalf("insert test user: %v", err)
	}
	t.Cleanup(cleanupUser)

	var rssSourceID, manualSourceID, rssItemID, manualItemID string
	if err := pool.QueryRow(ctx, `INSERT INTO sources (user_id, url, type, title) VALUES ($1, $2, 'rss', 'rss') RETURNING id`, userID, "https://rss-"+userID+".test/feed").Scan(&rssSourceID); err != nil {
		t.Fatalf("insert RSS source: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sources (user_id, url, type, title) VALUES ($1, $2, 'manual', 'manual') RETURNING id`, userID, "https://manual-"+userID+".test/feed").Scan(&manualSourceID); err != nil {
		t.Fatalf("insert manual source: %v", err)
	}
	loc := time.FixedZone("JST", 9*60*60)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	until := since.AddDate(0, 0, 2)
	createdAt := since.Add(time.Hour)
	fetchedAt := createdAt.Add(time.Second)
	factsAt := fetchedAt.Add(time.Second)
	summarizedAt := factsAt.Add(time.Second)
	if err := pool.QueryRow(ctx, `INSERT INTO items (source_id, url, title, status, created_at, fetched_at) VALUES ($1, $2, 'rss item', 'summarized', $3, $4) RETURNING id`, rssSourceID, "https://rss-"+userID+".test/item", createdAt, fetchedAt).Scan(&rssItemID); err != nil {
		t.Fatalf("insert RSS item: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO items (source_id, url, title, status, created_at, fetched_at) VALUES ($1, $2, 'manual item', 'summarized', $3, $4) RETURNING id`, manualSourceID, "https://manual-"+userID+".test/item", createdAt, fetchedAt).Scan(&manualItemID); err != nil {
		t.Fatalf("insert manual item: %v", err)
	}
	for _, itemID := range []string{rssItemID, manualItemID} {
		if _, err := pool.Exec(ctx, `INSERT INTO item_facts (item_id, facts, extracted_at) VALUES ($1, '[]'::jsonb, $2)`, itemID, factsAt); err != nil {
			t.Fatalf("insert facts: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO item_summaries (item_id, summary, summarized_at) VALUES ($1, 'summary', $2)`, itemID, summarizedAt); err != nil {
			t.Fatalf("insert summary: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO llm_execution_events (user_id, item_id, provider, model, purpose, status, attempt_index, error_kind, worker_elapsed_ms, used_fallback, created_at)
		VALUES
		($1, $2, 'openai', 'model-a', 'summary', 'success', 0, NULL, 100, false, $4),
		($1, $2, 'openai', 'model-a', 'summary', 'failure', 1, 'timeout', 200, true, $4),
		($1, $3, 'openai', 'model-a', 'summary', 'success', 0, NULL, NULL, NULL, $4),
		($1, $3, 'anthropic', 'model-b', 'facts', 'failure', 0, 'parse_error', 300, false, $4)`, userID, rssItemID, manualItemID, since.Add(time.Hour)); err != nil {
		t.Fatalf("insert execution events: %v", err)
	}
	for itemID, evaluation := range map[string]struct {
		decision string
		score    float64
		latency  int
	}{
		rssItemID:    {decision: "accepted", score: 0.8, latency: 100},
		manualItemID: {decision: "escalated", score: 0.6, latency: 300},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO item_quality_evaluations (
				item_id, kind, attempt_index, provider, requested_model, model, aggregate_score, minimum_score, minimum_confidence,
				quality_threshold, confidence_threshold, gate_policy_version, decision, latency_ms, created_at
			) VALUES ($1, 'facts', 0, 'jev', 'jev-test', 'jev-test', $2, $2, 0.9, 0.7, 0.8, 'test-v1', $3, $4, $5)`, itemID, evaluation.score, evaluation.decision, evaluation.latency, since.Add(time.Hour)); err != nil {
			t.Fatalf("insert quality evaluation: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO item_quality_evaluations (
			item_id, kind, attempt_index, provider, requested_model, model, aggregate_score, minimum_score, minimum_confidence,
			quality_threshold, confidence_threshold, gate_policy_version, decision, latency_ms, created_at
		) VALUES ($1, 'faithfulness', 0, 'jev', 'jev-test', 'jev-test', 0.9, 0.9, 0.9, 0.7, 0.8, 'test-v1', 'accepted', 150, $2)`, rssItemID, since.Add(time.Hour)); err != nil {
		t.Fatalf("insert faithfulness quality evaluation: %v", err)
	}

	repo := NewLLMUsageLogRepo(pool)
	query := MCPOperationsQuery{Since: since, Until: until, Timezone: "Asia/Tokyo", Granularity: "day"}
	pixovueProcessing, err := repo.PixovueProcessingSummary(ctx, userID, since, until)
	if err != nil {
		t.Fatalf("PixovueProcessingSummary: %v", err)
	}
	if pixovueProcessing.ArticlesCreated != 2 || pixovueProcessing.ArticlesSummarized != 2 {
		t.Fatalf("unexpected Pixovue article totals: %#v", pixovueProcessing)
	}
	pixovueQuality, err := repo.PixovueQualitySummary(ctx, userID, since, until)
	if err != nil {
		t.Fatalf("PixovueQualitySummary: %v", err)
	}
	if len(pixovueQuality) != 2 || pixovueQuality[0].Kind != "facts" || pixovueQuality[0].Evaluations != 2 || pixovueQuality[0].Accepted != 1 {
		t.Fatalf("unexpected Pixovue quality groups: %#v", pixovueQuality)
	}
	processing, err := repo.GetMCPProcessingStats(ctx, userID, query)
	if err != nil {
		t.Fatalf("GetMCPProcessingStats: %v", err)
	}
	if processing.ArticlesCreated != 2 || processing.RSSArticlesCreated != 1 || processing.ManualArticlesCreated != 1 || processing.ArticlesSummarized != 2 {
		t.Fatalf("unexpected article cohorts: %#v", processing)
	}
	if processing.CompleteElapsedSamples != 2 || processing.AvgCompleteElapsedMS == nil || math.Abs(*processing.AvgCompleteElapsedMS-3000) > 0.01 {
		t.Fatalf("unexpected article completion elapsed metrics: %#v", processing)
	}

	timeline, err := repo.GetMCPProcessingTimeline(ctx, userID, query)
	if err != nil {
		t.Fatalf("GetMCPProcessingTimeline: %v", err)
	}
	if timeline.RSSSourceCount != 1 || timeline.EnabledRSSSourceCount != 1 || len(timeline.Buckets) != 2 {
		t.Fatalf("unexpected timeline/source counts: %#v", timeline)
	}
	if timeline.Buckets[0].ArticlesCreated != 2 || timeline.Buckets[0].RSSArticlesCreated != 1 || timeline.Buckets[0].ArticlesSummarized != 2 || timeline.Buckets[1].ArticlesCreated != 0 {
		t.Fatalf("unexpected zero-filled daily buckets: %#v", timeline.Buckets)
	}

	performance, err := repo.GetMCPModelPerformance(ctx, userID, query)
	if err != nil {
		t.Fatalf("GetMCPModelPerformance: %v", err)
	}
	if len(performance) != 2 || performance[0].Model != "model-a" {
		t.Fatalf("unexpected model performance groups: %#v", performance)
	}
	modelA := performance[0]
	if modelA.Attempts != 3 || modelA.ErrorsByKind["timeout"] != 1 || modelA.WorkerElapsedSamples != 2 || modelA.FallbackMeasuredAttempts != 2 || modelA.FallbackAttempts != 1 || modelA.FallbackRatePct == nil || *modelA.FallbackRatePct != 50 {
		t.Fatalf("unexpected model A metrics: %#v", modelA)
	}
	if modelA.P95WorkerElapsedMS == nil || math.Abs(*modelA.P95WorkerElapsedMS-195) > 0.01 {
		t.Fatalf("unexpected model worker duration percentiles: %#v", modelA)
	}
	modelB := performance[1]
	if modelB.ErrorsByKind["parse_error"] != 1 {
		t.Fatalf("parse error was not preserved: %#v", modelB)
	}

	pipeline, err := repo.GetMCPPipelineStats(ctx, userID, query)
	if err != nil {
		t.Fatalf("GetMCPPipelineStats: %v", err)
	}
	if len(pipeline) != 2 || pipeline[0].Purpose != "facts" || pipeline[0].ErrorsByKind["parse_error"] != 1 {
		t.Fatalf("unexpected pipeline groups: %#v", pipeline)
	}

	quality, err := repo.GetMCPQualityMetrics(ctx, userID, query)
	if err != nil {
		t.Fatalf("GetMCPQualityMetrics: %v", err)
	}
	if len(quality) != 2 || quality[0].Kind != "facts" || quality[0].Evaluations != 2 || quality[0].Articles != 2 || quality[0].AcceptedRatePct == nil || *quality[0].AcceptedRatePct != 50 {
		t.Fatalf("unexpected quality metrics: %#v", quality)
	}
	if quality[0].P95LatencyMS == nil || math.Abs(*quality[0].P95LatencyMS-290) > 0.01 {
		t.Fatalf("unexpected quality latency percentiles: %#v", quality[0])
	}
	for _, alias := range []struct{ purpose, kind string }{
		{purpose: "facts_check_precheck", kind: "facts"},
		{purpose: "faithfulness_check_precheck", kind: "faithfulness"},
		{purpose: "summary", kind: "faithfulness"},
	} {
		filteredQuery := query
		filteredQuery.Purpose = alias.purpose
		filtered, err := repo.GetMCPQualityMetrics(ctx, userID, filteredQuery)
		if err != nil {
			t.Fatalf("GetMCPQualityMetrics(%q): %v", alias.purpose, err)
		}
		if len(filtered) != 1 || filtered[0].Kind != alias.kind {
			t.Fatalf("quality purpose %q should select kind %q, got %#v", alias.purpose, alias.kind, filtered)
		}
	}
}
