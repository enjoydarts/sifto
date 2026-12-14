package handler

import (
	"context"
	"errors"
	"time"
)

type llmPeriodMetric struct {
	Current        *float64 `json:"current"`
	Baseline       *float64 `json:"baseline"`
	Change         *float64 `json:"change"`
	ChangeRate     *float64 `json:"change_rate"`
	CurrentPerDay  *float64 `json:"current_per_day"`
	BaselinePerDay *float64 `json:"baseline_per_day"`
}

type llmPeriodComparisonResult struct {
	Spend            llmSpendCompareResult      `json:"spend"`
	Metrics          map[string]llmPeriodMetric `json:"metrics"`
	CurrentCoverage  llmAnalyticsCoverage       `json:"current_coverage"`
	BaselineCoverage llmAnalyticsCoverage       `json:"baseline_coverage"`
	Limitations      []string                   `json:"limitations"`
}

func (a llmAnalytics) comparePeriods(ctx context.Context, userID string, now time.Time, input llmSpendCompareInput) (llmPeriodComparisonResult, error) {
	spend, err := compareLLMSpend(ctx, a.usage, userID, now, input)
	if err != nil {
		return llmPeriodComparisonResult{}, err
	}
	current, currentCoverage, err := a.periodMetrics(ctx, userID, now, spend.Period, input.llmSpendFilters)
	if err != nil {
		return llmPeriodComparisonResult{}, err
	}
	baseline, baselineCoverage, err := a.periodMetrics(ctx, userID, now, spend.BaselinePeriod, input.llmSpendFilters)
	if err != nil {
		return llmPeriodComparisonResult{}, err
	}
	current["logged_cost_usd"] = measure(spend.Current.CostUSD)
	baseline["logged_cost_usd"] = measure(spend.Baseline.CostUSD)
	current["llm_calls"] = measure(float64(spend.Current.Calls))
	baseline["llm_calls"] = measure(float64(spend.Baseline.Calls))
	metrics := make(map[string]llmPeriodMetric, len(current))
	for name, currentValue := range current {
		baselineValue := baseline[name]
		metric := llmPeriodMetric{Current: currentValue, Baseline: baselineValue}
		if currentValue != nil && baselineValue != nil {
			change := *currentValue - *baselineValue
			metric.Change, metric.ChangeRate = &change, ratio(change, *baselineValue)
		}
		switch name {
		case "articles_created", "articles_summarized", "logged_cost_usd", "llm_calls", "observed_total_tokens", "execution_attempts":
			if currentValue != nil {
				metric.CurrentPerDay = ratio(*currentValue, float64(spend.Period.Days))
			}
			if baselineValue != nil {
				metric.BaselinePerDay = ratio(*baselineValue, float64(spend.BaselinePeriod.Days))
			}
		}
		metrics[name] = metric
	}
	return llmPeriodComparisonResult{
		Spend: spend, Metrics: metrics, CurrentCoverage: currentCoverage, BaselineCoverage: baselineCoverage,
		Limitations: []string{"Spend composition is based on recorded usage. Request rates are computed from execution events and article counts are account-wide lifecycle cohorts.", "Current-day figures may be partial. All day averages divide by the number of requested calendar dates."},
	}, nil
}

func (a llmAnalytics) periodMetrics(ctx context.Context, userID string, now time.Time, period llmSpendPeriod, filters llmSpendFilters) (map[string]*float64, llmAnalyticsCoverage, error) {
	query, _, err := llmSpendQuery(now, period.StartDate, period.EndDate, "total", filters)
	if err != nil {
		return nil, llmAnalyticsCoverage{}, err
	}
	query.Until = period.Until
	if a.operations == nil {
		return nil, llmAnalyticsCoverage{}, errors.New("operations data is unavailable")
	}
	articles, err := readOperationData(a.operations.GetMCPProcessingStats(ctx, userID, operationQuery(query)))
	if err != nil {
		return nil, llmAnalyticsCoverage{}, err
	}
	executionRows, err := readOperationData(a.operations.GetMCPModelPerformance(ctx, userID, operationQuery(query)))
	if err != nil {
		return nil, llmAnalyticsCoverage{}, err
	}
	usage, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return nil, llmAnalyticsCoverage{}, err
	}
	query.ArticleScope = "linked"
	linked, err := a.readOverview(ctx, userID, query)
	if err != nil {
		return nil, llmAnalyticsCoverage{}, err
	}
	var attempts, failures, retries, fallbackAttempts, fallbackMeasured int64
	for _, row := range executionRows {
		attempts += row.Attempts
		failures += row.Failures
		retries += row.Retries
		fallbackAttempts += row.FallbackAttempts
		fallbackMeasured += row.FallbackMeasuredAttempts
	}
	var totalTokens *float64
	if tokens := observedTokens(usage.Totals).Total; tokens != nil {
		totalTokens = measure(float64(*tokens))
	}
	return map[string]*float64{
		"articles_created":    measure(float64(articles.ArticlesCreated)),
		"articles_summarized": measure(float64(articles.ArticlesSummarized)),
		"actual_paid_usd":     nil, "cost_per_linked_article_usd": ratio(metricsForLLMSpendRow(linked.Totals).CostUSD, float64(linked.Totals.ItemCount)),
		"observed_total_tokens": totalTokens, "execution_attempts": measure(float64(attempts)),
		"execution_error_rate":        ratio(float64(failures), float64(attempts)),
		"execution_retry_rate":        ratio(float64(retries), float64(attempts)),
		"execution_fallback_rate":     ratio(float64(fallbackAttempts), float64(fallbackMeasured)),
		"article_complete_elapsed_ms": articles.AvgCompleteElapsedMS,
	}, analyticsCoverage(usage), nil
}

func measure(value float64) *float64 { return &value }

type llmOperationReportResult struct {
	Overview       llmUsageOverviewResult    `json:"overview"`
	DailySpend     llmCostBreakdownResult    `json:"spend_trend"`
	SpendBreakdown llmCostBreakdownResult    `json:"cost_breakdown"`
	Performance    llmPerformanceResult      `json:"model_performance"`
	Quality        llmQualityResult          `json:"quality"`
	Comparison     llmPeriodComparisonResult `json:"previous_period"`
	ModelChanges   llmModelHistoryResult     `json:"model_changes"`
	Processing     llmProcessingResult       `json:"processing"`
	Notes          []string                  `json:"notes"`
}

func (a llmAnalytics) operationReport(ctx context.Context, userID string, now time.Time, input llmSpendDetailInput) (llmOperationReportResult, error) {
	var result llmOperationReportResult
	var err error
	result.Overview, err = a.usageOverview(ctx, userID, now, input)
	if err != nil {
		return result, err
	}
	trend := input
	if trend.Granularity == "" {
		trend.Granularity = "day"
	}
	trend.GroupBy = []string{}
	result.DailySpend, err = a.costBreakdown(ctx, userID, now, trend)
	if err != nil {
		return result, err
	}
	total := input
	total.Granularity = "total"
	result.SpendBreakdown, err = a.costBreakdown(ctx, userID, now, total)
	if err != nil {
		return result, err
	}
	result.Performance, err = a.modelPerformance(ctx, userID, now, input)
	if err != nil {
		return result, err
	}
	result.Quality, err = a.qualityMetrics(ctx, userID, now, input)
	if err != nil {
		return result, err
	}
	result.Comparison, err = a.comparePeriods(ctx, userID, now, llmSpendCompareInput{llmSpendFilters: input.llmSpendFilters, StartDate: input.StartDate, EndDate: input.EndDate})
	if err != nil {
		return result, err
	}
	result.Processing, err = a.processingStats(ctx, userID, now, input)
	if err != nil {
		return result, err
	}
	historyInput := llmSpendDetailInput{llmSpendFilters: llmSpendFilters{Timezone: input.Timezone}, StartDate: input.StartDate, EndDate: input.EndDate}
	result.ModelChanges, err = a.modelHistory(ctx, userID, now, llmModelHistoryInput{llmSpendDetailInput: historyInput})
	result.Notes = []string{"The report composes Sifto database aggregates and does not invoke any LLM or provider API.", "Model changes are scoped to the selected dates and include all of the user's recorded settings changes."}
	return result, err
}
