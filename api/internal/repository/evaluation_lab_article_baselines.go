package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	articleTaskMinCohort           = int64(100)
	articleTaskMinPriceCoverage    = .95
	articleTaskMinTrackingCoverage = .90
	articleTaskMinCompletionRate   = .90
)

// CreateArticleTaskCostBaselineCandidate snapshots seven consecutive eligible
// JST days for administrator review. A candidate is never activated here.
func (r *EvaluationLabProductionRepo) CreateArticleTaskCostBaselineCandidate(ctx context.Context, user, purpose string, since, until, asOf time.Time, actor *string) (ArticleTaskCostBaseline, error) {
	if !validArticleTaskPurpose(purpose) {
		return ArticleTaskCostBaseline{}, fmt.Errorf("unsupported article task purpose %q", purpose)
	}
	if err := validateProductionSignalRange(since, until); err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	start := dateOnly(since)
	end := dateOnly(until)
	if end.Sub(start) != 6*24*time.Hour {
		return ArticleTaskCostBaseline{}, fmt.Errorf("article task baseline requires exactly seven consecutive days")
	}
	rows, err := r.ListArticleTaskCostsAsOf(ctx, user, start, end, asOf)
	if err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	daily := make([]ArticleTaskCostDay, 0, 7)
	for _, row := range rows {
		if row.Purpose == purpose {
			daily = append(daily, row)
		}
	}
	if len(daily) != 7 {
		return ArticleTaskCostBaseline{}, fmt.Errorf("baseline requires seven days with article data; got %d", len(daily))
	}
	values := make([]float64, 0, 7)
	dailyEvidence := make([]map[string]any, 0, 7)
	metrics := map[string][]float64{"cost_per_article_usd": {}, "calls_per_article": {}, "input_tokens_per_article": {}, "output_tokens_per_article": {}, "retries_per_article": {}}
	pricingSignature := map[string]bool{}
	for _, row := range daily {
		if reason := articleTaskEligibilityFailure(row); reason != "" {
			return ArticleTaskCostBaseline{}, fmt.Errorf("baseline day %s is ineligible: %s", row.LocalDate, reason)
		}
		values = append(values, *row.CostPerArticleUSD)
		metrics["cost_per_article_usd"] = append(metrics["cost_per_article_usd"], *row.CostPerArticleUSD)
		if articleTaskMetricEligibilityFailure(row, "calls_per_article") == "" && row.CallsPerItem != nil {
			metrics["calls_per_article"] = append(metrics["calls_per_article"], *row.CallsPerItem)
		}
		if articleTaskMetricEligibilityFailure(row, "input_tokens_per_article") == "" && row.InputTokensPerItem != nil {
			metrics["input_tokens_per_article"] = append(metrics["input_tokens_per_article"], *row.InputTokensPerItem)
		}
		if articleTaskMetricEligibilityFailure(row, "output_tokens_per_article") == "" && row.OutputTokensPerItem != nil {
			metrics["output_tokens_per_article"] = append(metrics["output_tokens_per_article"], *row.OutputTokensPerItem)
		}
		if articleTaskMetricEligibilityFailure(row, "retries_per_article") == "" {
			metrics["retries_per_article"] = append(metrics["retries_per_article"], *ptrFloat(float64(row.Retries) / float64(row.Articles)))
		}
		for source := range row.PricingSources {
			pricingSignature[source] = true
		}
		dailyEvidence = append(dailyEvidence, map[string]any{"date": row.LocalDate, "articles": row.Articles, "reached_articles": row.ReachedArticles, "cost_per_article_usd": row.CostPerArticleUSD, "price_coverage": row.PriceCoverage, "pricing_sources": row.PricingSources, "tracking_coverage": row.RuntimeCoverage, "completion_rate": row.CompletionRate, "calls_per_article": row.CallsPerItem, "token_coverage": row.TokenCoverage, "input_tokens_per_article": row.InputTokensPerItem, "output_tokens_per_article": row.OutputTokensPerItem})
	}
	median := medianFloat(values)
	encoded, err := json.Marshal(dailyEvidence)
	if err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	baselineMetrics := map[string]float64{}
	for key, observed := range metrics {
		if len(observed) == 7 {
			baselineMetrics[key] = medianFloat(observed)
		}
	}
	if len(pricingSignature) == 0 {
		pricingSignature["unknown"] = true
	}
	metricsJSON, err := json.Marshal(baselineMetrics)
	if err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	signatureJSON, err := json.Marshal(pricingSignature)
	if err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	var id string
	err = r.db.QueryRow(ctx, `INSERT INTO eval_article_task_cost_baselines(user_id,purpose,period_start,period_end,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,daily_values,created_by)
	 VALUES($1::uuid,$2,$3::date,$4::date,7,$5,$6,$7,$8,$9::uuid) RETURNING id::text`, user, purpose, start.Format(time.DateOnly), end.Format(time.DateOnly), median, metricsJSON, signatureJSON, encoded, actor).Scan(&id)
	if err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	return r.GetArticleTaskCostBaseline(ctx, user, id)
}

func (r *EvaluationLabProductionRepo) GetArticleTaskCostBaseline(ctx context.Context, user, id string) (ArticleTaskCostBaseline, error) {
	var b ArticleTaskCostBaseline
	var metrics, signature []byte
	err := r.db.QueryRow(ctx, `SELECT id::text,purpose,period_start::text,period_end::text,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,status,created_at,created_by::text,reviewed_at,reviewed_by::text,review_reason
	 FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid AND id=$2::uuid`, user, id).Scan(&b.ID, &b.Purpose, &b.PeriodStart, &b.PeriodEnd, &b.EligibleDayCount, &b.BaselineCostPerArticleUSD, &metrics, &signature, &b.Status, &b.CreatedAt, &b.CreatedBy, &b.ReviewedAt, &b.ReviewedBy, &b.ReviewReason)
	if err == nil {
		err = json.Unmarshal(metrics, &b.BaselineMetrics)
		if err == nil {
			err = json.Unmarshal(signature, &b.PricingSignature)
		}
	}
	return b, err
}

func (r *EvaluationLabProductionRepo) ListArticleTaskCostBaselines(ctx context.Context, user string) ([]ArticleTaskCostBaseline, error) {
	rows, err := r.db.Query(ctx, `SELECT id::text,purpose,period_start::text,period_end::text,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,status,created_at,created_by::text,reviewed_at,reviewed_by::text,review_reason
	 FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid ORDER BY created_at DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArticleTaskCostBaseline, 0)
	for rows.Next() {
		var b ArticleTaskCostBaseline
		var metrics, signature []byte
		if err := rows.Scan(&b.ID, &b.Purpose, &b.PeriodStart, &b.PeriodEnd, &b.EligibleDayCount, &b.BaselineCostPerArticleUSD, &metrics, &signature, &b.Status, &b.CreatedAt, &b.CreatedBy, &b.ReviewedAt, &b.ReviewedBy, &b.ReviewReason); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(metrics, &b.BaselineMetrics); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(signature, &b.PricingSignature); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ApproveArticleTaskCostBaseline atomically replaces the active baseline for a
// user and purpose and writes an audit record with the operator's rationale.
func (r *EvaluationLabProductionRepo) ApproveArticleTaskCostBaseline(ctx context.Context, user, id, actor, reason string) error {
	if actor == "" || len(reason) == 0 || len(reason) > 4000 {
		return fmt.Errorf("actor and review reason are required")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var purpose string
	if err = tx.QueryRow(ctx, `SELECT purpose FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid AND id=$2::uuid AND status='pending_review'`, user, id).Scan(&purpose); errors.Is(err, pgx.ErrNoRows) {
		return err
	} else if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('article-task-cost:'||$1||':'||$2,0))`, user, purpose); err != nil {
		return err
	}
	if err = tx.QueryRow(ctx, `SELECT purpose FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid AND id=$2::uuid AND status='pending_review' FOR UPDATE`, user, id).Scan(&purpose); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE eval_article_task_cost_baselines SET status='retired' WHERE user_id=$1::uuid AND purpose=$2 AND status='active'`, user, purpose); err != nil {
		return err
	}
	res, err := tx.Exec(ctx, `UPDATE eval_article_task_cost_baselines SET status='active',reviewed_by=$3::uuid,reviewed_at=now(),review_reason=$4 WHERE user_id=$1::uuid AND id=$2::uuid AND status='pending_review'`, user, id, actor, reason)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	details, _ := json.Marshal(map[string]any{"baseline_id": id, "purpose": purpose, "reason": reason})
	if _, err = tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1::uuid,'article_task_cost_baseline_approved',$2)`, user, details); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *EvaluationLabProductionRepo) RejectArticleTaskCostBaseline(ctx context.Context, user, id, actor, reason string) error {
	if actor == "" || len(reason) == 0 || len(reason) > 4000 {
		return fmt.Errorf("actor and review reason are required")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	res, err := tx.Exec(ctx, `UPDATE eval_article_task_cost_baselines SET status='rejected',reviewed_by=$3::uuid,reviewed_at=now(),review_reason=$4 WHERE user_id=$1::uuid AND id=$2::uuid AND status='pending_review'`, user, id, actor, reason)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	details, _ := json.Marshal(map[string]any{"baseline_id": id, "reason": reason})
	if _, err = tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1::uuid,'article_task_cost_baseline_rejected',$2)`, user, details); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
func validArticleTaskPurpose(p string) bool {
	return p == "facts" || p == "facts_localization" || p == "facts_check" || p == "facts_check_precheck" || p == "faithfulness_check" || p == "faithfulness_check_precheck" || p == "summary"
}
func articleTaskEligibilityFailure(x ArticleTaskCostDay) string {
	if !x.Mature {
		return "day_not_mature"
	}
	if x.Articles < articleTaskMinCohort {
		return "article_count_below_100"
	}
	if x.PriceCoverage == nil || *x.PriceCoverage < articleTaskMinPriceCoverage {
		return "known_price_coverage_below_95_percent"
	}
	if x.RuntimeCoverage == nil || *x.RuntimeCoverage < articleTaskMinTrackingCoverage {
		return "runtime_tracking_coverage_below_90_percent"
	}
	if x.CompletionRate == nil || *x.CompletionRate < articleTaskMinCompletionRate {
		return "completion_rate_below_90_percent"
	}
	if x.CostPerArticleUSD == nil {
		return "cost_unavailable"
	}
	return ""
}

func articleTaskMetricEligibilityFailure(x ArticleTaskCostDay, key string) string {
	if !x.Mature {
		return "day_not_mature"
	}
	if x.Articles < articleTaskMinCohort {
		return "article_count_below_100"
	}
	if x.RuntimeCoverage == nil || *x.RuntimeCoverage < articleTaskMinTrackingCoverage {
		return "runtime_tracking_coverage_below_90_percent"
	}
	if x.CompletionRate == nil || *x.CompletionRate < articleTaskMinCompletionRate {
		return "completion_rate_below_90_percent"
	}
	switch key {
	case "cost_per_article_usd":
		if x.PriceCoverage == nil || *x.PriceCoverage < articleTaskMinPriceCoverage {
			return "known_price_coverage_below_95_percent"
		}
		if x.CostPerArticleUSD == nil {
			return "cost_unavailable"
		}
	case "calls_per_article":
		if x.CallCountIsProxy {
			return "call_count_is_proxy"
		}
		if x.CallsPerItem == nil {
			return "call_count_unavailable"
		}
	case "input_tokens_per_article":
		if x.TokenCoverage == nil || *x.TokenCoverage < articleTaskMinPriceCoverage {
			return "token_coverage_below_95_percent"
		}
		if x.InputTokensPerItem == nil {
			return "input_tokens_unavailable"
		}
	case "output_tokens_per_article":
		if x.TokenCoverage == nil || *x.TokenCoverage < articleTaskMinPriceCoverage {
			return "token_coverage_below_95_percent"
		}
		if x.OutputTokensPerItem == nil {
			return "output_tokens_unavailable"
		}
	case "retries_per_article":
		if x.CallCountIsProxy {
			return "retry_count_is_proxy"
		}
	default:
		return "unsupported_metric"
	}
	return ""
}

func articleTaskMetricValue(x ArticleTaskCostDay, key string) *float64 {
	switch key {
	case "cost_per_article_usd":
		return x.CostPerArticleUSD
	case "calls_per_article":
		return x.CallsPerItem
	case "input_tokens_per_article":
		return x.InputTokensPerItem
	case "output_tokens_per_article":
		return x.OutputTokensPerItem
	case "retries_per_article":
		return ptrFloat(float64(x.Retries) / float64(max64(x.Articles, 1)))
	}
	return nil
}

func pricingSourceSignature(sources map[string]int64) map[string]bool {
	out := map[string]bool{}
	for k := range sources {
		out[k] = true
	}
	if len(out) == 0 {
		out["unknown"] = true
	}
	return out
}
func samePricingSignature(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}
func medianFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	x := append([]float64(nil), values...)
	sort.Float64s(x)
	n := len(x)
	if n%2 == 1 {
		return x[n/2]
	}
	return (x[n/2-1] + x[n/2]) / 2
}

func (r *EvaluationLabProductionRepo) applyArticleTaskCostBaselines(ctx context.Context, user string, rows []ArticleTaskCostDay) error {
	bases, err := r.ListArticleTaskCostBaselines(ctx, user)
	if err != nil {
		return err
	}
	active := map[string]ArticleTaskCostBaseline{}
	pending := map[string]bool{}
	for _, b := range bases {
		if b.Status == "active" {
			active[b.Purpose] = b
		}
		if b.Status == "pending_review" {
			pending[b.Purpose] = true
		}
	}
	previous := map[string]float64{}
	for i := range rows {
		x := &rows[i]
		x.MetricEligibility = map[string]string{}
		for _, metric := range []string{"cost_per_article_usd", "calls_per_article", "input_tokens_per_article", "output_tokens_per_article", "retries_per_article"} {
			reason := articleTaskMetricEligibilityFailure(*x, metric)
			if reason == "" {
				reason = "eligible"
			}
			x.MetricEligibility[metric] = reason
		}
		x.CostEligibility = "eligible"
		eligibilityReason := articleTaskEligibilityFailure(*x)
		if eligibilityReason != "" {
			x.CostEligibility = "insufficient_data"
			x.CostEligibilityReason = eligibilityReason
		}
		base, ok := active[x.Purpose]
		if !ok {
			if pending[x.Purpose] {
				x.BaselineState = "pending_review"
			} else {
				x.BaselineState = "baseline_required"
			}
			continue
		}
		x.BaselineID = base.ID
		x.BaselineState = "active"
		x.BaselineCostPerArticleUSD = &base.BaselineCostPerArticleUSD
		day, parseErr := time.Parse(time.DateOnly, x.LocalDate)
		metricKeys := make([]string, 0, len(base.BaselineMetrics))
		for key := range base.BaselineMetrics {
			metricKeys = append(metricKeys, key)
		}
		sort.Strings(metricKeys)
		for _, metricKey := range metricKeys {
			baselineValue := base.BaselineMetrics[metricKey]
			value := articleTaskMetricValue(*x, metricKey)
			reason := articleTaskMetricEligibilityFailure(*x, metricKey)
			if metricKey == "cost_per_article_usd" && !samePricingSignature(base.PricingSignature, pricingSourceSignature(x.PricingSources)) {
				reason = "pricing_signature_changed"
				x.MetricEligibility[metricKey] = reason
				x.BaselineState = "pricing_signature_changed"
			}
			if reason != "" || value == nil || baselineValue <= 0 {
				continue
			}
			delta := (*value/baselineValue - 1) * 100
			var priorDelta *float64
			if parseErr == nil {
				prior := day.AddDate(0, 0, -1).Format(time.DateOnly)
				p, found := previous[x.Purpose+":"+metricKey+":"+prior]
				if found {
					priorDelta = &p
				}
			}
			code := classifyArticleTaskMetricDelta(delta, priorDelta, metricKey == "cost_per_article_usd")
			alert := ArticleTaskMetricAlert{MetricKey: metricKey, Value: *value, BaselineValue: baselineValue, DeltaPct: delta, ReasonCode: code}
			x.MetricAlerts = append(x.MetricAlerts, alert)
			if metricKey == "cost_per_article_usd" {
				x.CostDeltaPct = &delta
				x.CostAlertReasonCode = code
			}
			previous[x.Purpose+":"+metricKey+":"+x.LocalDate] = delta
		}
		// Ineligible or missing days break the consecutive-day window.
		for metricKey := range base.BaselineMetrics {
			if _, ok := previous[x.Purpose+":"+metricKey+":"+x.LocalDate]; !ok {
				delete(previous, x.Purpose+":"+metricKey+":"+x.LocalDate)
			}
		}
	}
	return nil
}

func classifyArticleTaskCostDelta(delta float64, previous *float64) string {
	return classifyArticleTaskMetricDelta(delta, previous, true)
}

func classifyArticleTaskMetricDelta(delta float64, previous *float64, isCost bool) string {
	if math.Abs(delta) >= 50 {
		if isCost {
			return "task_cost_large_shift"
		}
		return "task_metric_large_shift"
	}
	if previous != nil && ((delta >= 30 && *previous >= 30) || (delta <= -30 && *previous <= -30)) {
		if isCost {
			return "task_cost_shift"
		}
		return "task_metric_shift"
	}
	return ""
}
