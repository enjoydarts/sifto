package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const mcpUsageMaxRows = 500

var ErrMCPUsageTooManyRows = errors.New("MCP usage report exceeds 500 rows")

// MCPUsageQuery defines a report range and optional grouping dimensions.
// Since and Until are UTC instants, and Until is exclusive.
type MCPUsageQuery struct {
	Granularity    string
	Timezone       string
	Since          time.Time
	Until          time.Time
	Provider       string
	Model          string
	Purpose        string
	ArticleScope   string
	ExecutionScope string
	GroupBy        []string
}

// MCPUsageRow contains one time bucket and pricing-source group.
type MCPUsageRow struct {
	Bucket                   string  `json:"bucket"`
	Provider                 string  `json:"provider,omitempty"`
	Model                    string  `json:"model,omitempty"`
	Purpose                  string  `json:"purpose,omitempty"`
	PricingSource            string  `json:"pricing_source"`
	Calls                    int64   `json:"calls"`
	KnownRequestCount        int64   `json:"known_request_count"`
	RequestCountedRows       int64   `json:"request_counted_rows"`
	ItemCount                int64   `json:"item_count"`
	ItemLinkedCalls          int64   `json:"item_linked_calls"`
	TokenCountedCalls        int64   `json:"token_counted_calls"`
	NormalizedTokenCalls     int64   `json:"normalized_token_calls"`
	InputTokens              int64   `json:"input_tokens"`
	PromptTokens             int64   `json:"prompt_tokens"`
	UncachedInputTokens      int64   `json:"uncached_input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CacheCreationInputTokens int64   `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64   `json:"cache_read_input_tokens"`
	EstimatedCostUSD         float64 `json:"estimated_cost_usd"`
	EstimatedCostNanoUSD     int64   `json:"estimated_cost_nano_usd"`
	OpenRouterCostUSD        float64 `json:"openrouter_cost_usd"`
	OpenRouterCostNanoUSD    int64   `json:"openrouter_cost_nano_usd"`
	OpenRouterPricedCalls    int64   `json:"openrouter_priced_calls"`
	UnpricedCalls            int64   `json:"unpriced_calls"`
}

// QueryMCPUsage returns daily or monthly grouped usage for one user.
func (r *LLMUsageLogRepo) QueryMCPUsage(ctx context.Context, userID string, query MCPUsageQuery) ([]MCPUsageRow, error) {
	timezone, err := validMCPTimezone(query.Timezone)
	if err != nil {
		return nil, err
	}
	query.Timezone = timezone
	bucket, err := mcpUsageBucket(query.Granularity, "$7")
	if err != nil {
		return nil, err
	}
	if !validMCPUsageRange(query) {
		return nil, fmt.Errorf("MCP usage query requires a valid [since, until) range")
	}
	groupBy, err := mcpUsageGrouping(query.GroupBy)
	if err != nil {
		return nil, err
	}
	if !validMCPArticleScope(query.ArticleScope) {
		return nil, fmt.Errorf("MCP usage article scope must be linked or unlinked")
	}
	return r.queryMCPUsage(ctx, userID, query, bucket, groupBy)
}

// MCPUsageTokenTiers reports total usage in three prompt-size bands.
// A single recorded request can be assigned above the threshold. Merged or
// legacy rows above the threshold remain unknown because their constituent
// request sizes cannot be recovered.
type MCPUsageTokenTiers struct {
	WithinThreshold MCPUsageRow `json:"within_threshold"`
	AboveThreshold  MCPUsageRow `json:"above_threshold"`
	Unknown         MCPUsageRow `json:"unknown"`
}

func (r *LLMUsageLogRepo) QueryMCPUsageTokenTiers(ctx context.Context, userID string, query MCPUsageQuery, threshold int64) (MCPUsageTokenTiers, error) {
	if threshold <= 0 {
		return MCPUsageTokenTiers{}, fmt.Errorf("token threshold must be positive")
	}
	if !validMCPUsageRange(query) {
		return MCPUsageTokenTiers{}, fmt.Errorf("MCP usage token tiers require a valid [since, until) range")
	}
	if !validMCPArticleScope(query.ArticleScope) {
		return MCPUsageTokenTiers{}, fmt.Errorf("MCP usage article scope must be linked or unlinked")
	}
	if len(query.GroupBy) != 0 {
		return MCPUsageTokenTiers{}, fmt.Errorf("MCP usage token tiers return totals and do not accept group_by")
	}
	tierExpression := fmt.Sprintf(`CASE
		WHEN NOT %s THEN 'unknown'
		WHEN %s <= $8 THEN 'within_threshold'
		WHEN l.request_count = 1 THEN 'above_threshold'
		ELSE 'unknown'
	END`, mcpTokenNormalizationSupported(), mcpPromptTokenExpression())
	selectSQL := strings.Replace(mcpUsageSelect("l.token_tier", nil), "l.pricing_source", "'multiple'::text", 1)
	sql := fmt.Sprintf(`
		WITH classified AS (
			SELECT l.*, %s AS token_tier
			FROM llm_usage_logs l
			WHERE l.user_id = $1 AND l.created_at >= $2 AND l.created_at < $3
			  AND ($4 = '' OR l.provider = $4)
			  AND ($5 = '' OR l.model = $5)
			  AND ($6 = '' OR l.purpose = $6)
			  AND ($7 = '' OR ($7 = 'linked' AND l.item_id IS NOT NULL) OR ($7 = 'unlinked' AND l.item_id IS NULL))
			  AND ($9 = '' OR l.execution_scope = $9)
		)
		SELECT %s FROM classified l
		GROUP BY 1
		ORDER BY bucket ASC`, tierExpression, selectSQL)
	rows, err := r.db.Query(ctx, sql, userID, query.Since, query.Until, query.Provider, query.Model, query.Purpose, query.ArticleScope, threshold, query.ExecutionScope)
	if err != nil {
		return MCPUsageTokenTiers{}, err
	}
	defer rows.Close()
	tiers := MCPUsageTokenTiers{
		WithinThreshold: MCPUsageRow{Bucket: "within_threshold", PricingSource: "multiple"},
		AboveThreshold:  MCPUsageRow{Bucket: "above_threshold", PricingSource: "multiple"},
		Unknown:         MCPUsageRow{Bucket: "unknown", PricingSource: "multiple"},
	}
	for rows.Next() {
		var row MCPUsageRow
		targets := append([]any{&row.Bucket}, mcpUsageScanTargets(&row, nil)...)
		if err := rows.Scan(targets...); err != nil {
			return MCPUsageTokenTiers{}, err
		}
		switch row.Bucket {
		case "within_threshold":
			tiers.WithinThreshold = row
		case "above_threshold":
			tiers.AboveThreshold = row
		case "unknown":
			tiers.Unknown = row
		}
	}
	if err := rows.Err(); err != nil {
		return MCPUsageTokenTiers{}, err
	}
	return tiers, nil
}

// QueryMCPUsageComparison reads both ranges in one statement so both result
// sets observe the same database snapshot. An empty granularity requests a
// single total bucket for that range.
func (r *LLMUsageLogRepo) QueryMCPUsageComparison(ctx context.Context, userID string, current, baseline MCPUsageQuery) ([]MCPUsageRow, []MCPUsageRow, error) {
	if current.Granularity == "" {
		current.Granularity = "total"
	}
	if baseline.Granularity == "" {
		baseline.Granularity = "total"
	}
	currentTimezone, err := validMCPTimezone(current.Timezone)
	if err != nil {
		return nil, nil, err
	}
	baselineTimezone, err := validMCPTimezone(baseline.Timezone)
	if err != nil {
		return nil, nil, err
	}
	current.Timezone = currentTimezone
	baseline.Timezone = baselineTimezone
	if current.Timezone != baseline.Timezone {
		return nil, nil, fmt.Errorf("MCP usage comparison requires matching timezones")
	}
	currentBucket, err := mcpUsageBucket(current.Granularity, "$7")
	if err != nil {
		return nil, nil, err
	}
	baselineBucket, err := mcpUsageBucket(baseline.Granularity, "$15")
	if err != nil {
		return nil, nil, err
	}
	if !validMCPUsageRange(current) || !validMCPUsageRange(baseline) {
		return nil, nil, fmt.Errorf("MCP usage comparison requires valid ranges")
	}
	if current.Provider != baseline.Provider || current.Model != baseline.Model || current.Purpose != baseline.Purpose || current.ArticleScope != baseline.ArticleScope || current.ExecutionScope != baseline.ExecutionScope {
		return nil, nil, fmt.Errorf("MCP usage comparison requires matching filters")
	}
	if !validMCPArticleScope(current.ArticleScope) {
		return nil, nil, fmt.Errorf("MCP usage article scope must be linked or unlinked")
	}
	currentGroups, err := mcpUsageGrouping(current.GroupBy)
	if err != nil {
		return nil, nil, err
	}
	baselineGroups, err := mcpUsageGrouping(baseline.GroupBy)
	if err != nil {
		return nil, nil, err
	}
	if !equalStrings(currentGroups, baselineGroups) {
		return nil, nil, fmt.Errorf("MCP usage comparison requires matching grouping")
	}

	selectGroups := make([]string, 0, len(currentGroups))
	groupOrdinals := make([]string, 0, len(currentGroups)+1)
	for index, field := range currentGroups {
		selectGroups = append(selectGroups, "l."+field)
		groupOrdinals = append(groupOrdinals, fmt.Sprint(index+2))
	}
	groupOrdinals = append(groupOrdinals, fmt.Sprint(len(groupOrdinals)+2))
	groupExpr := strings.Join(groupOrdinals, ", ")
	currentFilters := mcpUsageFilters(1) + " AND ($17 = '' OR l.execution_scope = $17)"
	baselineFilters := mcpUsageFilters(9) + " AND ($17 = '' OR l.execution_scope = $17)"
	currentSelect := mcpUsageSelect(currentBucket, selectGroups)
	baselineSelect := mcpUsageSelect(baselineBucket, selectGroups)
	sql := fmt.Sprintf(`
		WITH current_rows AS (
			SELECT %s FROM llm_usage_logs l WHERE %s GROUP BY 1, %s
		), baseline_rows AS (
			SELECT %s FROM llm_usage_logs l WHERE %s GROUP BY 1, %s
		)
		SELECT 'current'::text AS period, * FROM current_rows
		UNION ALL
		SELECT 'baseline'::text AS period, * FROM baseline_rows
		ORDER BY period ASC, bucket ASC, estimated_cost_usd DESC, %s
		LIMIT %d`, currentSelect, currentFilters, groupExpr, baselineSelect, baselineFilters, groupExpr, strings.Join(mcpUsageOrderDimensions(currentGroups), ", "), 2*(mcpUsageMaxRows+1))
	rows, err := r.db.Query(ctx, sql,
		userID, current.Since, current.Until, current.Provider, current.Model, current.Purpose, current.Timezone, current.ArticleScope,
		userID, baseline.Since, baseline.Until, baseline.Provider, baseline.Model, baseline.Purpose, baseline.Timezone, baseline.ArticleScope, current.ExecutionScope)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	currentRows := make([]MCPUsageRow, 0)
	baselineRows := make([]MCPUsageRow, 0)
	for rows.Next() {
		var period string
		var row MCPUsageRow
		targets := append([]any{&period, &row.Bucket}, mcpUsageScanTargets(&row, currentGroups)...)
		if err := rows.Scan(targets...); err != nil {
			return nil, nil, err
		}
		if period == "current" {
			currentRows = append(currentRows, row)
		} else {
			baselineRows = append(baselineRows, row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(currentRows) > mcpUsageMaxRows || len(baselineRows) > mcpUsageMaxRows {
		return nil, nil, ErrMCPUsageTooManyRows
	}
	return currentRows, baselineRows, nil
}

func (r *LLMUsageLogRepo) queryMCPUsage(ctx context.Context, userID string, query MCPUsageQuery, bucket string, groupBy []string) ([]MCPUsageRow, error) {
	selectGroups := make([]string, 0, len(groupBy))
	groupOrdinals := make([]string, 0, len(groupBy)+1)
	for index, field := range groupBy {
		selectGroups = append(selectGroups, "l."+field)
		groupOrdinals = append(groupOrdinals, fmt.Sprint(index+2))
	}
	groupOrdinals = append(groupOrdinals, fmt.Sprint(len(groupOrdinals)+2))
	sql := fmt.Sprintf(`
		SELECT %s FROM llm_usage_logs l
		WHERE l.user_id = $1
		  AND l.created_at >= $2
		  AND l.created_at < $3
		  AND ($4 = '' OR l.provider = $4)
		  AND ($5 = '' OR l.model = $5)
		  AND ($6 = '' OR l.purpose = $6)
		  AND ($8 = '' OR ($8 = 'linked' AND l.item_id IS NOT NULL) OR ($8 = 'unlinked' AND l.item_id IS NULL))
		  AND ($9 = '' OR l.execution_scope = $9)
		GROUP BY 1, %s
		ORDER BY bucket ASC, estimated_cost_usd DESC, %s
		LIMIT %d`, mcpUsageSelect(bucket, selectGroups), strings.Join(groupOrdinals, ", "), strings.Join(mcpUsageOrderDimensions(groupBy), ", "), mcpUsageMaxRows+1)
	rows, err := r.db.Query(ctx, sql, userID, query.Since, query.Until, query.Provider, query.Model, query.Purpose, query.Timezone, query.ArticleScope, query.ExecutionScope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]MCPUsageRow, 0)
	for rows.Next() {
		var row MCPUsageRow
		targets := append([]any{&row.Bucket}, mcpUsageScanTargets(&row, groupBy)...)
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) > mcpUsageMaxRows {
		return nil, ErrMCPUsageTooManyRows
	}
	return result, nil
}

// MCPUsageOverview combines aggregate totals with distinct provider/model
// counts and the earliest record in the requested filtered period.
type MCPUsageOverview struct {
	Totals             MCPUsageRow `json:"totals"`
	ProviderCount      int64       `json:"provider_count"`
	ModelCount         int64       `json:"model_count"`
	PricingSourceCount int64       `json:"pricing_source_count"`
	EarliestUsageAt    *time.Time  `json:"earliest_usage_at,omitempty"`
}

func (r *LLMUsageLogRepo) QueryMCPUsageOverview(ctx context.Context, userID string, query MCPUsageQuery) (MCPUsageOverview, error) {
	if !validMCPUsageRange(query) {
		return MCPUsageOverview{}, fmt.Errorf("MCP usage overview requires a valid [since, until) range")
	}
	if !validMCPArticleScope(query.ArticleScope) {
		return MCPUsageOverview{}, fmt.Errorf("MCP usage article scope must be linked or unlinked")
	}
	selectSQL := mcpUsageSelect("'total'::text", nil)
	selectSQL = strings.Replace(selectSQL, "l.pricing_source", "COALESCE(MIN(l.pricing_source), '')", 1)
	sql := fmt.Sprintf(`
		SELECT %s,
		       COUNT(DISTINCT l.provider)::bigint AS provider_count,
		       COUNT(DISTINCT (l.provider, l.model))::bigint AS model_count,
		       COUNT(DISTINCT l.pricing_source)::bigint AS pricing_source_count,
		       (
		         SELECT history.created_at
		         FROM llm_usage_logs history
		         WHERE history.user_id = $1
		           AND ($4 = '' OR history.provider = $4)
		           AND ($5 = '' OR history.model = $5)
		           AND ($6 = '' OR history.purpose = $6)
		           AND ($7 = '' OR ($7 = 'linked' AND history.item_id IS NOT NULL) OR ($7 = 'unlinked' AND history.item_id IS NULL))
		           AND ($8 = '' OR history.execution_scope = $8)
		         ORDER BY history.created_at ASC
		         LIMIT 1
		       ) AS earliest_usage_at
		FROM llm_usage_logs l
		WHERE l.user_id = $1 AND l.created_at >= $2 AND l.created_at < $3
		  AND ($4 = '' OR l.provider = $4)
		  AND ($5 = '' OR l.model = $5)
		  AND ($6 = '' OR l.purpose = $6)
		  AND ($7 = '' OR ($7 = 'linked' AND l.item_id IS NOT NULL) OR ($7 = 'unlinked' AND l.item_id IS NULL))
		  AND ($8 = '' OR l.execution_scope = $8)`, selectSQL)
	var overview MCPUsageOverview
	row := &overview.Totals
	scanTargets := append([]any{&row.Bucket}, mcpUsageScanTargets(row, nil)...)
	scanTargets = append(scanTargets, &overview.ProviderCount, &overview.ModelCount, &overview.PricingSourceCount, &overview.EarliestUsageAt)
	err := r.db.QueryRow(ctx, sql, userID, query.Since, query.Until, query.Provider, query.Model, query.Purpose, query.ArticleScope, query.ExecutionScope).Scan(scanTargets...)
	if err != nil {
		return MCPUsageOverview{}, err
	}
	if overview.PricingSourceCount > 1 {
		row.PricingSource = "multiple"
	} else if overview.PricingSourceCount == 0 {
		row.PricingSource = ""
	}
	return overview, nil
}

func mcpUsageSelect(bucket string, groupSelect []string) string {
	groupColumns := strings.Join(groupSelect, ", ")
	if groupColumns != "" {
		groupColumns += ", "
	}
	return fmt.Sprintf(`
		%s AS bucket, %sl.pricing_source,
		COUNT(*)::bigint AS calls,
		COALESCE(SUM(l.request_count), 0)::bigint AS known_request_count,
		COUNT(l.request_count)::bigint AS request_counted_rows,
		COUNT(DISTINCT l.item_id)::bigint AS item_count,
		COUNT(*) FILTER (WHERE l.item_id IS NOT NULL)::bigint AS item_linked_calls,
		COUNT(*) FILTER (WHERE %s)::bigint AS token_counted_calls,
		COUNT(*) FILTER (WHERE %s)::bigint AS normalized_token_calls,
		COALESCE(SUM(l.input_tokens), 0)::bigint AS input_tokens,
		COALESCE(SUM(CASE WHEN %s THEN %s ELSE 0 END), 0)::bigint AS prompt_tokens,
		COALESCE(SUM(CASE WHEN %s THEN %s ELSE 0 END), 0)::bigint AS uncached_input_tokens,
		COALESCE(SUM(l.output_tokens), 0)::bigint AS output_tokens,
		COALESCE(SUM(l.cache_creation_input_tokens), 0)::bigint AS cache_creation_input_tokens,
		COALESCE(SUM(l.cache_read_input_tokens), 0)::bigint AS cache_read_input_tokens,
		COALESCE(SUM(GREATEST(l.estimated_cost_usd, 0)), 0)::double precision AS estimated_cost_usd,
		COALESCE(SUM(ROUND(GREATEST(l.estimated_cost_usd, 0)::numeric * 1000000000)), 0)::bigint AS estimated_cost_nano_usd,
		COALESCE(SUM(l.openrouter_cost_usd), 0)::double precision AS openrouter_cost_usd,
		COALESCE(SUM(ROUND(l.openrouter_cost_usd::numeric * 1000000000)), 0)::bigint AS openrouter_cost_nano_usd,
		COUNT(l.openrouter_cost_usd)::bigint AS openrouter_priced_calls,
		COUNT(*) FILTER (WHERE l.estimated_cost_usd < 0 OR (l.execution_scope = 'evaluation_lab' AND l.pricing_source = 'unknown'))::bigint AS unpriced_calls`,
		bucket, groupColumns,
		mcpTokensMeasured(),
		mcpTokenNormalizationSupported(),
		mcpTokenNormalizationSupported(), mcpPromptTokenExpression(),
		mcpTokenNormalizationSupported(), mcpUncachedInputTokenExpression(),
	)
}

func mcpTokenNormalizationSupported() string {
	return fmt.Sprintf(`(%s AND (
		(l.provider = 'anthropic' AND l.input_tokens >= 0)
		OR (l.provider IN ('openai', 'moonshot') AND l.input_tokens >= l.cache_creation_input_tokens + l.cache_read_input_tokens)
		OR (l.provider NOT IN ('anthropic', 'openai', 'moonshot') AND l.cache_creation_input_tokens = 0 AND l.input_tokens >= l.cache_read_input_tokens)
	))`, mcpTokensMeasured())
}

func mcpTokensMeasured() string {
	return `(l.input_tokens <> 0 OR l.output_tokens <> 0 OR l.cache_creation_input_tokens <> 0 OR l.cache_read_input_tokens <> 0)`
}

func mcpPromptTokenExpression() string {
	return `CASE
		WHEN l.provider = 'anthropic' THEN l.input_tokens + l.cache_creation_input_tokens + l.cache_read_input_tokens
		WHEN l.provider IN ('openai', 'moonshot') THEN l.input_tokens
		ELSE l.input_tokens + l.cache_creation_input_tokens
	END`
}

func mcpUncachedInputTokenExpression() string {
	return `CASE
		WHEN l.provider = 'anthropic' THEN l.input_tokens
		WHEN l.provider IN ('openai', 'moonshot') THEN l.input_tokens - l.cache_creation_input_tokens - l.cache_read_input_tokens
		ELSE l.input_tokens - l.cache_read_input_tokens
	END`
}

func mcpUsageFilters(start int) string {
	return fmt.Sprintf(
		"l.user_id = $%d AND l.created_at >= $%d AND l.created_at < $%d AND ($%d = '' OR l.provider = $%d) AND ($%d = '' OR l.model = $%d) AND ($%d = '' OR l.purpose = $%d) AND ($%d = '' OR ($%d = 'linked' AND l.item_id IS NOT NULL) OR ($%d = 'unlinked' AND l.item_id IS NULL))",
		start, start+1, start+2, start+3, start+3, start+4, start+4, start+5, start+5, start+7, start+7, start+7,
	)
}

func validMCPArticleScope(scope string) bool {
	return scope == "" || scope == "linked" || scope == "unlinked"
}

func mcpUsageScanTargets(row *MCPUsageRow, groupBy []string) []any {
	targets := make([]any, 0, len(groupBy)+10)
	for _, field := range groupBy {
		switch field {
		case "provider":
			targets = append(targets, &row.Provider)
		case "model":
			targets = append(targets, &row.Model)
		case "purpose":
			targets = append(targets, &row.Purpose)
		}
	}
	targets = append(targets,
		&row.PricingSource,
		&row.Calls,
		&row.KnownRequestCount,
		&row.RequestCountedRows,
		&row.ItemCount,
		&row.ItemLinkedCalls,
		&row.TokenCountedCalls,
		&row.NormalizedTokenCalls,
		&row.InputTokens,
		&row.PromptTokens,
		&row.UncachedInputTokens,
		&row.OutputTokens,
		&row.CacheCreationInputTokens,
		&row.CacheReadInputTokens,
		&row.EstimatedCostUSD,
		&row.EstimatedCostNanoUSD,
		&row.OpenRouterCostUSD,
		&row.OpenRouterCostNanoUSD,
		&row.OpenRouterPricedCalls,
		&row.UnpricedCalls,
	)
	return targets
}

func mcpUsageOrderDimensions(groupBy []string) []string {
	orderBy := make([]string, 0, len(groupBy)+1)
	for _, dimension := range groupBy {
		orderBy = append(orderBy, dimension+" ASC")
	}
	return append(orderBy, "pricing_source ASC")
}

func mcpUsageBucket(granularity, timezoneParameter string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(granularity)) {
	case "day", "daily":
		return fmt.Sprintf("(l.created_at AT TIME ZONE %s)::date::text", timezoneParameter), nil
	case "week", "weekly":
		return fmt.Sprintf("to_char(date_trunc('week', l.created_at AT TIME ZONE %s), 'YYYY-MM-DD')", timezoneParameter), nil
	case "month", "monthly":
		return fmt.Sprintf("to_char(l.created_at AT TIME ZONE %s, 'YYYY-MM')", timezoneParameter), nil
	case "total":
		return fmt.Sprintf("CASE WHEN %s::text IS NOT NULL THEN 'total'::text ELSE 'total'::text END", timezoneParameter), nil
	default:
		return "", fmt.Errorf("unsupported MCP usage granularity %q", granularity)
	}
}

func validMCPTimezone(timezone string) (string, error) {
	if strings.TrimSpace(timezone) == "" {
		timezone = "Asia/Tokyo"
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return "", fmt.Errorf("invalid MCP usage timezone %q", timezone)
	}
	return timezone, nil
}

func mcpUsageGrouping(requested []string) ([]string, error) {
	allowed := map[string]bool{"provider": true, "model": true, "purpose": true}
	groups := make([]string, 0, len(requested))
	seen := make(map[string]bool, len(requested))
	for _, field := range requested {
		field = strings.ToLower(strings.TrimSpace(field))
		if !allowed[field] {
			return nil, fmt.Errorf("unsupported MCP usage grouping %q", field)
		}
		if !seen[field] {
			seen[field] = true
			groups = append(groups, field)
		}
	}
	return groups, nil
}

func validMCPUsageRange(query MCPUsageQuery) bool {
	return !query.Since.IsZero() && !query.Until.IsZero() && query.Until.After(query.Since)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
