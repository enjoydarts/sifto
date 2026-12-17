package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MCPOperationsQuery is a user-scoped half-open range for operational reports.
// Since and Until are UTC instants. Empty filters include all matching values.
type MCPOperationsQuery struct {
	Since       time.Time
	Until       time.Time
	Provider    string
	Model       string
	Purpose     string
	Timezone    string
	Granularity string
}

type MCPProcessingStats struct {
	PeriodStart            time.Time        `json:"period_start"`
	PeriodEnd              time.Time        `json:"period_end"`
	ArticlesCreated        int64            `json:"articles_created"`
	RSSArticlesCreated     int64            `json:"rss_articles_created"`
	ManualArticlesCreated  int64            `json:"manual_articles_created"`
	ArticlesFetched        int64            `json:"fetched_in_period"`
	ArticlesFactsReady     int64            `json:"facts_extracted_in_period"`
	ArticlesSummarized     int64            `json:"summarized_in_period"`
	CreatedStatusCounts    map[string]int64 `json:"created_status_counts"`
	AvgFetchElapsedMS      *float64         `json:"avg_fetch_stage_elapsed_ms"`
	AvgFactsElapsedMS      *float64         `json:"avg_facts_stage_elapsed_ms"`
	AvgSummaryElapsedMS    *float64         `json:"avg_summary_stage_elapsed_ms"`
	CompleteElapsedSamples int64            `json:"article_complete_elapsed_samples"`
	AvgCompleteElapsedMS   *float64         `json:"avg_article_complete_elapsed_ms"`
	P50CompleteElapsedMS   *float64         `json:"p50_article_complete_elapsed_ms"`
	P95CompleteElapsedMS   *float64         `json:"p95_article_complete_elapsed_ms"`
	P99CompleteElapsedMS   *float64         `json:"p99_article_complete_elapsed_ms"`
}

type MCPModelPerformance struct {
	Provider                 string             `json:"provider"`
	Model                    string             `json:"model"`
	Purpose                  string             `json:"purpose"`
	Attempts                 int64              `json:"attempts"`
	Successes                int64              `json:"successes"`
	Failures                 int64              `json:"failures"`
	UncategorizedFailures    int64              `json:"uncategorized_failures"`
	ErrorsByKind             map[string]int64   `json:"errors_by_kind"`
	ErrorKindRatesPct        map[string]float64 `json:"error_kind_rates_pct"`
	Retries                  int64              `json:"retries"`
	EmptyResponses           int64              `json:"empty_responses"`
	Articles                 int64              `json:"articles"`
	SuccessRatePct           *float64           `json:"success_rate_pct"`
	FailureRatePct           *float64           `json:"failure_rate_pct"`
	RetryRatePct             *float64           `json:"retry_rate_pct"`
	WorkerElapsedSamples     int64              `json:"worker_elapsed_samples"`
	AvgWorkerElapsedMS       *float64           `json:"avg_worker_elapsed_ms"`
	P50WorkerElapsedMS       *float64           `json:"p50_worker_elapsed_ms"`
	P95WorkerElapsedMS       *float64           `json:"p95_worker_elapsed_ms"`
	P99WorkerElapsedMS       *float64           `json:"p99_worker_elapsed_ms"`
	FallbackMeasuredAttempts int64              `json:"fallback_measured_attempts"`
	FallbackAttempts         int64              `json:"fallback_attempts"`
	FallbackRatePct          *float64           `json:"fallback_rate_pct"`
}

type MCPPipelineStats struct {
	Purpose                  string             `json:"purpose"`
	Attempts                 int64              `json:"attempts"`
	Successes                int64              `json:"successes"`
	Failures                 int64              `json:"failures"`
	UncategorizedFailures    int64              `json:"uncategorized_failures"`
	ErrorsByKind             map[string]int64   `json:"errors_by_kind"`
	ErrorKindRatesPct        map[string]float64 `json:"error_kind_rates_pct"`
	Retries                  int64              `json:"retries"`
	EmptyResponses           int64              `json:"empty_responses"`
	Articles                 int64              `json:"articles"`
	SuccessRatePct           *float64           `json:"success_rate_pct"`
	FailureRatePct           *float64           `json:"failure_rate_pct"`
	RetryRatePct             *float64           `json:"retry_rate_pct"`
	WorkerElapsedSamples     int64              `json:"worker_elapsed_samples"`
	AvgWorkerElapsedMS       *float64           `json:"avg_worker_elapsed_ms"`
	P50WorkerElapsedMS       *float64           `json:"p50_worker_elapsed_ms"`
	P95WorkerElapsedMS       *float64           `json:"p95_worker_elapsed_ms"`
	P99WorkerElapsedMS       *float64           `json:"p99_worker_elapsed_ms"`
	FallbackMeasuredAttempts int64              `json:"fallback_measured_attempts"`
	FallbackAttempts         int64              `json:"fallback_attempts"`
	FallbackRatePct          *float64           `json:"fallback_rate_pct"`
}

type MCPQualityMetrics struct {
	Kind             string   `json:"kind"`
	Provider         string   `json:"provider"`
	Model            string   `json:"model"`
	Evaluations      int64    `json:"evaluations"`
	Articles         int64    `json:"articles"`
	Accepted         int64    `json:"accepted"`
	Escalated        int64    `json:"escalated"`
	Errors           int64    `json:"errors"`
	AcceptedRatePct  *float64 `json:"accepted_rate_pct"`
	EscalatedRatePct *float64 `json:"escalated_rate_pct"`
	ErrorRatePct     *float64 `json:"error_rate_pct"`
	AvgScore         *float64 `json:"avg_score"`
	AvgMinConfidence *float64 `json:"avg_minimum_confidence"`
	AvgLatencyMS     *float64 `json:"avg_latency_ms"`
	P50Score         *float64 `json:"p50_score"`
	P95Score         *float64 `json:"p95_score"`
	P99Score         *float64 `json:"p99_score"`
	P50LatencyMS     *float64 `json:"p50_latency_ms"`
	P95LatencyMS     *float64 `json:"p95_latency_ms"`
	P99LatencyMS     *float64 `json:"p99_latency_ms"`
}

type MCPProcessingTimeline struct {
	RSSSourceCount        int64                         `json:"rss_source_count"`
	EnabledRSSSourceCount int64                         `json:"enabled_rss_source_count"`
	Buckets               []MCPProcessingTimelineBucket `json:"buckets"`
}

type MCPProcessingTimelineBucket struct {
	Bucket             string `json:"bucket"`
	ArticlesCreated    int64  `json:"articles_created"`
	RSSArticlesCreated int64  `json:"rss_articles_created"`
	ArticlesFetched    int64  `json:"articles_fetched"`
	ArticlesFactsReady int64  `json:"articles_facts_ready"`
	ArticlesSummarized int64  `json:"articles_summarized"`
}

func validateMCPOperationsQuery(query MCPOperationsQuery) error {
	if query.Since.IsZero() || query.Until.IsZero() || !query.Until.After(query.Since) {
		return fmt.Errorf("MCP operations query requires a valid [since, until) range")
	}
	return nil
}

func (r *LLMUsageLogRepo) GetMCPProcessingTimeline(ctx context.Context, userID string, query MCPOperationsQuery) (MCPProcessingTimeline, error) {
	if err := validateMCPOperationsQuery(query); err != nil {
		return MCPProcessingTimeline{}, err
	}
	timezone := strings.TrimSpace(query.Timezone)
	if timezone == "" {
		timezone = "Asia/Tokyo"
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" {
		return MCPProcessingTimeline{}, fmt.Errorf("invalid timezone %q", timezone)
	}
	granularity := strings.ToLower(strings.TrimSpace(query.Granularity))
	if granularity == "" {
		granularity = "day"
	}
	if granularity != "day" && granularity != "week" && granularity != "month" {
		return MCPProcessingTimeline{}, fmt.Errorf("granularity must be day, week, or month")
	}
	rows, err := r.db.Query(ctx, `
		WITH buckets AS (
			SELECT generate_series(
				date_trunc($4, $2::timestamptz AT TIME ZONE $1)::timestamp,
				date_trunc($4, ($3::timestamptz - INTERVAL '1 microsecond') AT TIME ZONE $1)::timestamp,
				CASE $4 WHEN 'week' THEN INTERVAL '1 week' WHEN 'month' THEN INTERVAL '1 month' ELSE INTERVAL '1 day' END
			)::date AS bucket
		), created AS (
			SELECT date_trunc($4, i.created_at AT TIME ZONE $1)::date AS bucket,
			       COUNT(DISTINCT i.id)::bigint AS articles,
			       COUNT(DISTINCT i.id) FILTER (WHERE s.type = 'rss')::bigint AS rss_articles
			FROM items i JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $5 AND i.deleted_at IS NULL AND i.created_at >= $2 AND i.created_at < $3
			GROUP BY 1
		), fetched AS (
			SELECT date_trunc($4, i.fetched_at AT TIME ZONE $1)::date AS bucket, COUNT(DISTINCT i.id)::bigint AS articles
			FROM items i JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $5 AND i.deleted_at IS NULL AND i.fetched_at >= $2 AND i.fetched_at < $3
			GROUP BY 1
		), facts AS (
			SELECT date_trunc($4, f.extracted_at AT TIME ZONE $1)::date AS bucket, COUNT(DISTINCT f.item_id)::bigint AS articles
			FROM item_facts f JOIN items i ON i.id = f.item_id JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $5 AND i.deleted_at IS NULL AND f.extracted_at >= $2 AND f.extracted_at < $3
			GROUP BY 1
		), summaries AS (
			SELECT date_trunc($4, sm.summarized_at AT TIME ZONE $1)::date AS bucket, COUNT(DISTINCT sm.item_id)::bigint AS articles
			FROM item_summaries sm JOIN items i ON i.id = sm.item_id JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $5 AND i.deleted_at IS NULL AND sm.summarized_at >= $2 AND sm.summarized_at < $3
			GROUP BY 1
		)
		SELECT b.bucket::text, COALESCE(c.articles, 0)::bigint, COALESCE(c.rss_articles, 0)::bigint, COALESCE(f.articles, 0)::bigint,
		       COALESCE(x.articles, 0)::bigint, COALESCE(sm.articles, 0)::bigint
		FROM buckets b
		LEFT JOIN created c USING (bucket)
		LEFT JOIN fetched f USING (bucket)
		LEFT JOIN facts x USING (bucket)
		LEFT JOIN summaries sm USING (bucket)
		ORDER BY b.bucket`, timezone, query.Since, query.Until, granularity, userID)
	if err != nil {
		return MCPProcessingTimeline{}, err
	}
	defer rows.Close()
	result := MCPProcessingTimeline{Buckets: make([]MCPProcessingTimelineBucket, 0)}
	for rows.Next() {
		var item MCPProcessingTimelineBucket
		if err := rows.Scan(&item.Bucket, &item.ArticlesCreated, &item.RSSArticlesCreated, &item.ArticlesFetched, &item.ArticlesFactsReady, &item.ArticlesSummarized); err != nil {
			return MCPProcessingTimeline{}, err
		}
		result.Buckets = append(result.Buckets, item)
	}
	if err := rows.Err(); err != nil {
		return MCPProcessingTimeline{}, err
	}
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE enabled)::bigint, COUNT(*)::bigint FROM sources WHERE user_id = $1 AND type = 'rss'`, userID).Scan(&result.EnabledRSSSourceCount, &result.RSSSourceCount); err != nil {
		return MCPProcessingTimeline{}, err
	}
	return result, nil
}

func (r *LLMUsageLogRepo) GetMCPProcessingStats(ctx context.Context, userID string, query MCPOperationsQuery) (MCPProcessingStats, error) {
	if err := validateMCPOperationsQuery(query); err != nil {
		return MCPProcessingStats{}, err
	}
	var result MCPProcessingStats
	var newCount, fetchedCount, factsCount, summarizedCount, failedCount int64
	var avgFetch, avgFacts, avgSummary *float64
	err := r.db.QueryRow(ctx, `
	WITH created_items AS (
			SELECT i.id, i.status, s.type AS source_type
			FROM items i JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $1 AND i.deleted_at IS NULL AND i.created_at >= $2 AND i.created_at < $3
		), fetched_items AS (
			SELECT i.id, i.created_at, i.fetched_at
			FROM items i JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $1 AND i.deleted_at IS NULL AND i.fetched_at >= $2 AND i.fetched_at < $3
		), facts_items AS (
			SELECT f.item_id, i.fetched_at, f.extracted_at
			FROM item_facts f JOIN items i ON i.id = f.item_id JOIN sources s ON s.id = i.source_id
			WHERE s.user_id = $1 AND i.deleted_at IS NULL AND f.extracted_at >= $2 AND f.extracted_at < $3
		), summarized_items AS (
			SELECT sm.item_id, i.created_at, f.extracted_at, sm.summarized_at
			FROM item_summaries sm JOIN items i ON i.id = sm.item_id JOIN sources s ON s.id = i.source_id
			LEFT JOIN item_facts f ON f.item_id = sm.item_id
			WHERE s.user_id = $1 AND i.deleted_at IS NULL AND sm.summarized_at >= $2 AND sm.summarized_at < $3
		)
		SELECT
			(SELECT COUNT(*) FROM created_items)::bigint,
			(SELECT COUNT(*) FROM created_items WHERE source_type = 'rss')::bigint,
			(SELECT COUNT(*) FROM created_items WHERE source_type = 'manual')::bigint,
			(SELECT COUNT(*) FROM fetched_items)::bigint,
			(SELECT COUNT(*) FROM facts_items)::bigint,
			(SELECT COUNT(*) FROM summarized_items)::bigint,
			(SELECT COUNT(*) FROM created_items WHERE status = 'new')::bigint,
			(SELECT COUNT(*) FROM created_items WHERE status = 'fetched')::bigint,
			(SELECT COUNT(*) FROM created_items WHERE status = 'facts_extracted')::bigint,
			(SELECT COUNT(*) FROM created_items WHERE status = 'summarized')::bigint,
			(SELECT COUNT(*) FROM created_items WHERE status = 'failed')::bigint,
			(SELECT AVG(EXTRACT(EPOCH FROM fetched_at - created_at) * 1000) FROM fetched_items WHERE fetched_at >= created_at),
			(SELECT AVG(EXTRACT(EPOCH FROM extracted_at - fetched_at) * 1000) FROM facts_items WHERE fetched_at IS NOT NULL AND extracted_at >= fetched_at),
			(SELECT AVG(EXTRACT(EPOCH FROM summarized_at - extracted_at) * 1000) FROM summarized_items WHERE extracted_at IS NOT NULL AND summarized_at >= extracted_at),
			(SELECT COUNT(*) FROM summarized_items WHERE summarized_at >= created_at)::bigint,
			(SELECT AVG(EXTRACT(EPOCH FROM summarized_at - created_at) * 1000) FROM summarized_items WHERE summarized_at >= created_at),
			(SELECT percentile_cont(0.50) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM summarized_at - created_at) * 1000) FROM summarized_items WHERE summarized_at >= created_at),
			(SELECT percentile_cont(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM summarized_at - created_at) * 1000) FROM summarized_items WHERE summarized_at >= created_at),
			(SELECT percentile_cont(0.99) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM summarized_at - created_at) * 1000) FROM summarized_items WHERE summarized_at >= created_at)`, userID, query.Since, query.Until).Scan(
		&result.ArticlesCreated, &result.RSSArticlesCreated, &result.ManualArticlesCreated,
		&result.ArticlesFetched, &result.ArticlesFactsReady, &result.ArticlesSummarized,
		&newCount, &fetchedCount, &factsCount, &summarizedCount, &failedCount,
		&avgFetch, &avgFacts, &avgSummary,
		&result.CompleteElapsedSamples, &result.AvgCompleteElapsedMS, &result.P50CompleteElapsedMS, &result.P95CompleteElapsedMS, &result.P99CompleteElapsedMS,
	)
	if err != nil {
		return MCPProcessingStats{}, err
	}
	result.PeriodStart, result.PeriodEnd = query.Since, query.Until
	result.CreatedStatusCounts = map[string]int64{
		"new": newCount, "fetched": fetchedCount, "facts_extracted": factsCount,
		"summarized": summarizedCount, "failed": failedCount,
	}
	result.AvgFetchElapsedMS, result.AvgFactsElapsedMS, result.AvgSummaryElapsedMS = avgFetch, avgFacts, avgSummary
	return result, nil
}

func (r *LLMUsageLogRepo) GetMCPModelPerformance(ctx context.Context, userID string, query MCPOperationsQuery) ([]MCPModelPerformance, error) {
	if err := validateMCPOperationsQuery(query); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		WITH error_totals AS (
			SELECT provider, model, purpose, jsonb_object_agg(error_kind, error_count) AS errors_by_kind
			FROM (
				SELECT e.provider, e.model, e.purpose, e.error_kind, COUNT(*)::bigint AS error_count
				FROM llm_execution_events e
				WHERE e.user_id = $1 AND e.created_at >= $2 AND e.created_at < $3 AND e.status = 'failure' AND e.error_kind IS NOT NULL
				  AND ($4 = '' OR e.provider = $4) AND ($5 = '' OR e.model = $5) AND ($6 = '' OR e.purpose = $6)
				GROUP BY e.provider, e.model, e.purpose, e.error_kind
			) error_groups
			GROUP BY provider, model, purpose
		), executions AS (
			SELECT e.provider, e.model, e.purpose, COUNT(*)::bigint AS attempts,
			       COUNT(*) FILTER (WHERE e.status = 'success')::bigint AS successes,
			       COUNT(*) FILTER (WHERE e.status = 'failure')::bigint AS failures,
			       COUNT(*) FILTER (WHERE e.status = 'failure' AND e.error_kind IS NULL)::bigint AS uncategorized_failures,
			       COUNT(*) FILTER (WHERE e.attempt_index > 0)::bigint AS retries,
			       COUNT(*) FILTER (WHERE e.empty_response)::bigint AS empty_responses,
			       COUNT(DISTINCT e.item_id)::bigint AS articles,
			       COUNT(*) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::bigint AS worker_elapsed_samples,
			       AVG(e.worker_elapsed_ms)::double precision AS avg_worker_elapsed_ms,
			       percentile_cont(0.50) WITHIN GROUP (ORDER BY e.worker_elapsed_ms) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::double precision AS p50_worker_elapsed_ms,
			       percentile_cont(0.95) WITHIN GROUP (ORDER BY e.worker_elapsed_ms) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::double precision AS p95_worker_elapsed_ms,
			       percentile_cont(0.99) WITHIN GROUP (ORDER BY e.worker_elapsed_ms) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::double precision AS p99_worker_elapsed_ms,
			       COUNT(*) FILTER (WHERE e.used_fallback IS NOT NULL)::bigint AS fallback_measured_attempts,
			       COUNT(*) FILTER (WHERE e.used_fallback IS TRUE)::bigint AS fallback_attempts
			FROM llm_execution_events e
			WHERE e.user_id = $1 AND e.created_at >= $2 AND e.created_at < $3
			  AND ($4 = '' OR e.provider = $4) AND ($5 = '' OR e.model = $5) AND ($6 = '' OR e.purpose = $6)
			GROUP BY e.provider, e.model, e.purpose
		)
		SELECT e.provider, e.model, e.purpose, e.attempts, e.successes, e.failures, e.uncategorized_failures,
		       e.retries, e.empty_responses, e.articles, e.worker_elapsed_samples, e.avg_worker_elapsed_ms,
		       e.p50_worker_elapsed_ms, e.p95_worker_elapsed_ms, e.p99_worker_elapsed_ms,
		       e.fallback_measured_attempts, e.fallback_attempts, COALESCE(x.errors_by_kind, '{}'::jsonb)
		FROM executions e LEFT JOIN error_totals x USING (provider, model, purpose)
		ORDER BY e.attempts DESC, e.provider, e.model, e.purpose`,
		userID, query.Since, query.Until, query.Provider, query.Model, query.Purpose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]MCPModelPerformance, 0)
	for rows.Next() {
		var item MCPModelPerformance
		var errorCounts []byte
		if err := rows.Scan(&item.Provider, &item.Model, &item.Purpose, &item.Attempts, &item.Successes, &item.Failures, &item.UncategorizedFailures,
			&item.Retries, &item.EmptyResponses, &item.Articles, &item.WorkerElapsedSamples, &item.AvgWorkerElapsedMS,
			&item.P50WorkerElapsedMS, &item.P95WorkerElapsedMS, &item.P99WorkerElapsedMS,
			&item.FallbackMeasuredAttempts, &item.FallbackAttempts, &errorCounts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(errorCounts, &item.ErrorsByKind); err != nil {
			return nil, err
		}
		item.SuccessRatePct = mcpPercent(item.Successes, item.Attempts)
		item.FailureRatePct = mcpPercent(item.Failures, item.Attempts)
		item.RetryRatePct = mcpPercent(item.Retries, item.Attempts)
		item.ErrorKindRatesPct = mcpRates(item.ErrorsByKind, item.Attempts)
		item.FallbackRatePct = mcpPercent(item.FallbackAttempts, item.FallbackMeasuredAttempts)
		result = append(result, item)
	}
	return result, rows.Err()
}

func (r *LLMUsageLogRepo) GetMCPPipelineStats(ctx context.Context, userID string, query MCPOperationsQuery) ([]MCPPipelineStats, error) {
	if err := validateMCPOperationsQuery(query); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		WITH error_totals AS (
			SELECT purpose, jsonb_object_agg(error_kind, error_count) AS errors_by_kind
			FROM (
				SELECT e.purpose, e.error_kind, COUNT(*)::bigint AS error_count
				FROM llm_execution_events e
				WHERE e.user_id = $1 AND e.created_at >= $2 AND e.created_at < $3 AND e.status = 'failure' AND e.error_kind IS NOT NULL
				  AND ($4 = '' OR e.provider = $4) AND ($5 = '' OR e.model = $5) AND ($6 = '' OR e.purpose = $6)
				GROUP BY e.purpose, e.error_kind
			) error_groups
			GROUP BY purpose
		), execution_totals AS (
		SELECT e.purpose, COUNT(*)::bigint AS attempts,
		       COUNT(*) FILTER (WHERE e.status = 'success')::bigint AS successes,
		       COUNT(*) FILTER (WHERE e.status = 'failure')::bigint AS failures,
		       COUNT(*) FILTER (WHERE e.status = 'failure' AND e.error_kind IS NULL)::bigint AS uncategorized_failures,
		       COUNT(*) FILTER (WHERE e.attempt_index > 0)::bigint AS retries,
		       COUNT(*) FILTER (WHERE e.empty_response)::bigint AS empty_responses,
	       COUNT(DISTINCT e.item_id)::bigint AS articles,
	       COUNT(*) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::bigint AS worker_elapsed_samples,
	       AVG(e.worker_elapsed_ms)::double precision AS avg_worker_elapsed_ms,
	       percentile_cont(0.50) WITHIN GROUP (ORDER BY e.worker_elapsed_ms) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::double precision AS p50_worker_elapsed_ms,
	       percentile_cont(0.95) WITHIN GROUP (ORDER BY e.worker_elapsed_ms) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::double precision AS p95_worker_elapsed_ms,
	       percentile_cont(0.99) WITHIN GROUP (ORDER BY e.worker_elapsed_ms) FILTER (WHERE e.worker_elapsed_ms IS NOT NULL)::double precision AS p99_worker_elapsed_ms,
	       COUNT(*) FILTER (WHERE e.used_fallback IS NOT NULL)::bigint AS fallback_measured_attempts,
	       COUNT(*) FILTER (WHERE e.used_fallback IS TRUE)::bigint AS fallback_attempts
		FROM llm_execution_events e
		WHERE e.user_id = $1 AND e.created_at >= $2 AND e.created_at < $3
		  AND ($4 = '' OR e.provider = $4) AND ($5 = '' OR e.model = $5) AND ($6 = '' OR e.purpose = $6)
		GROUP BY e.purpose
		)
		SELECT e.purpose, e.attempts, e.successes, e.failures, e.uncategorized_failures, e.retries, e.empty_responses, e.articles,
		       e.worker_elapsed_samples, e.avg_worker_elapsed_ms, e.p50_worker_elapsed_ms, e.p95_worker_elapsed_ms, e.p99_worker_elapsed_ms,
		       e.fallback_measured_attempts, e.fallback_attempts,
		       COALESCE(x.errors_by_kind, '{}'::jsonb)
		FROM execution_totals e LEFT JOIN error_totals x USING (purpose)
		ORDER BY e.purpose`, userID, query.Since, query.Until, query.Provider, query.Model, query.Purpose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]MCPPipelineStats, 0)
	for rows.Next() {
		var item MCPPipelineStats
		var errorCounts []byte
		if err := rows.Scan(&item.Purpose, &item.Attempts, &item.Successes, &item.Failures, &item.UncategorizedFailures, &item.Retries, &item.EmptyResponses, &item.Articles,
			&item.WorkerElapsedSamples, &item.AvgWorkerElapsedMS, &item.P50WorkerElapsedMS, &item.P95WorkerElapsedMS, &item.P99WorkerElapsedMS,
			&item.FallbackMeasuredAttempts, &item.FallbackAttempts, &errorCounts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(errorCounts, &item.ErrorsByKind); err != nil {
			return nil, err
		}
		item.SuccessRatePct = mcpPercent(item.Successes, item.Attempts)
		item.FailureRatePct = mcpPercent(item.Failures, item.Attempts)
		item.RetryRatePct = mcpPercent(item.Retries, item.Attempts)
		item.ErrorKindRatesPct = mcpRates(item.ErrorsByKind, item.Attempts)
		item.FallbackRatePct = mcpPercent(item.FallbackAttempts, item.FallbackMeasuredAttempts)
		result = append(result, item)
	}
	return result, rows.Err()
}

func (r *LLMUsageLogRepo) GetMCPQualityMetrics(ctx context.Context, userID string, query MCPOperationsQuery) ([]MCPQualityMetrics, error) {
	if err := validateMCPOperationsQuery(query); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		SELECT q.kind, q.provider, q.model,
		       COUNT(*)::bigint AS evaluations, COUNT(DISTINCT q.item_id)::bigint AS articles,
		       COUNT(*) FILTER (WHERE q.decision = 'accepted')::bigint AS accepted,
		       COUNT(*) FILTER (WHERE q.decision = 'escalated')::bigint AS escalated,
		       COUNT(*) FILTER (WHERE q.decision = 'error')::bigint AS errors,
		       (COUNT(*) FILTER (WHERE q.decision = 'accepted') * 100.0 / NULLIF(COUNT(*), 0))::double precision AS accepted_rate_pct,
		       (COUNT(*) FILTER (WHERE q.decision = 'escalated') * 100.0 / NULLIF(COUNT(*), 0))::double precision AS escalated_rate_pct,
		       (COUNT(*) FILTER (WHERE q.decision = 'error') * 100.0 / NULLIF(COUNT(*), 0))::double precision AS error_rate_pct,
		       AVG(q.aggregate_score)::double precision,
		       AVG(q.minimum_confidence)::double precision,
		       AVG(q.latency_ms)::double precision,
		       percentile_cont(0.50) WITHIN GROUP (ORDER BY q.aggregate_score)::double precision,
		       percentile_cont(0.95) WITHIN GROUP (ORDER BY q.aggregate_score)::double precision,
		       percentile_cont(0.99) WITHIN GROUP (ORDER BY q.aggregate_score)::double precision,
		       percentile_cont(0.50) WITHIN GROUP (ORDER BY q.latency_ms)::double precision,
		       percentile_cont(0.95) WITHIN GROUP (ORDER BY q.latency_ms)::double precision,
		       percentile_cont(0.99) WITHIN GROUP (ORDER BY q.latency_ms)::double precision
		FROM item_quality_evaluations q
		JOIN items i ON i.id = q.item_id
		JOIN sources s ON s.id = i.source_id
		WHERE s.user_id = $1 AND i.deleted_at IS NULL AND q.created_at >= $2 AND q.created_at < $3
		  AND ($4 = '' OR q.provider = $4) AND ($5 = '' OR q.model = $5)
		  AND ($6 = '' OR q.kind = CASE $6
			WHEN 'summary' THEN 'faithfulness'
			WHEN 'facts_check_precheck' THEN 'facts'
			WHEN 'faithfulness_check_precheck' THEN 'faithfulness'
			ELSE $6 END)
		GROUP BY q.kind, q.provider, q.model
		ORDER BY q.kind, q.provider, q.model`, userID, query.Since, query.Until, query.Provider, query.Model, query.Purpose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]MCPQualityMetrics, 0)
	for rows.Next() {
		var item MCPQualityMetrics
		if err := rows.Scan(&item.Kind, &item.Provider, &item.Model, &item.Evaluations, &item.Articles, &item.Accepted, &item.Escalated, &item.Errors, &item.AcceptedRatePct, &item.EscalatedRatePct, &item.ErrorRatePct, &item.AvgScore, &item.AvgMinConfidence, &item.AvgLatencyMS, &item.P50Score, &item.P95Score, &item.P99Score, &item.P50LatencyMS, &item.P95LatencyMS, &item.P99LatencyMS); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func mcpPercent(numerator, denominator int64) *float64 {
	if denominator == 0 {
		return nil
	}
	percent := float64(numerator) * 100 / float64(denominator)
	return &percent
}

func mcpRates(counts map[string]int64, denominator int64) map[string]float64 {
	if denominator == 0 {
		return map[string]float64{}
	}
	rates := make(map[string]float64, len(counts))
	for kind, count := range counts {
		rates[kind] = float64(count) * 100 / float64(denominator)
	}
	return rates
}
