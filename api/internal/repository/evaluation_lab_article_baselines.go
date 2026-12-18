package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	articleTaskMinCohort            = int64(100)
	articleTaskMinPriceCoverage     = .95
	articleTaskMinTrackingCoverage  = .90
	articleTaskMinCompletionRate    = .90
	articleTaskDetailedReviewMetric = "detailed_review_logs_per_100_articles"
)

var articleTaskMetrics = []string{
	"cost_per_article_usd", "calls_per_article", "input_tokens_per_article", "output_tokens_per_article", "retries_per_article", articleTaskDetailedReviewMetric,
}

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
	if daily[6].RegimeEligibleDays != 7 || daily[6].RegimeWindowStart != start.Format(time.DateOnly) {
		return ArticleTaskCostBaseline{}, fmt.Errorf("baseline requires seven consecutive eligible days with compatible recorded pricing")
	}
	dailyEvidence := make([]map[string]any, 0, 7)
	metrics := make(map[string][]float64, len(articleTaskMetrics))
	pricingSignature := map[string]bool{}
	for _, row := range daily {
		if reason := articleTaskEligibilityFailure(row); reason != "" {
			return ArticleTaskCostBaseline{}, fmt.Errorf("baseline day %s is ineligible: %s", row.LocalDate, reason)
		}
		for _, key := range articleTaskMetrics {
			if value := articleTaskMetricValue(row, key); value != nil && articleTaskMetricEligibilityFailure(row, key) == "" {
				metrics[key] = append(metrics[key], *value)
			}
		}
		for source := range row.PricingSources {
			pricingSignature[source] = true
		}
		dailyEvidence = append(dailyEvidence, map[string]any{"date": row.LocalDate, "articles": row.Articles, "reached_articles": row.ReachedArticles, "cost_per_article_usd": row.CostPerArticleUSD, "price_coverage": row.PriceCoverage, "pricing_sources": row.PricingSources, "pricing_source_costs_usd": row.PricingSourceCostsUSD, "recorded_pricing_basis": row.RecordedPricingBasis, "model_mix_calls": row.ModelMixCalls, "tracking_coverage": row.RuntimeCoverage, "completion_rate": row.CompletionRate, "calls_per_article": row.CallsPerItem, "token_coverage": row.TokenCoverage, "input_tokens_per_article": row.InputTokensPerItem, "output_tokens_per_article": row.OutputTokensPerItem,
			"detailed_review_logs": row.DetailedReviewLogs, articleTaskDetailedReviewMetric: row.DetailedReviewLogsPer100})
	}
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
	err = r.db.QueryRow(ctx, `INSERT INTO eval_article_task_cost_baselines(user_id,purpose,period_start,period_end,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,daily_values,created_by,pricing_definition_version)
	 VALUES($1::uuid,$2,$3::date,$4::date,7,$5,$6,$7,$8,$9::uuid,'v3.1') RETURNING id::text`, user, purpose, start.Format(time.DateOnly), end.Format(time.DateOnly), baselineMetrics["cost_per_article_usd"], metricsJSON, signatureJSON, encoded, actor).Scan(&id)
	if err != nil {
		return ArticleTaskCostBaseline{}, err
	}
	return r.GetArticleTaskCostBaseline(ctx, user, id)
}

func (r *EvaluationLabProductionRepo) GetArticleTaskCostBaseline(ctx context.Context, user, id string) (ArticleTaskCostBaseline, error) {
	var b ArticleTaskCostBaseline
	var metrics, signature []byte
	err := r.db.QueryRow(ctx, `SELECT id::text,purpose,period_start::text,period_end::text,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,status,created_at,created_by::text,reviewed_at,reviewed_by::text,review_reason,pricing_definition_version
	 FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid AND id=$2::uuid`, user, id).Scan(&b.ID, &b.Purpose, &b.PeriodStart, &b.PeriodEnd, &b.EligibleDayCount, &b.BaselineCostPerArticleUSD, &metrics, &signature, &b.Status, &b.CreatedAt, &b.CreatedBy, &b.ReviewedAt, &b.ReviewedBy, &b.ReviewReason, &b.PricingDefinitionVersion)
	if err == nil {
		err = json.Unmarshal(metrics, &b.BaselineMetrics)
		if err == nil {
			err = json.Unmarshal(signature, &b.PricingSignature)
		}
	}
	return b, err
}

func (r *EvaluationLabProductionRepo) ListArticleTaskCostBaselines(ctx context.Context, user string) ([]ArticleTaskCostBaseline, error) {
	rows, err := r.db.Query(ctx, `SELECT id::text,purpose,period_start::text,period_end::text,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,status,created_at,created_by::text,reviewed_at,reviewed_by::text,review_reason,pricing_definition_version
	 FROM eval_article_task_cost_baselines WHERE user_id=$1::uuid ORDER BY created_at DESC`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArticleTaskCostBaseline, 0)
	for rows.Next() {
		var b ArticleTaskCostBaseline
		var metrics, signature []byte
		if err := rows.Scan(&b.ID, &b.Purpose, &b.PeriodStart, &b.PeriodEnd, &b.EligibleDayCount, &b.BaselineCostPerArticleUSD, &metrics, &signature, &b.Status, &b.CreatedAt, &b.CreatedBy, &b.ReviewedAt, &b.ReviewedBy, &b.ReviewReason, &b.PricingDefinitionVersion); err != nil {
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
	if key == articleTaskDetailedReviewMetric {
		if x.Purpose != "facts_check" && x.Purpose != "faithfulness_check" {
			return "not_applicable"
		}
		if x.DetailedReviewLogsPer100 == nil {
			return "detailed_review_logs_unavailable"
		}
	}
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
	case articleTaskDetailedReviewMetric:
		return ""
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
	case articleTaskDetailedReviewMetric:
		return x.DetailedReviewLogsPer100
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

// Price source keys have provider and source at the ends. A model identifier
// may contain slashes (for example on OpenRouter or DeepInfra).
type recordedPricing struct {
	basis         string
	sources       map[string]map[string]bool
	subscriptions map[string]bool
	mix           map[string]int64
}

func observedPricing(keys map[string]int64) recordedPricing {
	p := recordedPricing{sources: map[string]map[string]bool{}, mix: map[string]int64{}, subscriptions: map[string]bool{}}
	var subscription, usage, unknown bool
	for key, n := range keys {
		first, last := strings.IndexByte(key, '/'), strings.LastIndexByte(key, '/')
		if first < 1 || last <= first+1 {
			unknown = true
			continue
		}
		model, source := key[:last], key[last+1:]
		p.mix[model] += n
		if source == "" || strings.HasPrefix(strings.ToLower(source), "unknown") {
			unknown = true
			continue
		}
		if p.sources[model] == nil {
			p.sources[model] = map[string]bool{}
		}
		p.sources[model][source] = true
		if strings.Contains(strings.ToLower(source), "subscription") || strings.Contains(strings.ToLower(source), "token_plan") {
			subscription = true
			p.subscriptions[key[:first]] = true
		} else {
			usage = true
		}
	}
	switch {
	case unknown || (!subscription && !usage):
		p.basis = "unknown"
	case subscription && usage:
		p.basis = "subscription_and_usage"
	case subscription:
		p.basis = "subscription"
	default:
		p.basis = "usage"
	}
	return p
}

func pricingChanges(a, b recordedPricing) []string {
	changes := []string{}
	if a.basis == "unknown" || b.basis == "unknown" {
		return []string{"pricing_evidence_unknown"}
	}
	if a.basis != b.basis {
		changes = append(changes, "recorded_basis:"+a.basis+"->"+b.basis)
	}
	for provider := range a.subscriptions {
		if !b.subscriptions[provider] {
			changes = append(changes, "subscription_source_absent:"+provider)
		}
	}
	for provider := range b.subscriptions {
		if !a.subscriptions[provider] {
			changes = append(changes, "subscription_source_added:"+provider)
		}
	}
	for model, sources := range a.sources {
		if src, ok := b.sources[model]; ok && !samePricingSignature(sources, src) {
			changes = append(changes, "price_source_changed:"+model)
		}
	}
	sort.Strings(changes)
	return changes
}

func baselinePricing(b ArticleTaskCostBaseline) recordedPricing {
	sources := map[string]int64{}
	for k := range b.PricingSignature {
		sources[k] = 1
	}
	return observedPricing(sources)
}

type pricingWindowDay struct {
	day     string
	pricing recordedPricing
}

// Keep the longest compatible suffix, up to the seven days needed for review.
// A temporary model disappearance must not hide a change when it returns.
func appendPricingDay(window []pricingWindowDay, day string, p recordedPricing, eligible bool) []pricingWindowDay {
	if !eligible || p.basis == "unknown" {
		return nil
	}
	date, _ := time.Parse(time.DateOnly, day)
	if len(window) > 0 && window[len(window)-1].day != date.AddDate(0, 0, -1).Format(time.DateOnly) {
		window = nil
	}
	if len(window) >= 7 {
		window = window[len(window)-6:]
	}
	for i := len(window) - 1; i >= 0; i-- {
		if len(pricingChanges(window[i].pricing, p)) != 0 {
			window = window[i+1:]
			break
		}
	}
	return append(window, pricingWindowDay{day, p})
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

func (r *EvaluationLabProductionRepo) applyArticleTaskCostBaselines(ctx context.Context, user string, rows []ArticleTaskCostDay, asOf time.Time) error {
	bases, err := r.ListArticleTaskCostBaselines(ctx, user)
	if err != nil {
		return err
	}
	applyRecordedCostBaselines(rows, bases, asOf)
	return nil
}

func applyRecordedCostBaselines(rows []ArticleTaskCostDay, bases []ArticleTaskCostBaseline, asOf time.Time) {
	active := map[string]ArticleTaskCostBaseline{}
	pending := map[string][]ArticleTaskCostBaseline{}
	for _, b := range bases {
		if b.CreatedAt.After(asOf) {
			continue
		}
		if b.Status == "pending_review" || (b.ReviewedAt != nil && b.ReviewedAt.After(asOf)) {
			pending[b.Purpose] = append(pending[b.Purpose], b)
			continue
		}
		// Approval retires the previous active baseline without changing its review time.
		if b.ReviewedAt != nil && (b.Status == "active" || b.Status == "retired") {
			prev, ok := active[b.Purpose]
			if !ok || b.ReviewedAt.After(*prev.ReviewedAt) || (b.ReviewedAt.Equal(*prev.ReviewedAt) && b.Status == "active") {
				active[b.Purpose] = b
			}
		}
	}
	windows := map[string][]pricingWindowDay{}
	previousPricing := map[string]pricingWindowDay{}
	previous := map[string]float64{}
	for i := range rows {
		x := &rows[i]
		x.MetricEligibility = map[string]string{}
		for _, metric := range articleTaskMetrics {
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
		pricing := observedPricing(x.PricingSources)
		dayDate, _ := time.Parse(time.DateOnly, x.LocalDate)
		if last, exists := previousPricing[x.Purpose]; exists && last.day == dayDate.AddDate(0, 0, -1).Format(time.DateOnly) {
			x.PriorDayPricingChanges = pricingChanges(last.pricing, pricing)
		}
		previousPricing[x.Purpose] = pricingWindowDay{x.LocalDate, pricing}
		x.Scope = "production"
		x.RecordedPricingBasis = pricing.basis
		x.ModelMixCalls = pricing.mix
		x.PricingDefinitionVersion = "v3.1"
		x.PricingChanges = []string{}
		window := windows[x.Purpose]
		if x.Mature {
			window = appendPricingDay(window, x.LocalDate, pricing, eligibilityReason == "")
			windows[x.Purpose] = window
		}
		x.RegimeEligibleDays = len(window)
		if len(window) > 0 {
			x.RegimeWindowStart = window[0].day
			x.RegimeWindowEnd = window[len(window)-1].day
		}
		base, ok := active[x.Purpose]
		compatiblePending := false
		for _, candidate := range pending[x.Purpose] {
			if candidate.PricingDefinitionVersion == "v3.1" && candidate.PeriodEnd <= x.LocalDate && len(pricingChanges(baselinePricing(candidate), pricing)) == 0 {
				compatiblePending = true
				break
			}
		}
		x.CostMonitoringState = "collecting"
		x.CostMonitoringReason = "collecting_seven_compatible_days"
		if len(window) == 7 {
			x.CostMonitoringReason = "candidate_ready_for_admin_review"
		}
		if compatiblePending {
			x.CostMonitoringState = "pending_review"
			x.CostMonitoringReason = "candidate_awaiting_approval"
		}
		if !x.Mature {
			x.CostMonitoringState = "provisional"
			x.CostMonitoringReason = "day_not_mature"
		} else if eligibilityReason != "" || pricing.basis == "unknown" {
			x.CostMonitoringState = "degraded"
			x.CostMonitoringReason = eligibilityReason
			if x.CostMonitoringReason == "" {
				x.CostMonitoringReason = "pricing_evidence_unknown"
			}
		}
		if !ok {
			if compatiblePending {
				x.BaselineState = "pending_review"
			} else {
				x.BaselineState = "baseline_required"
			}
			continue
		}
		x.PricingDefinitionVersion = base.PricingDefinitionVersion
		x.PricingChanges = pricingChanges(baselinePricing(base), pricing)
		if base.PricingDefinitionVersion != "v3.1" && !samePricingSignature(base.PricingSignature, pricingSourceSignature(x.PricingSources)) {
			x.PricingChanges = append(x.PricingChanges, "legacy_signature_mismatch")
		}
		if base.BaselineCostPerArticleUSD > 0 && x.CostPerArticleUSD != nil {
			x.ReferenceCostDeltaPct = ptrFloat((*x.CostPerArticleUSD/base.BaselineCostPerArticleUSD - 1) * 100)
		}
		if x.Mature && x.CostMonitoringState != "degraded" {
			if len(x.PricingChanges) == 0 {
				x.CostMonitoringState = "active"
				x.CostMonitoringReason = "approved_compatible_baseline"
			} else if !compatiblePending && len(window) <= 1 {
				x.CostMonitoringState = "pricing_changed"
				x.CostMonitoringReason = "incompatible_recorded_pricing"
			}
		}
		x.BaselineID = base.ID
		x.BaselineState = "active"
		x.BaselineCostPerArticleUSD = &base.BaselineCostPerArticleUSD
		if x.LocalDate <= base.PeriodEnd {
			if x.Mature && x.CostMonitoringState != "degraded" {
				x.CostMonitoringState = "baseline_period"
				x.CostMonitoringReason = "baseline_period"
			}
			// Training observations can describe the reference but cannot generate or recover an alert.
			continue
		}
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
			if metricKey == "cost_per_article_usd" && len(x.PricingChanges) > 0 {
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
