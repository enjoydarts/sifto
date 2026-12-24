package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

type ArticleTaskCostAlert struct {
	ID                string         `json:"id"`
	Purpose           string         `json:"purpose"`
	MetricKey         string         `json:"metric_key"`
	ReasonCode        string         `json:"reason_code"`
	Direction         string         `json:"direction"`
	Severity          string         `json:"severity"`
	SuspectedStartDay string         `json:"suspected_start_day"`
	LastSeenDay       string         `json:"last_seen_day"`
	OccurrenceCount   int            `json:"occurrence_count"`
	Evidence          map[string]any `json:"evidence"`
	Status            string         `json:"status"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

type ArticleTaskCostSnapshot struct {
	ID                  string          `json:"id"`
	Purpose             string          `json:"purpose"`
	LocalDate           string          `json:"local_date"`
	Revision            int             `json:"revision"`
	IsCurrent           bool            `json:"is_current"`
	AsOf                time.Time       `json:"as_of"`
	AggregationCutoff   time.Time       `json:"aggregation_cutoff"`
	LastProcessedAsOf   time.Time       `json:"last_processed_as_of"`
	LastProcessedAt     time.Time       `json:"last_processed_at"`
	BaselineID          *string         `json:"baseline_id,omitempty"`
	ArticleCount        int64           `json:"article_count"`
	ReachedArticleCount int64           `json:"reached_article_count"`
	PricingSignature    map[string]bool `json:"pricing_signature"`
	MetricValues        map[string]any  `json:"metric_values"`
	SnapshotHash        string          `json:"snapshot_hash"`
	CapturedAt          time.Time       `json:"captured_at"`
}

// EvaluateArticleTaskCostAlerts computes and persists idempotent in-app alert
// history only. It does not send notifications or invoke external services.
// Call once after the daily article cohort has been aggregated.
func (r *EvaluationLabProductionRepo) EvaluateArticleTaskCostAlerts(ctx context.Context, user string, since, until, asOf time.Time) error {
	if err := validateProductionSignalRange(since, until); err != nil {
		return err
	}
	persistSince, persistUntil := dateOnly(since), dateOnly(until)
	querySince := persistSince.AddDate(0, 0, -2)
	rows, err := r.ListArticleTaskCostsAsOf(ctx, user, querySince, persistUntil, asOf)
	if err != nil {
		return err
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('article-task-cost-alerts:'||$1::text,0))`, user); err != nil {
		return err
	}
	type recovery struct {
		last                      time.Time
		count                     int
		baseline, purpose, metric string
	}
	recoveryByMetric := map[string]recovery{}
	for _, row := range rows {
		rowDate, parseDateErr := time.Parse(time.DateOnly, row.LocalDate)
		persistThisDay := parseDateErr == nil && !rowDate.Before(persistSince) && !rowDate.After(persistUntil)
		if persistThisDay {
			if err := persistArticleTaskCostSnapshot(ctx, tx, user, row); err != nil {
				return err
			}
		}
		if row.BaselineID == "" {
			continue
		}
		for _, signal := range row.MetricAlerts {
			windowKey := row.BaselineID + ":" + row.Purpose + ":" + signal.MetricKey
			observedDay, _ := time.Parse(time.DateOnly, row.LocalDate)
			priorWindow := recoveryByMetric[windowKey]
			if signal.ReasonCode == "" && math.Abs(signal.DeltaPct) < 30 {
				if priorWindow.count > 0 && priorWindow.last.AddDate(0, 0, 1).Equal(observedDay) {
					priorWindow.count++
				} else {
					priorWindow.count = 1
				}
				priorWindow.last = observedDay
				priorWindow.baseline = row.BaselineID
				priorWindow.purpose = row.Purpose
				priorWindow.metric = signal.MetricKey
				recoveryByMetric[windowKey] = priorWindow
			} else {
				recoveryByMetric[windowKey] = recovery{last: observedDay, count: 0, baseline: row.BaselineID, purpose: row.Purpose, metric: signal.MetricKey}
			}
			if signal.ReasonCode == "" || !persistThisDay {
				continue
			}
			direction := "down"
			if signal.DeltaPct > 0 {
				direction = "up"
			}
			start := row.LocalDate
			if signal.ReasonCode == "task_cost_shift" || signal.ReasonCode == "task_metric_shift" {
				if day, e := time.Parse(time.DateOnly, row.LocalDate); e == nil {
					start = day.AddDate(0, 0, -1).Format(time.DateOnly)
				}
			}
			severity := "warning"
			if signal.ReasonCode == "task_cost_large_shift" || signal.ReasonCode == "task_metric_large_shift" {
				severity = "critical"
			}
			evidence := map[string]any{"observed_day": row.LocalDate, "as_of": row.AsOf, "baseline_id": row.BaselineID, "metric_key": signal.MetricKey, "value": signal.Value, "baseline_value": signal.BaselineValue, "delta_pct": signal.DeltaPct, "articles": row.Articles, "reached_articles": row.ReachedArticles, "reached_rate": row.ReachedRate, "price_coverage": row.PriceCoverage, "token_coverage": row.TokenCoverage, "runtime_coverage": row.RuntimeCoverage, "completion_rate": row.CompletionRate, "pricing_sources": row.PricingSources, "pricing_source_costs_usd": row.PricingSourceCostsUSD, "recorded_pricing_basis": row.RecordedPricingBasis, "model_mix_calls": row.ModelMixCalls,
				"known_cost_usd": row.KnownCostUSD, "cost_per_article_usd": row.CostPerArticleUSD, "calls": row.Calls, "detailed_review_logs": row.DetailedReviewLogs, articleTaskDetailedReviewMetric: row.DetailedReviewLogsPer100,
				"article_completion_coverage": row.ArticleCompletionCoverage, "article_completion_p50_ms": row.ArticleCompletionP50MS, "article_completion_p95_ms": row.ArticleCompletionP95MS, "article_completion_source": row.ArticleCompletionSource}
			encoded, e := json.Marshal(evidence)
			if e != nil {
				return e
			}
			key := articleTaskAlertDedupeKey(row.BaselineID, row.Purpose, signal.MetricKey, direction, start)
			var activeKey, activeStart string
			findErr := tx.QueryRow(ctx, `SELECT deduplication_key,suspected_start_day::text FROM eval_article_task_cost_alerts WHERE user_id=$1::uuid AND baseline_id=$2::uuid AND purpose=$3 AND metric_key=$4 AND direction=$5 AND status='open' ORDER BY created_at DESC LIMIT 1`, user, row.BaselineID, row.Purpose, signal.MetricKey, direction).Scan(&activeKey, &activeStart)
			if findErr == nil {
				key = activeKey
				start = activeStart
			} else if findErr != pgx.ErrNoRows {
				return findErr
			}
			_, err = tx.Exec(ctx, `INSERT INTO eval_article_task_cost_alerts(user_id,baseline_id,purpose,metric_key,reason_code,direction,severity,suspected_start_day,last_seen_day,evidence,deduplication_key)
			 VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8::date,$9::date,$10,$11)
			 ON CONFLICT(deduplication_key) DO UPDATE SET last_seen_day=greatest(eval_article_task_cost_alerts.last_seen_day,excluded.last_seen_day),
			 reason_code=excluded.reason_code,severity=excluded.severity,
			 occurrence_count=eval_article_task_cost_alerts.occurrence_count+CASE WHEN excluded.last_seen_day>eval_article_task_cost_alerts.last_seen_day THEN 1 ELSE 0 END,
			 evidence=CASE WHEN excluded.last_seen_day>=eval_article_task_cost_alerts.last_seen_day THEN excluded.evidence ELSE eval_article_task_cost_alerts.evidence END,
			 updated_at=now(),status='open',resolved_at=NULL`, user, row.BaselineID, row.Purpose, signal.MetricKey, signal.ReasonCode, direction, severity, start, row.LocalDate, encoded, key)
			if err != nil {
				return err
			}
		}
	}
	for _, window := range recoveryByMetric {
		if window.count < 2 {
			continue
		}
		recoveryDate := window.last.Format(time.DateOnly)
		if _, err = tx.Exec(ctx, `UPDATE eval_article_task_cost_alerts SET status='resolved',resolved_at=now(),updated_at=now(),evidence=evidence||jsonb_build_object('recovery_local_date',$5::text,'recovery_rule','two adjacent eligible observations below 30 percent')
		 WHERE user_id=$1::uuid AND baseline_id=$2::uuid AND purpose=$3 AND metric_key=$4 AND status='open'`, user, window.baseline, window.purpose, window.metric, recoveryDate); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func persistArticleTaskCostSnapshot(ctx context.Context, tx pgx.Tx, user string, row ArticleTaskCostDay) error {
	var baselineID any
	if row.BaselineID != "" {
		baselineID = row.BaselineID
	}
	values := map[string]any{
		"cost_basis": row.CostBasis, "known_cost_usd": row.KnownCostUSD, "cost_per_article_usd": row.CostPerArticleUSD, "cost_per_reached_article_usd": row.CostPerReachedUSD,
		"calls": row.Calls, "call_count_is_proxy": row.CallCountIsProxy, "calls_per_article": row.CallsPerItem, "retries": row.Retries, "retries_per_article": row.RetriesPerItem,
		"input_tokens": row.InputTokens, "input_tokens_per_article": row.InputTokensPerItem, "output_tokens": row.OutputTokens, "output_tokens_per_article": row.OutputTokensPerItem,
		"token_observed_calls": row.TokenObservedCalls, "token_coverage": row.TokenCoverage, "priced_calls": row.PricedCalls, "unpriced_calls": row.UnpricedCalls, "price_coverage": row.PriceCoverage, "pricing_sources": row.PricingSources, "pricing_source_costs_usd": row.PricingSourceCostsUSD, "recorded_pricing_basis": row.RecordedPricingBasis, "model_mix_calls": row.ModelMixCalls,
		"runtime_observed_articles": row.RuntimeObservedArticles, "runtime_coverage": row.RuntimeCoverage, "completed_articles": row.CompletedArticles, "completion_rate": row.CompletionRate, "runtime_p50_ms": row.RuntimeP50MS, "runtime_p95_ms": row.RuntimeP95MS,
		"detailed_review_logs": row.DetailedReviewLogs, articleTaskDetailedReviewMetric: row.DetailedReviewLogsPer100,
		"article_completion_observed_articles": row.ArticleCompletionObservedArticles, "article_completion_coverage": row.ArticleCompletionCoverage,
		"article_completion_p50_ms": row.ArticleCompletionP50MS, "article_completion_p95_ms": row.ArticleCompletionP95MS, "article_completion_source": row.ArticleCompletionSource,
		"detector_checks": articleTaskDetectorChecks(row),
	}
	signature := pricingSourceSignature(row.PricingSources)
	var asOf time.Time
	if parsed, e := time.Parse(time.RFC3339, row.AsOf); e == nil {
		asOf = parsed
	} else {
		return fmt.Errorf("invalid snapshot as_of %q", row.AsOf)
	}
	payload := map[string]any{"scope": "production", "purpose": row.Purpose, "local_date": row.LocalDate, "article_count": row.Articles, "reached_article_count": row.ReachedArticles, "pricing_signature": signature, "metric_values": values}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(encoded)
	hash := hex.EncodeToString(sum[:])
	var currentID string
	var revision int
	var currentHash string
	var lastProcessedAsOf time.Time
	err = tx.QueryRow(ctx, `SELECT id::text,revision,snapshot_hash,last_processed_as_of FROM eval_article_task_cost_daily_snapshots WHERE user_id=$1::uuid AND purpose=$2 AND local_date=$3::date AND is_current FOR UPDATE`, user, row.Purpose, row.LocalDate).Scan(&currentID, &revision, &currentHash, &lastProcessedAsOf)
	if err == nil && lastProcessedAsOf.After(asOf) {
		return nil
	}
	if err == nil && currentHash == hash {
		_, err = tx.Exec(ctx, `UPDATE eval_article_task_cost_daily_snapshots SET last_processed_as_of=greatest(last_processed_as_of,$2),last_processed_at=now(),baseline_id=$3::uuid WHERE id=$1::uuid`, currentID, asOf, baselineID)
		return err
	}
	if err != nil && err != pgx.ErrNoRows {
		return err
	}
	if err == nil {
		if _, err = tx.Exec(ctx, `UPDATE eval_article_task_cost_daily_snapshots SET is_current=false WHERE id=$1::uuid`, currentID); err != nil {
			return err
		}
		revision++
	} else {
		revision = 1
	}
	_, err = tx.Exec(ctx, `INSERT INTO eval_article_task_cost_daily_snapshots(user_id,purpose,local_date,revision,is_current,as_of,aggregation_cutoff,baseline_id,article_count,reached_article_count,pricing_signature,metric_values,snapshot_hash,last_processed_as_of,last_processed_at)
	 VALUES($1::uuid,$2,$3::date,$4,true,$5,$5,$6::uuid,$7,$8,$9,$10,$11,$5,now())`, user, row.Purpose, row.LocalDate, revision, asOf, baselineID, row.Articles, row.ReachedArticles, signature, values, hash)
	return err
}

// These receipts are committed with the daily snapshot and alert transaction.
// A non-empty alert reason means the threshold was reached, including a
// deduplicated repeat. An eligible measurement with no reason is a normal
// completed check, not an absent detector result.
func articleTaskDetectorChecks(row ArticleTaskCostDay) map[string]map[string]any {
	checks := make(map[string]map[string]any, len(articleTaskMetrics))
	for _, metric := range articleTaskMetrics {
		reason := row.MetricEligibility[metric]
		if reason == "" || reason == "eligible" {
			switch {
			case row.BaselineID == "":
				reason = "baseline_not_approved"
			case row.CostMonitoringState == "baseline_period":
				reason = "baseline_period"
			default:
				reason = "baseline_metric_unavailable"
			}
		}
		checks[metric] = map[string]any{"status": "skipped", "reason": reason, "baseline_id": row.BaselineID}
	}
	for _, signal := range row.MetricAlerts {
		checks[signal.MetricKey] = map[string]any{"status": "success", "reason": signal.ReasonCode,
			"alert_triggered": signal.ReasonCode != "", "baseline_id": row.BaselineID}
	}
	return checks
}

func (r *EvaluationLabProductionRepo) ListArticleTaskCostSnapshots(ctx context.Context, user string, since, until time.Time, includeHistory bool) ([]ArticleTaskCostSnapshot, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT id::text,purpose,local_date::text,revision,is_current,as_of,aggregation_cutoff,last_processed_as_of,last_processed_at,baseline_id::text,article_count,reached_article_count,pricing_signature,metric_values,snapshot_hash,captured_at
	 FROM eval_article_task_cost_daily_snapshots WHERE user_id=$1::uuid AND local_date BETWEEN $2::date AND $3::date AND ($4::boolean OR is_current)
	 ORDER BY local_date,purpose,revision`, user, since.Format(time.DateOnly), until.Format(time.DateOnly), includeHistory)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArticleTaskCostSnapshot, 0)
	for rows.Next() {
		var x ArticleTaskCostSnapshot
		var signature, values []byte
		if err := rows.Scan(&x.ID, &x.Purpose, &x.LocalDate, &x.Revision, &x.IsCurrent, &x.AsOf, &x.AggregationCutoff, &x.LastProcessedAsOf, &x.LastProcessedAt, &x.BaselineID, &x.ArticleCount, &x.ReachedArticleCount, &signature, &values, &x.SnapshotHash, &x.CapturedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(signature, &x.PricingSignature); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(values, &x.MetricValues); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (r *EvaluationLabProductionRepo) ListArticleTaskCostAlerts(ctx context.Context, user string, since, until time.Time) ([]ArticleTaskCostAlert, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT a.id::text,purpose,metric_key,reason_code,direction,severity,suspected_start_day::text,last_seen_day::text,occurrence_count,evidence,
	 CASE WHEN a.status='open' AND EXISTS(SELECT 1 FROM eval_audit v WHERE v.user_id=a.user_id AND v.action='article_task_cost_alert_acknowledged'
		 AND v.details->>'alert_id'=a.id::text) THEN 'acknowledged' ELSE a.status END,a.created_at,a.updated_at
	 FROM eval_article_task_cost_alerts a
	 WHERE a.user_id=$1::uuid AND last_seen_day BETWEEN $2::date AND $3::date ORDER BY last_seen_day DESC,a.created_at DESC LIMIT 1000`, user, since.Format(time.DateOnly), until.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArticleTaskCostAlert, 0)
	for rows.Next() {
		var a ArticleTaskCostAlert
		var raw []byte
		if err := rows.Scan(&a.ID, &a.Purpose, &a.MetricKey, &a.ReasonCode, &a.Direction, &a.Severity, &a.SuspectedStartDay, &a.LastSeenDay, &a.OccurrenceCount, &raw, &a.Status, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &a.Evidence); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *EvaluationLabProductionRepo) ReviewArticleTaskCostAlert(ctx context.Context, user, id, reason string, resolve bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var open bool
	if err := tx.QueryRow(ctx, `SELECT status='open' FROM eval_article_task_cost_alerts WHERE user_id=$1 AND id=$2 FOR UPDATE`, user, id).Scan(&open); err != nil {
		return err
	}
	if !open {
		return tx.Commit(ctx)
	}
	action := "article_task_cost_alert_acknowledged"
	if resolve {
		if _, err := tx.Exec(ctx, `UPDATE eval_article_task_cost_alerts SET status='resolved',resolved_at=now(),updated_at=now()
			WHERE user_id=$1 AND id=$2`, user, id); err != nil {
			return err
		}
		action = "article_task_cost_alert_resolved"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1::uuid,$2,jsonb_build_object('alert_id',$3::text,'reason',$4::text,'actor_id',$1::uuid::text))`,
		user, action, id, reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func articleTaskAlertDedupeKey(baselineID, purpose, metric, direction, start string) string {
	value := fmt.Sprintf("%s:%s:%s:%s:%s", baselineID, purpose, metric, direction, start)
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}
