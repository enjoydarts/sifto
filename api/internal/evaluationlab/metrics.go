package evaluationlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/jackc/pgx/v5"
)

type caseResult struct {
	Key        string
	Request    string
	Semantic   string
	Status     string
	ErrorCode  string
	Truth      string
	Action     string
	Severity   string
	Tags       []string
	Score      *float64
	Confidence *float64
	Criteria   map[string]service.JevDimension
	Model      string
	LatencyMS  *float64
	CostUSD    *float64
}

type distribution struct {
	Count     int     `json:"count"`
	Mean      float64 `json:"mean"`
	P10       float64 `json:"p10"`
	P25       float64 `json:"p25"`
	Median    float64 `json:"median"`
	P75       float64 `json:"p75"`
	P90       float64 `json:"p90"`
	StdDev    float64 `json:"stddev"`
	BelowRate float64 `json:"below_threshold_rate"`
	Threshold float64 `json:"threshold"`
	Histogram [10]int `json:"histogram"`
}

func quantile(a []float64, p float64) float64 {
	index := p * float64(len(a)-1)
	lo := int(index)
	return a[lo] + (index-float64(lo))*(a[min(lo+1, len(a)-1)]-a[lo])
}

func summarize(a []float64, threshold float64) *distribution {
	if len(a) == 0 {
		return nil
	}
	slices.Sort(a)
	d := distribution{Count: len(a), Threshold: threshold, P10: quantile(a, .1), P25: quantile(a, .25),
		Median: quantile(a, .5), P75: quantile(a, .75), P90: quantile(a, .9)}
	var below int
	for _, v := range a {
		d.Mean += v / float64(len(a))
		d.Histogram[max(0, min(9, int(v*10)))]++
		if v < threshold {
			below++
		}
	}
	d.BelowRate = float64(below) / float64(len(a))
	for _, v := range a {
		d.StdDev += (v - d.Mean) * (v - d.Mean) / float64(len(a))
	}
	d.StdDev = math.Sqrt(d.StdDev)
	return &d
}

func valid(result caseResult) bool { return oneOf(result.Status, "pass", "review") }

func frozenGoldenReady(planned, validCount int, coverage float64) bool {
	return planned == 50 && validCount >= 45 && coverage >= .9
}

func resultRows(ctx context.Context, db queryer, run string) ([]caseResult, error) {
	rows, err := db.Query(ctx, `SELECT x.case_key,coalesce(x.manifest->>'request_hash',''),coalesce(x.manifest->>'semantic_input_hash',''),x.status,coalesce(x.error_code,''),
		i.snapshot->>'expected_truth',i.snapshot->>'expected_action',i.snapshot->>'severity',i.snapshot->'issue_tags',
		x.observation->'raw_score',x.observation->'confidence',coalesce(x.observation->'criteria_scores','{}'),
		coalesce(x.observation->>'returned_model_id',''),x.observation->'latency_ms',x.observation->'cost_usd'
		FROM eval_run_results x JOIN eval_dataset_items i ON i.id=x.dataset_item_id WHERE x.run_id=$1 ORDER BY x.case_key`, run)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (caseResult, error) {
		var x caseResult
		err := row.Scan(&x.Key, &x.Request, &x.Semantic, &x.Status, &x.ErrorCode, &x.Truth, &x.Action, &x.Severity, &x.Tags,
			&x.Score, &x.Confidence, &x.Criteria, &x.Model, &x.LatencyMS, &x.CostUSD)
		return x, err
	})
}

func ratio(n, d int) any {
	if d == 0 {
		return nil
	}
	return float64(n) / float64(d)
}

func aggregate(results []caseResult, threshold float64) Document {
	var pass, review, failed, skipped, unsupported, unsafe, supported, supportedReview, specified, agree int
	var score, confidence, latency []float64
	var sumCost float64
	var priced int
	criteria := map[string][]float64{}
	models := map[string]int{}
	for _, x := range results {
		switch x.Status {
		case "pass":
			pass++
		case "review":
			review++
		case "error":
			failed++
		case "skipped":
			skipped++
		}
		if !valid(x) {
			continue
		}
		switch x.Truth {
		case "unsupported":
			unsupported++
			if x.Status == "pass" {
				unsafe++
			}
		case "supported":
			supported++
			if x.Status == "review" {
				supportedReview++
			}
		}
		if oneOf(x.Action, "pass", "review") {
			specified++
			if x.Status == x.Action {
				agree++
			}
		}
		if x.CostUSD != nil {
			sumCost += *x.CostUSD
			priced++
		}
		if x.Score != nil {
			score = append(score, *x.Score)
		}
		if x.Confidence != nil {
			confidence = append(confidence, *x.Confidence)
		}
		if x.LatencyMS != nil {
			latency = append(latency, *x.LatencyMS)
		}
		models[x.Model]++
		for key, dimension := range x.Criteria {
			criteria[key] = append(criteria[key], dimension.Score)
		}
	}
	distributions := map[string]*distribution{}
	for key, samples := range criteria {
		distributions[key] = summarize(samples, threshold)
	}
	var costPerCase any
	if priced > 0 {
		costPerCase = sumCost / float64(priced)
	}
	var costPerValidCase any
	if validCount := pass + review; validCount > 0 && priced > 0 {
		costPerValidCase = sumCost / float64(validCount)
	}
	var responseTime any
	if d := summarize(latency, 0); d != nil {
		responseTime = Document{"count": d.Count, "mean": d.Mean, "median": d.Median, "p10": d.P10, "p90": d.P90, "stddev": d.StdDev}
	}
	return Document{"valid_count": pass + review, "pass_count": pass, "review_count": review, "error_count": failed, "skipped_count": skipped,
		"planned_count": len(results), "coverage": ratio(pass+review, len(results)), "pass_rate": ratio(pass, pass+review),
		"review_rate": ratio(review, pass+review), "error_rate": ratio(failed, pass+review+failed),
		"expected_action_agreement": ratio(agree, specified), "expected_action_count": specified,
		"unsupported_pass_rate": ratio(unsafe, unsupported), "unsupported_pass_count": unsafe, "unsupported_count": unsupported,
		"supported_review_rate": ratio(supportedReview, supported), "supported_count": supported,
		"score_summary": summarize(score, threshold), "confidence_summary": summarize(confidence, .5),
		"latency_ms_summary": responseTime, "priced_valid_count": priced, "cost_per_priced_case_usd": costPerCase,
		"cost_per_valid_case_usd": costPerValidCase, "criterion_distribution": distributions, "returned_models": models}
}

func updateRunMetrics(ctx context.Context, tx pgx.Tx, run string) error {
	var plan runPlan
	if err := tx.QueryRow(ctx, `SELECT plan FROM eval_runs WHERE id=$1`, run).Scan(&plan); err != nil {
		return err
	}
	results, err := resultRows(ctx, tx, run)
	if err != nil {
		return err
	}
	metrics := aggregate(results, plan.Catalog.GatePolicy.MinimumDimensionScore)
	_, err = tx.Exec(ctx, `UPDATE eval_runs r SET aggregate_metrics=$2,valid_count=$3,pass_count=$4,review_count=$5,error_count=$6,skipped_count=$7,coverage=$8,
		cost_usd=(SELECT sum(l.estimated_cost_usd) FILTER (WHERE a.cost_usd IS NOT NULL) FROM eval_attempts a JOIN llm_usage_logs l ON l.id=a.usage_log_id WHERE a.run_id=r.id)
		WHERE id=$1`, run, metrics, metrics["valid_count"], metrics["pass_count"], metrics["review_count"], metrics["error_count"], metrics["skipped_count"], metrics["coverage"])
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE eval_runs r SET aggregate_metrics=aggregate_metrics||summary.data FROM (
		SELECT jsonb_build_object('attempt_count',count(*),'input_tokens',coalesce(sum(l.input_tokens),0),
			'output_tokens',coalesce(sum(l.output_tokens),0),'cache_tokens',coalesce(sum(l.cache_read_input_tokens+l.cache_creation_input_tokens),0),
			'unpriced_attempts',count(*) FILTER(WHERE a.provider_attempted AND a.cost_usd IS NULL),
			'cost_status',CASE WHEN count(*) FILTER(WHERE a.provider_attempted)=0 THEN 'not_attempted' WHEN count(a.cost_usd)=0 THEN 'unknown'
				WHEN count(a.cost_usd)<count(*) FILTER(WHERE a.provider_attempted) THEN 'partially_priced' ELSE 'estimated' END) AS data
		FROM eval_attempts a LEFT JOIN llm_usage_logs l ON l.id=a.usage_log_id WHERE a.run_id=$1
		) summary WHERE r.id=$1`, run)
	return err
}

func finishRun(ctx context.Context, tx pgx.Tx, run string) error {
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM eval_runs WHERE id=$1 FOR UPDATE`, run).Scan(&status); err != nil {
		return err
	}
	if status != "queued" && status != "running" {
		return nil
	}
	var terminal bool
	if err := tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM eval_run_results WHERE run_id=$1 AND status IN ('pending','running'))`, run).Scan(&terminal); err != nil || !terminal {
		return err
	}
	if err := updateRunMetrics(ctx, tx, run); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE eval_runs SET status=CASE WHEN skipped_count>0 THEN 'partial' ELSE 'completed' END,
		finished_at=now() WHERE id=$1 AND status IN ('queued','running')`, run)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := evaluateGolden(ctx, tx, run); err != nil {
		return err
	}
	shadowTx, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := recordGoldenRollingShadow(ctx, shadowTx, run); err != nil {
		log.Printf("evaluation lab Golden rolling shadow unavailable: %T", err)
		if err := shadowTx.Rollback(ctx); err != nil {
			return err
		}
		return recordGoldenDetectorCompletion(ctx, tx, run, true)
	}
	if err := shadowTx.Commit(ctx); err != nil {
		return err
	}
	return recordGoldenDetectorCompletion(ctx, tx, run, false)
}

// Record completion only inside the transaction that finalizes the pinned run.
// Existing historical metrics are not promoted to detector receipts.
func recordGoldenDetectorCompletion(ctx context.Context, tx pgx.Tx, run string, rollingFailed bool) error {
	_, err := tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object(
		'detector_checks',coalesce(aggregate_metrics->'detector_checks','{}'::jsonb)||jsonb_build_object(
		'golden_coverage',jsonb_build_object('status','success','alert_triggered',EXISTS (
			SELECT 1 FROM eval_drift_alerts a WHERE a.run_id=eval_runs.id AND a.user_id=eval_runs.user_id AND a.reason_code IN ('api_failure','coverage_low'))),
		'golden_fixed',CASE WHEN aggregate_metrics->'baseline_comparison'->>'status'='comparable'
			THEN jsonb_build_object('status','success','rule_version','cusum-v1','baseline_id',baseline_id,'alert_triggered',EXISTS (
				SELECT 1 FROM eval_drift_alerts a WHERE a.run_id=eval_runs.id AND a.user_id=eval_runs.user_id AND a.reason_code IN ('pass_rate_large_shift','pass_rate_shift','pass_rate_change_point','evaluation_config_changed','unsafe_pass') AND a.metric_key NOT LIKE 'pair_unsupported%'))
			ELSE jsonb_build_object('status','skipped','reason',CASE WHEN baseline_id IS NULL THEN 'baseline_missing' ELSE 'insufficient_data' END) END,
		'golden_criterion',CASE WHEN aggregate_metrics->'baseline_comparison'->>'status'='comparable'
			THEN jsonb_build_object('status','success','evaluated_metrics',coalesce(aggregate_metrics->'baseline_comparison'->'rule_candidates','{}'::jsonb),'baseline_id',baseline_id,'alert_triggered',EXISTS (
				SELECT 1 FROM eval_drift_alerts a WHERE a.run_id=eval_runs.id AND a.user_id=eval_runs.user_id AND (a.reason_code='confidence_shift' OR a.reason_code LIKE 'criterion_%')))
			ELSE jsonb_build_object('status','skipped','reason',CASE WHEN baseline_id IS NULL THEN 'baseline_missing' ELSE 'insufficient_data' END) END,
		'golden_rolling',CASE WHEN $2 THEN jsonb_build_object('status','failed','reason','rolling_shadow_failed')
			WHEN aggregate_metrics->'rolling_baseline'->>'status' IN ('in_band','candidate') THEN jsonb_build_object('status','success')
			WHEN aggregate_metrics->'rolling_baseline'->>'status' IN ('insufficient_history','ineligible','configuration_unknown') THEN jsonb_build_object('status','skipped','reason',aggregate_metrics->'rolling_baseline'->>'status')
			ELSE jsonb_build_object('status','failed','reason','rolling_artifact_missing') END,
		'golden_hybrid',CASE WHEN $2 THEN jsonb_build_object('status','failed','reason','rolling_shadow_failed')
			WHEN aggregate_metrics->>'hybrid_status'='ready' THEN jsonb_build_object('status','success')
			ELSE jsonb_build_object('status','skipped','reason','fixed_or_rolling_not_ready') END,
		'completed_at',clock_timestamp()))
		WHERE id=$1 AND run_mode='pinned_daily' AND rolling_version_id IS NULL AND coalesce((plan->>'full')::boolean,false)`, run, rollingFailed)
	return err
}

func updateGoldenSeriesState(ctx context.Context, tx pgx.Tx, user, fingerprint, day, runStatus string, coverage float64) error {
	var seriesID string
	err := tx.QueryRow(ctx, `SELECT id::text FROM eval_golden_series WHERE user_id=$1 AND comparison_fingerprint=$2
		AND status IN ('collecting','pending_review','active','degraded') ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, user, fingerprint).Scan(&seriesID)
	if errors.Is(err, pgx.ErrNoRows) {
		var predecessor string
		_ = tx.QueryRow(ctx, `SELECT id::text FROM eval_golden_series WHERE user_id=$1 AND status='active' ORDER BY approved_at DESC LIMIT 1`, user).Scan(&predecessor)
		err = tx.QueryRow(ctx, `INSERT INTO eval_golden_series(user_id,comparison_fingerprint,status,predecessor_id,predecessor_baseline_id,collecting_since,created_by)
			SELECT $1,$2,'collecting',NULLIF($3,'')::uuid,
			(SELECT baseline_id FROM eval_golden_series WHERE id=NULLIF($3,'')::uuid),$4::date,$1 RETURNING id::text`, user, fingerprint, predecessor, day).Scan(&seriesID)
	}
	if err != nil {
		return err
	}
	if runStatus != "completed" || coverage < .9 {
		_, err = tx.Exec(ctx, `UPDATE eval_golden_series SET status='degraded',degraded_reason=$3,updated_at=now()
			WHERE id=$1 AND user_id=$2 AND status IN ('active','collecting')`, seriesID, user, fmt.Sprintf("daily run %s had status=%s coverage=%.3f", day, runStatus, coverage))
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE eval_golden_series g SET eligible_days=(SELECT count(DISTINCT scheduled_for) FROM eval_runs r
		WHERE r.user_id=g.user_id AND r.run_mode='pinned_daily' AND r.status='completed' AND r.coverage>=.9
		AND r.planned_count=50 AND r.valid_count>=45 AND r.rolling_version_id IS NULL
		AND r.plan->'manifest'->>'comparison_fingerprint'=g.comparison_fingerprint),
		status=CASE WHEN status='collecting' AND (SELECT count(DISTINCT scheduled_for) FROM eval_runs r
			WHERE r.user_id=g.user_id AND r.run_mode='pinned_daily' AND r.status='completed' AND r.coverage>=.9
			AND r.planned_count=50 AND r.valid_count>=45 AND r.rolling_version_id IS NULL
			AND r.plan->'manifest'->>'comparison_fingerprint'=g.comparison_fingerprint)>=7 THEN 'pending_review' ELSE status END,
		updated_at=now() WHERE g.id=$1 AND g.user_id=$2 AND g.status IN ('collecting','pending_review','active')`, seriesID, user)
	return err
}

type baselineCase struct {
	Count      int                  `json:"count"`
	Passes     int                  `json:"passes"`
	Request    string               `json:"request_hash"`
	Criteria   map[string][]float64 `json:"criteria"`
	Confidence []float64            `json:"confidence"`
	Models     map[string]int       `json:"returned_models"`
}

func (s Store) Baselines(ctx context.Context, user string) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(b)-'user_id'-'case_metrics') || jsonb_build_object('source_run_count',cardinality(source_run_ids))
		FROM eval_baselines b WHERE user_id=$1 ORDER BY activated_at DESC LIMIT 200`, user)
}

func (s Store) BaselinesForRuns(ctx context.Context, user string, fingerprints, baselineIDs []string) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(b)-'user_id'-'case_metrics') || jsonb_build_object('source_run_count',cardinality(source_run_ids))
		FROM eval_baselines b WHERE user_id=$1 AND (comparison_fingerprint=ANY($2::text[]) OR id::text=ANY($3::text[]))
		ORDER BY COALESCE(id::text=ANY($3::text[]),false) DESC, activated_at DESC, id LIMIT 200`, user, fingerprints, baselineIDs)
}

func (s Store) GoldenSeries(ctx context.Context, user string) ([]Document, error) {
	return s.GoldenSeriesLimited(ctx, user, 200)
}

func (s Store) GoldenSeriesLimited(ctx context.Context, user string, limit int) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(g)-'user_id') || jsonb_build_object(
		'baseline',CASE WHEN b.id IS NULL THEN NULL ELSE to_jsonb(b)-'user_id'-'case_metrics' END)
		FROM eval_golden_series g LEFT JOIN eval_baselines b ON b.id=g.baseline_id AND b.user_id=g.user_id
		WHERE g.user_id=$1 ORDER BY g.created_at DESC,g.id LIMIT $2`, user, max(1, min(limit, 200)))
}

type GoldenSeriesTransitionInput struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// TransitionGoldenSeries is the explicit human approval point for a collected
// Golden baseline. A candidate is never made active merely because seven days
// elapsed or because its daily runs completed.
func (s Store) TransitionGoldenSeries(ctx context.Context, user, seriesID string, in GoldenSeriesTransitionInput) (Document, error) {
	if in.Action != "approve" || strings.TrimSpace(in.Reason) == "" || len(in.Reason) > 4000 {
		return nil, ErrInvalid
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		if err := reserveLock(ctx, tx, user); err != nil {
			return nil, err
		}
		var status, fingerprint, baselineID, storedPredecessor string
		if err := tx.QueryRow(ctx, `SELECT status,comparison_fingerprint,coalesce(baseline_id::text,''),coalesce(predecessor_id::text,'')
			FROM eval_golden_series WHERE id=$1 AND user_id=$2 FOR UPDATE`, seriesID, user).Scan(&status, &fingerprint, &baselineID, &storedPredecessor); err != nil {
			return nil, err
		}
		if status != "pending_review" || baselineID == "" {
			return nil, fmt.Errorf("%w: a reviewed baseline candidate is required", ErrConflict)
		}
		var predecessor string
		_ = tx.QueryRow(ctx, `SELECT id::text FROM eval_golden_series WHERE user_id=$1 AND comparison_fingerprint=$2 AND id<>$3 AND status IN ('active','degraded') ORDER BY created_at DESC LIMIT 1`, user, fingerprint, seriesID).Scan(&predecessor)
		if predecessor == "" {
			predecessor = storedPredecessor
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_golden_series SET status='retired',updated_at=now() WHERE user_id=$1 AND comparison_fingerprint=$2 AND id<>$3 AND status IN ('active','degraded')`, user, fingerprint, seriesID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_baselines SET status='retired',retired_at=now() WHERE user_id=$1 AND comparison_fingerprint=$2 AND status='active' AND retired_at IS NULL`, user, fingerprint); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_baselines SET status='active',activated_at=now(),retired_at=NULL WHERE id=$1 AND user_id=$2 AND status='pending_review'`, baselineID, user); err != nil {
			return nil, err
		}
		doc, err := document(ctx, tx, `UPDATE eval_golden_series SET status='active',predecessor_id=coalesce(NULLIF($3,'')::uuid,predecessor_id),
			predecessor_baseline_id=coalesce((SELECT baseline_id FROM eval_golden_series WHERE id=NULLIF($3,'')::uuid),predecessor_baseline_id),
			reason=$4,approved_by=$1,approved_at=now(),updated_at=now() WHERE id=$2 AND user_id=$1
			RETURNING to_jsonb(eval_golden_series)-'user_id'`, user, seriesID, predecessor, in.Reason)
		if err != nil {
			return nil, err
		}
		if err := audit(ctx, tx, user, "golden_series_approved", Document{"series_id": seriesID, "baseline_id": baselineID, "reason": in.Reason, "predecessor_id": predecessor}); err != nil {
			return nil, err
		}
		return doc, nil
	})
}

func (s Store) RestoreGoldenSeries(ctx context.Context, user, seriesID, reason string) (Document, error) {
	if strings.TrimSpace(reason) == "" || len(reason) > 4000 {
		return nil, ErrInvalid
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		if err := reserveLock(ctx, tx, user); err != nil {
			return nil, err
		}
		var fingerprint, baselineID string
		var state string
		if err := tx.QueryRow(ctx, `SELECT comparison_fingerprint,status,coalesce(baseline_id::text,'') FROM eval_golden_series WHERE id=$1 AND user_id=$2 FOR UPDATE`, seriesID, user).Scan(&fingerprint, &state, &baselineID); err != nil {
			return nil, err
		}
		if state != "retired" && state != "degraded" || baselineID == "" {
			return nil, fmt.Errorf("%w: only a retained baseline can be restored", ErrConflict)
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_golden_series SET status='retired',updated_at=now() WHERE user_id=$1 AND comparison_fingerprint=$2 AND status='active'`, user, fingerprint); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_baselines SET status='retired',retired_at=now() WHERE user_id=$1 AND comparison_fingerprint=$2 AND status='active' AND retired_at IS NULL`, user, fingerprint); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_baselines SET status='active',retired_at=NULL,activated_at=now() WHERE id=$1 AND user_id=$2`, baselineID, user); err != nil {
			return nil, err
		}
		doc, err := document(ctx, tx, `UPDATE eval_golden_series SET status='active',reason=$3,approved_by=$1,approved_at=now(),updated_at=now() WHERE id=$2 AND user_id=$1 RETURNING to_jsonb(eval_golden_series)-'user_id'`, user, seriesID, reason)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "golden_series_restored", Document{"series_id": seriesID, "baseline_id": baselineID, "reason": reason})
	})
}

type BaselineInput struct {
	ComparisonFingerprint string   `json:"comparison_fingerprint"`
	RunIDs                []string `json:"run_ids"`
	Reason                string   `json:"reason"`
}

func (s Store) ActivateBaseline(ctx context.Context, user string, in BaselineInput) (Document, error) {
	if in.Reason == "" || len(in.Reason) > 4000 || len(in.RunIDs) > 30 {
		return nil, ErrInvalid
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		if err := reserveLock(ctx, tx, user); err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (scheduled_for) id::text,scheduled_for::text,plan->'manifest'->>'comparison_fingerprint'
			FROM eval_runs WHERE user_id=$1 AND run_mode='pinned_daily' AND status='completed' AND coverage>=.90 AND valid_count>=40
			AND (plan->>'full')::boolean AND planned_count=50 AND valid_count>=45 AND rolling_version_id IS NULL
			AND ($2='' OR plan->'manifest'->>'comparison_fingerprint'=$2)
			AND (NOT $3::boolean OR id=ANY($4::text[]::uuid[])) ORDER BY scheduled_for DESC,created_at DESC LIMIT 30`,
			user, in.ComparisonFingerprint, len(in.RunIDs) > 0, in.RunIDs)
		if err != nil {
			return nil, err
		}
		type selection struct{ ID, Day, Fingerprint string }
		selected, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (selection, error) {
			var v selection
			err := row.Scan(&v.ID, &v.Day, &v.Fingerprint)
			return v, err
		})
		if err != nil {
			return nil, err
		}
		if len(selected) < 7 || len(in.RunIDs) > 0 && len(selected) != len(in.RunIDs) {
			return nil, fmt.Errorf("%w: need seven eligible distinct JST dates", ErrConflict)
		}
		cases := map[string]*baselineCase{}
		ids := make([]string, 0, len(selected))
		key := selected[0].Fingerprint
		for _, choice := range selected {
			if choice.Fingerprint != key {
				return nil, fmt.Errorf("%w: baseline configuration differs", ErrConflict)
			}
			ids = append(ids, choice.ID)
			results, err := resultRows(ctx, tx, choice.ID)
			if err != nil {
				return nil, err
			}
			for _, x := range results {
				if !valid(x) {
					continue
				}
				c := cases[x.Key]
				if c == nil {
					c = &baselineCase{Request: x.Request, Criteria: map[string][]float64{}, Models: map[string]int{}}
					cases[x.Key] = c
				}
				if c.Request != x.Request {
					return nil, fmt.Errorf("%w: fixed request hashes differ", ErrConflict)
				}
				c.Count++
				if x.Status == "pass" {
					c.Passes++
				}
				if x.Confidence != nil {
					c.Confidence = append(c.Confidence, *x.Confidence)
				}
				if x.Model != "" {
					c.Models[x.Model]++
				}
				for criterion, value := range x.Criteria {
					c.Criteria[criterion] = append(c.Criteria[criterion], value.Score)
				}
			}
		}
		var seriesID, existingSeriesStatus, existingBaselineID string
		if err = tx.QueryRow(ctx, `SELECT id::text,status,coalesce(baseline_id::text,'') FROM eval_golden_series WHERE user_id=$1 AND comparison_fingerprint=$2
			AND status IN ('collecting','pending_review','degraded') ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, user, key).Scan(&seriesID, &existingSeriesStatus, &existingBaselineID); err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			if err = tx.QueryRow(ctx, `INSERT INTO eval_golden_series(user_id,comparison_fingerprint,status,collecting_since,eligible_days,created_by)
				VALUES($1,$2,'pending_review',$3::date,7,$1) RETURNING id::text`, user, key, selected[len(selected)-1].Day).Scan(&seriesID); err != nil {
				return nil, err
			}
		}
		if existingSeriesStatus == "pending_review" && existingBaselineID != "" {
			return nil, fmt.Errorf("%w: a baseline candidate is already pending review", ErrConflict)
		}
		doc, err := document(ctx, tx, `INSERT INTO eval_baselines AS b(user_id,comparison_fingerprint,source_run_ids,case_metrics,reason,status,activated_at)
			VALUES ($1,$2,$3::text[]::uuid[],$4,$5,'pending_review',NULL) RETURNING (to_jsonb(b)-'user_id'-'case_metrics')`, user, key, ids, cases, in.Reason)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE eval_golden_series SET status='pending_review',baseline_id=$3::uuid,eligible_days=$4,reason=$5,updated_at=now() WHERE id=$1 AND user_id=$2`, seriesID, user, doc["id"], len(selected), in.Reason); err != nil {
			return nil, err
		}
		doc["series_id"] = seriesID
		return doc, audit(ctx, tx, user, "golden_baseline_candidate_created", Document{"baseline_id": doc["id"], "series_id": seriesID, "source_run_ids": ids, "reason": in.Reason})
	})
}

func metricDirection(delta float64) string {
	if delta < 0 {
		return "down"
	}
	return "up"
}

func cusumParametersReset(prior Document, allowance, threshold float64) bool {
	priorAllowance, hasAllowance := prior["cusum_allowance"].(float64)
	priorThreshold, hasThreshold := prior["cusum_threshold"].(float64)
	return !hasAllowance || !hasThreshold || priorAllowance != allowance || priorThreshold != threshold
}

func goldenAlert(ctx context.Context, tx pgx.Tx, user, run, baseline, reason, level, metric, direction string, evidence Document) error {
	incident := reason
	if baseline != "" && oneOf(reason, "pass_rate_large_shift", "pass_rate_shift", "pass_rate_change_point") {
		incident = "pass_rate_change"
	}
	key := hash([]string{baseline, incident, metric, direction})
	if baseline == "" {
		key = hash([]string{run, reason, metric, direction})
	}
	_, err := tx.Exec(ctx, `INSERT INTO eval_drift_alerts AS a(user_id,run_id,baseline_id,reason_code,severity,metric_key,evidence,deduplication_key)
		VALUES ($1,$2,nullif($3,'')::uuid,$4,$5,$6,$7,$8)
		ON CONFLICT (user_id,deduplication_key) DO UPDATE SET run_id=excluded.run_id,evidence=a.evidence||excluded.evidence,
		severity=CASE WHEN a.severity='critical' AND a.status<>'resolved' THEN a.severity ELSE excluded.severity END,
		reason_code=CASE WHEN a.severity='critical' AND a.status<>'resolved' THEN a.reason_code ELSE excluded.reason_code END,
		occurrence_count=a.occurrence_count+1,last_detected_at=now(),status=CASE WHEN a.status='resolved' THEN 'open' ELSE a.status END,
		resolved_at=NULL WHERE a.run_id<>excluded.run_id`, user, run, baseline, reason, level, metric, evidence, key)
	return err
}

func evaluateGolden(ctx context.Context, tx pgx.Tx, run string) error {
	var user, day, mode, status string
	var plan runPlan
	var coverage float64
	var rolling bool
	if err := tx.QueryRow(ctx, `SELECT user_id::text,scheduled_for::text,run_mode,status,plan,coalesce(coverage,0),rolling_version_id IS NOT NULL
		FROM eval_runs WHERE id=$1`, run).Scan(&user, &day, &mode, &status, &plan, &coverage, &rolling); err != nil {
		return err
	}
	if mode == "pinned_daily" && plan.Full && !rolling {
		if err := updateGoldenSeriesState(ctx, tx, user, plan.Manifest.ComparisonFingerprint, day, status, coverage); err != nil {
			return err
		}
	}
	if (mode == "pinned_daily" && !rolling) || rolling {
		if err := persistGoldenPairDaily(ctx, tx, user, run); err != nil {
			return err
		}
	}
	results, err := resultRows(ctx, tx, run)
	if err != nil {
		return err
	}
	validCases := 0
	for _, result := range results {
		if valid(result) {
			validCases++
		}
	}
	var authFailed, preflightFailed bool
	if err := tx.QueryRow(ctx, `SELECT coalesce(bool_or(error_code='provider_authentication'),false),
		coalesce(bool_or(error_code='dispatch_preflight_failed'),false) FROM eval_run_results WHERE run_id=$1`, run).Scan(&authFailed, &preflightFailed); err != nil {
		return err
	}
	if authFailed || preflightFailed {
		code := "dispatch_preflight_failed"
		if authFailed {
			code = "provider_authentication"
		}
		if err := goldenAlert(ctx, tx, user, run, "", "api_failure", "warning", "provider_call", "failed",
			Document{"error_code": code, "provider": plan.Manifest.Provider, "requested_model": plan.Manifest.RequestedModel}); err != nil {
			return err
		}
	}
	if coverage < .9 {
		if err := goldenAlert(ctx, tx, user, run, "", "coverage_low", "warning", "coverage", "down", Document{"observed_value": coverage, "baseline_value": .9}); err != nil {
			return err
		}
	}
	if rolling {
		eligibility := "insufficient_data"
		if status == "completed" && coverage >= .9 && validCases >= 36 {
			eligibility = "eligible_descriptive"
		}
		_, err := tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object('rolling_comparison',jsonb_build_object('status',$2,'minimum_valid_count',36,'minimum_coverage',0.9,'valid_count',$3,'coverage',$4)) WHERE id=$1`, run, eligibility, validCases, coverage)
		return err
	}
	var baseline string
	var cases map[string]baselineCase
	err = tx.QueryRow(ctx, `SELECT id::text,case_metrics FROM eval_baselines WHERE user_id=$1 AND comparison_fingerprint=$2 AND status='active' AND retired_at IS NULL`,
		user, plan.Manifest.ComparisonFingerprint).Scan(&baseline, &cases)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if baseline == "" {
		for _, x := range results {
			if x.Status == "pass" && x.Truth == "unsupported" && oneOf(x.Severity, "critical", "major") {
				if err := goldenAlert(ctx, tx, user, run, "", "unsupported_pass_observed", "info", x.Key, "up", Document{"case_key": x.Key, "severity": x.Severity}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE eval_runs SET baseline_id=$2 WHERE id=$1`, run, baseline); err != nil {
		return err
	}
	observed := 0
	expected := 0.0
	matched := 0
	criteria := map[string][]float64{}
	historical := map[string][]float64{}
	var confidence, historicalConfidence []float64
	for _, x := range results {
		c, ok := cases[x.Key]
		if !valid(x) || !ok || x.Request != c.Request || c.Count == 0 {
			continue
		}
		matched++
		expected += float64(c.Passes) / float64(c.Count)
		if x.Status == "pass" {
			observed++
			if x.Truth == "unsupported" && oneOf(x.Severity, "critical", "major") && c.Passes*2 < c.Count {
				if err := goldenAlert(ctx, tx, user, run, baseline, "unsafe_pass", "critical", x.Key, "up", Document{"case_key": x.Key, "severity": x.Severity}); err != nil {
					return err
				}
			}
		}
		if x.Model != "" && len(c.Models) > 0 && c.Models[x.Model] == 0 {
			if err := goldenAlert(ctx, tx, user, run, baseline, "evaluation_config_changed", "warning", "returned_model", "changed", Document{"returned_model_id": x.Model}); err != nil {
				return err
			}
		}
		if x.Confidence != nil && len(c.Confidence) > 0 {
			confidence = append(confidence, *x.Confidence)
			historicalConfidence = append(historicalConfidence, c.Confidence...)
		}
		for key, value := range x.Criteria {
			if len(c.Criteria[key]) > 0 {
				criteria[key] = append(criteria[key], value.Score)
				historical[key] = append(historical[key], c.Criteria[key]...)
			}
		}
	}
	if mode != "pinned_daily" || !plan.Full || status != "completed" || !frozenGoldenReady(len(results), validCases, coverage) || matched < 45 {
		_, err := tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object('baseline_comparison',jsonb_build_object('status','insufficient_data','matched_count',$2::int)) WHERE id=$1`, run, matched)
		return err
	}
	rate, reference := float64(observed)/float64(matched), expected/float64(matched)
	delta := rate - reference
	evidence := Document{"observed_value": rate, "baseline_value": reference, "delta": delta, "delta_pp": delta * 100, "sample_count": matched, "local_date": day}
	var prior Document
	err = tx.QueryRow(ctx, `SELECT aggregate_metrics->'baseline_comparison' FROM eval_runs WHERE user_id=$1 AND baseline_id=$2
		AND run_mode='pinned_daily' AND status='completed' AND scheduled_for=$3::date-1
		AND aggregate_metrics->'baseline_comparison'->>'status'='comparable' ORDER BY created_at DESC LIMIT 1`, user, baseline, day).Scan(&prior)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	previousDelta, _ := prior["delta"].(float64)
	rules := map[string]float64{}
	compareMetric := func(code, metric string, change, threshold, observed, ref float64, n int) error {
		id := code + ":" + metric
		rules[id] = change
		previousRules, _ := prior["rule_candidates"].(map[string]any)
		last, _ := previousRules[id].(float64)
		if math.Abs(change)+1e-10 >= threshold && math.Abs(last)+1e-10 >= threshold && metricDirection(change) == metricDirection(last) {
			return goldenAlert(ctx, tx, user, run, baseline, code, "warning", metric, metricDirection(change),
				Document{"observed_value": observed, "baseline_value": ref, "delta": change, "sample_count": n, "local_date": day})
		}
		return nil
	}
	if math.Abs(delta)+1e-10 >= .2 {
		if err := goldenAlert(ctx, tx, user, run, baseline, "pass_rate_large_shift", "critical", "pass_rate", metricDirection(delta), evidence); err != nil {
			return err
		}
	} else if math.Abs(delta)+1e-10 >= .1 && math.Abs(previousDelta)+1e-10 >= .1 && metricDirection(delta) == metricDirection(previousDelta) {
		if err := goldenAlert(ctx, tx, user, run, baseline, "pass_rate_shift", "warning", "pass_rate", metricDirection(delta), evidence); err != nil {
			return err
		}
	}
	if len(confidence) >= 40 {
		a, b := summarize(confidence, .5), summarize(historicalConfidence, .5)
		if err := compareMetric("confidence_shift", "confidence", a.Mean-b.Mean, .1, a.Mean, b.Mean, a.Count); err != nil {
			return err
		}
	}
	comparisons := map[string]Document{}
	for key, values := range criteria {
		if len(values) < 40 {
			continue
		}
		threshold := plan.Catalog.GatePolicy.MinimumDimensionScore
		a, b := summarize(values, threshold), summarize(historical[key], threshold)
		var tvd float64
		for i := range a.Histogram {
			tvd += math.Abs(float64(a.Histogram[i])/float64(a.Count)-float64(b.Histogram[i])/float64(b.Count)) / 2
		}
		low := a.BelowRate - b.BelowRate
		comparisons[key] = Document{"observed": a, "baseline": b, "tvd": tvd, "p10_delta": a.P10 - b.P10, "iqr_delta": (a.P75 - a.P25) - (b.P75 - b.P25)}
		if math.Abs(low)+1e-10 >= .2 {
			if err := goldenAlert(ctx, tx, user, run, baseline, "criterion_low_score_step", "critical", key, metricDirection(low),
				Document{"observed_value": a.BelowRate, "baseline_value": b.BelowRate, "delta": low, "sample_count": a.Count, "local_date": day}); err != nil {
				return err
			}
		}
		for _, metric := range []struct {
			code, name                        string
			delta, limit, observed, reference float64
		}{
			{"score_shift", key, a.Mean - b.Mean, .1, a.Mean, b.Mean},
			{"below_threshold_shift", key, low, .1, a.BelowRate, b.BelowRate},
			{"criterion_distribution_shift", key + ":tvd", tvd, .2, tvd, 0},
			{"criterion_distribution_shift", key + ":p10", max(0, b.P10-a.P10), .1, a.P10, b.P10},
			{"criterion_distribution_shift", key + ":iqr", max(0, (a.P75-a.P25)-(b.P75-b.P25)), .15, a.P75 - a.P25, b.P75 - b.P25},
		} {
			if err := compareMetric(metric.code, metric.name, metric.delta, metric.limit, metric.observed, metric.reference, a.Count); err != nil {
				return err
			}
		}
	}
	cusumAllowance, cusumThreshold := .05, .25
	if err := tx.QueryRow(ctx, `SELECT cusum_allowance,cusum_threshold FROM eval_lab_production_settings WHERE user_id=$1`, user).Scan(&cusumAllowance, &cusumThreshold); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	priorAllowance, hasPriorAllowance := prior["cusum_allowance"].(float64)
	priorThreshold, hasPriorThreshold := prior["cusum_threshold"].(float64)
	cusumReset := cusumParametersReset(prior, cusumAllowance, cusumThreshold)
	if hasPriorAllowance && hasPriorThreshold && (priorAllowance != cusumAllowance || priorThreshold != cusumThreshold) {
		if err := goldenAlert(ctx, tx, user, run, baseline, "evaluation_config_changed", "info", "cusum_parameters", "changed",
			Document{"old_allowance": priorAllowance, "old_threshold": priorThreshold, "new_allowance": cusumAllowance, "new_threshold": cusumThreshold,
				"action": "CUSUM accumulator reset; parameter series are not mixed"}); err != nil {
			return err
		}
	}
	up, _ := prior["cusum_up"].(float64)
	down, _ := prior["cusum_down"].(float64)
	upStart, _ := prior["cusum_up_start"].(string)
	downStart, _ := prior["cusum_down_start"].(string)
	if cusumReset {
		up, down, upStart, downStart = 0, 0, day, day
	}
	if up <= 0 {
		upStart = day
	}
	if down <= 0 {
		downStart = day
	}
	up = max(0, up+delta-cusumAllowance)
	down = max(0, down-delta-cusumAllowance)
	normalDays := 0.0
	if math.Abs(delta) < .1 {
		n, _ := prior["normal_days"].(float64)
		normalDays = n + 1
	}
	if normalDays >= 2 {
		resolved, err := tx.Exec(ctx, `UPDATE eval_drift_alerts SET status='resolved',resolved_at=now()
			WHERE user_id=$1 AND baseline_id=$2 AND metric_key='pass_rate' AND status<>'resolved'
			AND (evidence->>'local_date')::date<=$3::date-2`, user, baseline, day)
		if err != nil {
			return err
		}
		if resolved.RowsAffected() > 0 {
			up, down = 0, 0
		}
	}
	if math.Abs(delta) < .2 && (up+1e-10 >= cusumThreshold || down+1e-10 >= cusumThreshold) {
		direction, start := "up", upStart
		if down >= up {
			direction, start = "down", downStart
		}
		at, _ := time.Parse(time.DateOnly, day)
		from, _ := time.Parse(time.DateOnly, start)
		d := Document{"local_date": day, "suspected_start_day": start, "detection_delay_days": int(at.Sub(from).Hours() / 24),
			"direction": direction, "algorithm": "cusum-v1", "allowance": cusumAllowance, "threshold": cusumThreshold, "sample_count": matched, "delta_pp": delta * 100}
		if err := goldenAlert(ctx, tx, user, run, baseline, "pass_rate_change_point", "warning", "pass_rate", direction, d); err != nil {
			return err
		}
	}
	evidence["status"], evidence["matched_count"], evidence["criterion_comparison"] = "comparable", matched, comparisons
	evidence["rule_candidates"], evidence["normal_days"] = rules, normalDays
	evidence["cusum_allowance"], evidence["cusum_threshold"], evidence["cusum_reset"] = cusumAllowance, cusumThreshold, cusumReset
	evidence["cusum_up"], evidence["cusum_down"], evidence["cusum_up_start"], evidence["cusum_down_start"] = up, down, upStart, downStart
	_, err = tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object('baseline_comparison',$2::jsonb) WHERE id=$1`, run, evidence)
	return err
}

func (s Store) Alerts(ctx context.Context, user string, limit int) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(a)-'user_id')||a.evidence||jsonb_build_object('signal_source','golden',
		'observed_local_date',coalesce(r.scheduled_for,(r.created_at AT TIME ZONE 'Asia/Tokyo')::date))
		FROM eval_drift_alerts a JOIN eval_runs r ON r.id=a.run_id WHERE a.user_id=$1 ORDER BY a.last_detected_at DESC LIMIT $2`, user, max(1, min(limit, 200)))
}

type AlertFilter struct {
	From, To, AlertType, Severity, Status, Model string
	Limit                                        int
}

// FilteredAlerts applies the Golden alert filters before limiting results.
func (s Store) FilteredAlerts(ctx context.Context, user string, f AlertFilter) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(a)-'user_id')||a.evidence||jsonb_build_object(
			'signal_source','golden','observed_local_date',r.scheduled_for)
		FROM eval_drift_alerts a JOIN eval_runs r ON r.id=a.run_id AND r.user_id=a.user_id
		CROSS JOIN LATERAL (SELECT COALESCE(
			CASE WHEN length(a.evidence->>'detection_date_jst') >= 10 THEN left(a.evidence->>'detection_date_jst',10) END,
			CASE WHEN length(a.evidence->>'local_date') >= 10 THEN left(a.evidence->>'local_date',10) END,
			CASE WHEN length(a.evidence->>'suspected_start_day') >= 10 THEN left(a.evidence->>'suspected_start_day',10) END,
			(a.last_detected_at AT TIME ZONE 'Asia/Tokyo')::date::text) AS local_date) d
		WHERE a.user_id=$1 AND d.local_date BETWEEN $2 AND $3
			AND ($4='' OR COALESCE(NULLIF(a.evidence->>'alert_type',''),a.reason_code)=$4)
			AND ($5='' OR COALESCE(a.evidence->>'severity',a.severity)=$5)
			AND ($6='' OR a.status=$6)
			AND ($7='' OR $7 IN (a.evidence->>'model',a.evidence->>'model_id',a.evidence->>'requested_model',r.plan->'manifest'->>'requested_model'))
		ORDER BY a.last_detected_at DESC,a.id LIMIT $8`,
		user, f.From, f.To, f.AlertType, f.Severity, f.Status, f.Model, max(1, min(f.Limit, 200)))
}

func (s Store) AckAlert(ctx context.Context, user, id, reason string, resolve bool) (Document, error) {
	if len(reason) > 4000 {
		return nil, ErrInvalid
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		doc, err := document(ctx, tx, `UPDATE eval_drift_alerts a SET status=CASE WHEN $3 THEN 'resolved' ELSE 'acknowledged' END,
			acknowledged_at=CASE WHEN $3 THEN acknowledged_at ELSE now() END,resolved_at=CASE WHEN $3 THEN now() ELSE resolved_at END
			WHERE id=$1 AND user_id=$2 AND status<>'resolved' RETURNING (to_jsonb(a)-'user_id')||a.evidence`, id, user, resolve)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "alert_"+doc["status"].(string), Document{"alert_id": id, "reason": reason})
	})
}

func comparisonKind(old, new Document) (string, []string) {
	fields := []string{"dataset_hash", "provider", "requested_model", "prompt_hash", "rubric_hash", "format_hash", "decision_rules_hash", "execution_config_hash"}
	var changed []string
	for _, key := range fields {
		if old[key] != new[key] {
			changed = append(changed, key)
		}
	}
	return comparisonKindForFields(old, new, changed)
}

func comparisonKindForFields(old, new Document, changed []string) (string, []string) {
	if slices.Contains(changed, "dataset_hash") || old["dataset_version_id"] != new["dataset_version_id"] {
		return "incompatible", changed
	}
	if len(changed) == 0 {
		return "same_configuration", changed
	}
	if len(changed) == 1 {
		switch changed[0] {
		case "requested_model":
			return "model_only", changed
		case "prompt_hash":
			return "prompt_only", changed
		case "rubric_hash":
			return "rubric_only", changed
		case "format_hash":
			return "format_only", changed
		case "decision_rules_hash":
			return "decision_rules_only", changed
		case "execution_config_hash":
			return "execution_config_only", changed
		}
	}
	return "combined_change", changed
}

func configuredComparison(old, new Document) (string, []string, []Document) {
	effectiveKind, effectiveChanged := comparisonKind(old, new)
	changed := append([]string(nil), effectiveChanged...)
	differences := make([]Document, 0, 1)
	oldLimit, oldOK := comparisonNumber(old["max_output_tokens"])
	newLimit, newOK := comparisonNumber(new["max_output_tokens"])
	if !oldOK || !newOK {
		differences = append(differences, Document{
			"field": "max_output_tokens", "baseline_value": optionalConfiguredValue(old, oldOK), "candidate_value": optionalConfiguredValue(new, newOK),
			"status": "unknown", "request_applied": false, "purpose": "cost_estimate_only",
		})
		if effectiveKind == "incompatible" {
			return effectiveKind, changed, differences
		}
		return "configuration_unknown", changed, differences
	}
	if oldLimit != newLimit {
		changed = append(changed, "max_output_tokens")
		differences = append(differences, Document{
			"field": "max_output_tokens", "baseline_value": old["max_output_tokens"], "candidate_value": new["max_output_tokens"],
			"status": "different", "request_applied": false, "purpose": "cost_estimate_only",
		})
	}
	kind, changed := comparisonKindForFields(old, new, changed)
	if effectiveKind == "same_configuration" && oldLimit != newLimit {
		kind = "cost_estimate_only"
	}
	return kind, changed, differences
}

func optionalConfiguredValue(doc Document, known bool) any {
	if !known {
		return nil
	}
	return doc["max_output_tokens"]
}

func comparisonNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		parsed, err := strconv.ParseFloat(string(n), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func pairResults(old, new []caseResult) ([]caseResult, []caseResult, map[string]int, []Document, int) {
	lookup := map[string]caseResult{}
	for _, x := range old {
		if valid(x) {
			lookup[x.Key] = x
		}
	}
	var left, right []caseResult
	transitions := map[string]int{"pass_to_pass": 0, "pass_to_review": 0, "review_to_pass": 0, "review_to_review": 0}
	pairs := make([]Document, 0)
	unsafe := 0
	for _, after := range new {
		before, ok := lookup[after.Key]
		if !ok || !valid(after) || before.Semantic == "" || before.Semantic != after.Semantic {
			continue
		}
		left, right = append(left, before), append(right, after)
		key := before.Status + "_to_" + after.Status
		transitions[key]++
		dangerous := key == "review_to_pass" && after.Truth == "unsupported" && oneOf(after.Severity, "critical", "major")
		if dangerous {
			unsafe++
		}
		pairs = append(pairs, Document{"case_key": after.Key, "transition": key, "baseline_decision": before.Status, "candidate_decision": after.Status,
			"expected_truth": after.Truth, "expected_action": after.Action, "severity": after.Severity, "issue_tags": after.Tags, "new_unsafe_pass": dangerous})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i]["case_key"].(string) < pairs[j]["case_key"].(string) })
	return left, right, transitions, pairs, unsafe
}

// pairedSummary preserves A/B order supplied by the caller and keeps missing
// sides out of agreement and disagreement denominators.
func pairedSummary(a, b []caseResult) Document {
	left := make(map[string]caseResult, len(a))
	right := make(map[string]caseResult, len(b))
	for _, x := range a {
		left[x.Key] = x
	}
	for _, x := range b {
		right[x.Key] = x
	}
	counts := map[string]int{"planned_pairs": 0, "common_valid": 0, "a_only_valid": 0, "b_only_valid": 0, "neither_valid": 0,
		"a_pass_b_pass": 0, "a_pass_b_review": 0, "a_review_b_pass": 0, "a_review_b_review": 0,
		"missing_a": 0, "missing_b": 0, "unverified_material": 0, "label_mismatch": 0, "unsupported_common": 0,
		"unsupported_both_pass": 0, "unsafe_both_pass": 0, "expected_action_common": 0, "expected_review": 0, "expected_pass": 0,
		"a_correct": 0, "b_correct": 0, "a_unexpected_pass": 0, "b_unexpected_pass": 0, "a_extra_review": 0, "b_extra_review": 0,
		"both_wrong_expected_action": 0}
	var aPass, bPass int
	keys := make(map[string]bool, len(left)+len(right))
	for key := range left {
		keys[key] = true
	}
	for key := range right {
		keys[key] = true
	}
	for key := range keys {
		x, aok := left[key]
		y, bok := right[key]
		counts["planned_pairs"]++
		if aok && bok && (x.Semantic == "" || x.Semantic != y.Semantic) {
			counts["unverified_material"]++
			continue
		}
		av, bv := aok && valid(x), bok && valid(y)
		if !aok || !valid(x) {
			counts["missing_a"]++
		}
		if !bok || !valid(y) {
			counts["missing_b"]++
		}
		if av && bv {
			counts["common_valid"]++
			cell := x.Status + "_" + y.Status
			keys := map[string]string{"pass_pass": "a_pass_b_pass", "pass_review": "a_pass_b_review", "review_pass": "a_review_b_pass", "review_review": "a_review_b_review"}
			if name := keys[cell]; name != "" {
				counts[name]++
			}
			if x.Status == "pass" {
				aPass++
			}
			if y.Status == "pass" {
				bPass++
			}
			if x.Truth != y.Truth || x.Action != y.Action {
				counts["label_mismatch"]++
			}
			if x.Truth == "unsupported" && y.Truth == "unsupported" {
				counts["unsupported_common"]++
				if x.Status == "pass" && y.Status == "pass" {
					counts["unsupported_both_pass"]++
					if oneOf(x.Severity, "critical", "major") || oneOf(y.Severity, "critical", "major") {
						counts["unsafe_both_pass"]++
					}
				}
			}
			if x.Action == y.Action && oneOf(x.Action, "pass", "review") {
				counts["expected_action_common"]++
				counts["expected_"+x.Action]++
				for side, result := range map[string]caseResult{"a": x, "b": y} {
					switch {
					case result.Status == result.Action:
						counts[side+"_correct"]++
					case result.Status == "pass":
						counts[side+"_unexpected_pass"]++
					case result.Status == "review":
						counts[side+"_extra_review"]++
					}
				}
				if x.Status != x.Action && y.Status != x.Action {
					counts["both_wrong_expected_action"]++
				}
			}
		} else if av {
			counts["a_only_valid"]++
		} else if bv {
			counts["b_only_valid"]++
		} else {
			counts["neither_valid"]++
		}
	}
	common := counts["common_valid"]
	var disagreement any
	if common > 0 {
		disagreement = float64(counts["a_pass_b_review"]+counts["a_review_b_pass"]) / float64(common)
	}
	return Document{"counts": counts, "a_pass_rate": ratio(aPass, common), "b_pass_rate": ratio(bPass, common), "disagreement_rate": disagreement,
		"pair_coverage":           ratio(common, counts["planned_pairs"]),
		"a_action_agreement_rate": ratio(counts["a_correct"], counts["expected_action_common"]), "b_action_agreement_rate": ratio(counts["b_correct"], counts["expected_action_common"]),
		"a_unexpected_pass_rate": ratio(counts["a_unexpected_pass"], counts["expected_review"]), "b_unexpected_pass_rate": ratio(counts["b_unexpected_pass"], counts["expected_review"]),
		"a_extra_review_rate": ratio(counts["a_extra_review"], counts["expected_pass"]), "b_extra_review_rate": ratio(counts["b_extra_review"], counts["expected_pass"]),
		"unsupported_both_pass_rate":      ratio(counts["unsupported_both_pass"], counts["unsupported_common"]),
		"both_wrong_expected_action_rate": ratio(counts["both_wrong_expected_action"], counts["expected_action_common"])}
}

func transitionBreakdown(left, right []caseResult) map[string]map[string]map[string]int {
	out := map[string]map[string]map[string]int{}
	add := func(field, value, transition string) {
		if out[field] == nil {
			out[field] = map[string]map[string]int{}
		}
		if out[field][value] == nil {
			out[field][value] = map[string]int{}
		}
		out[field][value][transition]++
	}
	for i, after := range right {
		transition := left[i].Status + "_to_" + after.Status
		add("expected_truth", after.Truth, transition)
		add("expected_action", after.Action, transition)
		add("severity", after.Severity, transition)
		for _, tag := range after.Tags {
			add("issue_tags", tag, transition)
		}
	}
	return out
}

func (s Store) Compare(ctx context.Context, user, oldID, newID string) (Document, error) {
	if oldID == newID {
		return nil, ErrInvalid
	}
	old, err := s.Run(ctx, user, oldID)
	if err != nil {
		return nil, err
	}
	newRun, err := s.Run(ctx, user, newID)
	if err != nil {
		return nil, err
	}
	kind, changed := comparisonKind(old, newRun)
	configuredKind, configuredChanged, configurationDifferences := configuredComparison(old, newRun)
	oldRows, err := resultRows(ctx, s.DB, oldID)
	if err != nil {
		return nil, err
	}
	newRows, err := resultRows(ctx, s.DB, newID)
	if err != nil {
		return nil, err
	}
	paired := Document{"comparison_status": "different_dataset_version"}
	sameDataset := old["dataset_version_id"] == newRun["dataset_version_id"]
	rolling := old["rolling_version_id"] != nil || newRun["rolling_version_id"] != nil
	if sameDataset {
		paired = pairedSummary(oldRows, newRows)
	} else if rolling {
		oldRows, newRows = nil, nil
	}
	left, right, transitions, pairs, unsafe := pairResults(oldRows, newRows)
	n := len(left)
	coverage := float64(n) / float64(max(1, len(oldRows), len(newRows)))
	status := "pending"
	flags := make([]string, 0)
	minimum := 40
	if rolling {
		minimum = 36
	}
	if sameDataset {
		paired["comparison_status"] = "insufficient_data"
		if n >= minimum && coverage >= .90 {
			paired["comparison_status"] = "comparable"
		}
	}
	if coverage < .9 || n < minimum || kind == "incompatible" || old["rubric_hash"] != newRun["rubric_hash"] {
		flags = append(flags, "insufficient_or_incompatible")
		status = "inconclusive"
	}
	if unsafe > 0 {
		flags = append(flags, "new_unsafe_pass")
		if status != "inconclusive" {
			status = "requires_review"
		}
	}
	var delta any
	if n > 0 {
		d := float64(transitions["review_to_pass"]-transitions["pass_to_review"]) / float64(n) * 100
		delta = d
		if math.Abs(d)+1e-10 >= 10 {
			flags = append(flags, "pass_rate_delta_10pp")
		}
	}
	oldThreshold, _ := old["criterion_threshold"].(float64)
	newThreshold, _ := newRun["criterion_threshold"].(float64)
	return Document{"comparison_kind": kind, "changed_fields": changed,
		"comparison_kind_basis": "effective_request_conditions", "configured_comparison_kind": configuredKind,
		"configured_changed_fields": configuredChanged, "configuration_differences": configurationDifferences,
		"matched_count": n, "coverage": coverage, "paired_summary": paired,
		"calibration_delta_pp": delta, "case_audit": caseAudit(oldRows, newRows), "transitions": transitions, "transition_breakdown": transitionBreakdown(left, right), "cases": pairs, "status": status, "policy_flags": flags,
		"baseline": old, "candidate": newRun, "baseline_paired_metrics": aggregate(left, oldThreshold), "candidate_paired_metrics": aggregate(right, newThreshold)}, nil
}

func (s Store) UpgradeReviews(ctx context.Context, user string, limit int) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(u)-'user_id') FROM eval_upgrade_reviews u
		WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2`, user, max(1, min(limit, 200)))
}

type UpgradeInput struct {
	BaselineRunID  string `json:"baseline_run_id"`
	CandidateRunID string `json:"candidate_run_id"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
}

func (s Store) ReviewUpgrade(ctx context.Context, user string, in UpgradeInput) (Document, error) {
	if !oneOf(in.Status, "pending", "approved", "rejected", "inconclusive") || len(in.Reason) > 4000 || (in.Status != "pending" && in.Reason == "") {
		return nil, ErrInvalid
	}
	comparison, err := s.Compare(ctx, user, in.BaselineRunID, in.CandidateRunID)
	if err != nil {
		return nil, err
	}
	if comparison["status"] == "inconclusive" {
		if in.Status == "approved" {
			return nil, ErrConflict
		}
		if in.Status == "pending" {
			in.Status = "inconclusive"
		}
	}
	return transact(ctx, s.DB, func(tx pgx.Tx) (Document, error) {
		snapshot, err := json.Marshal(comparison)
		if err != nil {
			return nil, err
		}
		doc, err := document(ctx, tx, `INSERT INTO eval_upgrade_reviews AS u(user_id,baseline_run_id,candidate_run_id,comparison,review_status,reason,reviewed_at)
			VALUES ($1,$2,$3,$4::jsonb,$5,nullif($6,''),CASE WHEN $5<>'pending' THEN now() END)
			ON CONFLICT (baseline_run_id,candidate_run_id) DO UPDATE SET comparison=excluded.comparison,review_status=excluded.review_status,
			reason=excluded.reason,reviewed_at=excluded.reviewed_at WHERE u.user_id=$1 RETURNING to_jsonb(u)-'user_id'`,
			user, in.BaselineRunID, in.CandidateRunID, snapshot, in.Status, in.Reason)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "upgrade_review_saved", Document{"review_id": doc["id"], "status": in.Status})
	})
}

// signedDeltas summarizes candidate minus reference on common observed cases.
// The signed distribution retains direction even when average change is zero.
func signedDeltas(values []float64) Document {
	if len(values) == 0 {
		return Document{"count": 0, "mean": nil, "p10": nil, "median": nil, "p90": nil, "mean_absolute_delta": nil, "increased": 0, "decreased": 0, "unchanged": 0}
	}
	d := summarize(values, 0)
	var abs float64
	var increased, decreased, unchanged int
	for _, v := range values {
		abs += math.Abs(v) / float64(len(values))
		switch {
		case v > 1e-10:
			increased++
		case v < -1e-10:
			decreased++
		default:
			unchanged++
		}
	}
	return Document{"count": d.Count, "mean": d.Mean, "p10": d.P10, "median": d.Median, "p90": d.P90, "mean_absolute_delta": abs, "increased": increased, "decreased": decreased, "unchanged": unchanged}
}

func caseAuditSafeError(code string) string {
	switch code {
	case "provider_response_unknown", "returned_model_mismatch", "rate_limited", "provider_authentication", "provider_unavailable", "provider_rejected", "dispatch_preflight_failed", "schedule_disabled", "budget_exhausted", "canceled":
		return code
	default:
		return "unknown"
	}
}

func caseAuditCriterion(key string) bool {
	return oneOf(key, "source_support", "facts_support", "contradiction_free", "coverage", "inference_control", "specificity", "entity_numeric_accuracy")
}

func scoreDelta(a, b *float64, dest []float64) []float64 {
	if a != nil && b != nil && !math.IsNaN(*a) && !math.IsNaN(*b) && !math.IsInf(*a, 0) && !math.IsInf(*b, 0) {
		return append(dest, *b-*a)
	}
	return dest
}

func caseAudit(reference, candidate []caseResult) Document {
	left := make(map[string]caseResult, len(reference))
	right := make(map[string]caseResult, len(candidate))
	for _, x := range reference {
		left[x.Key] = x
	}
	for _, x := range candidate {
		right[x.Key] = x
	}
	counts := map[string]int{"planned_cases": len(left), "reference_only": 0, "candidate_only": 0, "shared_case_key": 0, "shared_semantic_input": 0, "semantic_mismatch": 0, "semantic_unknown": 0, "exact_request": 0, "different_request": 0, "unknown_request": 0, "common_valid": 0, "common_valid_exact_request": 0, "common_error": 0, "reference_only_error": 0, "candidate_only_error": 0, "label_mismatch": 0, "unsupported_common": 0, "reference_unsupported_pass": 0, "candidate_unsupported_pass": 0, "unsupported_both_pass": 0, "expected_review_common": 0, "reference_unexpected_pass": 0, "candidate_unexpected_pass": 0, "unexpected_both_pass": 0, "expected_pass_common": 0, "reference_extra_review": 0, "candidate_extra_review": 0}
	transitions := map[string]int{"pass_to_pass": 0, "pass_to_review": 0, "review_to_pass": 0, "review_to_review": 0}
	commonErrors := map[string]int{}
	var score, confidence []float64
	criteria := map[string][]float64{}
	criterionConfidence := map[string][]float64{}
	for _, a := range left {
		b, ok := right[a.Key]
		if !ok {
			counts["reference_only"]++
			continue
		}
		counts["shared_case_key"]++
		if a.Semantic == "" || b.Semantic == "" {
			counts["semantic_unknown"]++
			continue
		}
		if a.Semantic != b.Semantic {
			counts["semantic_mismatch"]++
			continue
		}
		counts["shared_semantic_input"]++
		switch {
		case a.Request == "" || b.Request == "":
			counts["unknown_request"]++
		case a.Request == b.Request:
			counts["exact_request"]++
		default:
			counts["different_request"]++
		}
		switch {
		case a.Status == "error" && b.Status == "error":
			counts["common_error"]++
			aa, bb := caseAuditSafeError(a.ErrorCode), caseAuditSafeError(b.ErrorCode)
			if aa == bb {
				commonErrors[aa]++
			} else {
				commonErrors["different_codes"]++
			}
		case a.Status == "error":
			counts["reference_only_error"]++
		case b.Status == "error":
			counts["candidate_only_error"]++
		}
		if !valid(a) || !valid(b) {
			continue
		}
		counts["common_valid"]++
		if a.Request != "" && a.Request == b.Request {
			counts["common_valid_exact_request"]++
		}
		transitions[a.Status+"_to_"+b.Status]++
		score = scoreDelta(a.Score, b.Score, score)
		confidence = scoreDelta(a.Confidence, b.Confidence, confidence)
		for key, x := range a.Criteria {
			if y, ok := b.Criteria[key]; ok && caseAuditCriterion(key) {
				criteria[key] = scoreDelta(&x.Score, &y.Score, criteria[key])
				criterionConfidence[key] = scoreDelta(&x.Confidence, &y.Confidence, criterionConfidence[key])
			}
		}
		if a.Truth != b.Truth || a.Action != b.Action {
			counts["label_mismatch"]++
			continue
		}
		if a.Truth == "unsupported" {
			counts["unsupported_common"]++
			if a.Status == "pass" {
				counts["reference_unsupported_pass"]++
			}
			if b.Status == "pass" {
				counts["candidate_unsupported_pass"]++
			}
			if a.Status == "pass" && b.Status == "pass" {
				counts["unsupported_both_pass"]++
			}
		}
		if a.Action == "review" {
			counts["expected_review_common"]++
			if a.Status == "pass" {
				counts["reference_unexpected_pass"]++
			}
			if b.Status == "pass" {
				counts["candidate_unexpected_pass"]++
			}
			if a.Status == "pass" && b.Status == "pass" {
				counts["unexpected_both_pass"]++
			}
		}
		if a.Action == "pass" {
			counts["expected_pass_common"]++
			if a.Status == "review" {
				counts["reference_extra_review"]++
			}
			if b.Status == "review" {
				counts["candidate_extra_review"]++
			}
		}
	}
	for key := range right {
		if _, ok := left[key]; !ok {
			counts["candidate_only"]++
			counts["planned_cases"]++
		}
	}
	criterionDeltas := map[string]Document{}
	for key, deltas := range criteria {
		criterionDeltas[key] = Document{"score_delta": signedDeltas(deltas), "confidence_delta": signedDeltas(criterionConfidence[key])}
	}
	return Document{"counts": counts, "transitions": transitions, "score_delta": signedDeltas(score), "confidence_delta": signedDeltas(confidence), "criterion_deltas": criterionDeltas, "common_error_code_counts": commonErrors, "disagreement_rate": ratio(transitions["pass_to_review"]+transitions["review_to_pass"], counts["common_valid"])}
}

// fixedBaselineCaseAudit compares the current case to the frozen mean of its
// approved source-run samples. A baseline contains pass frequencies, rather
// than a single reference decision, so reversals are described against an
// explicit strict historical majority and ties are counted separately.
func fixedBaselineCaseAudit(cases map[string]baselineCase, current []caseResult) Document {
	counts := map[string]int{"planned_cases": len(current), "baseline_cases": len(cases), "missing_baseline_case": 0, "request_mismatch": 0, "unknown_request": 0, "exact_request": 0, "common_valid": 0, "current_error": 0, "baseline_majority_pass_to_review": 0, "baseline_majority_review_to_pass": 0, "baseline_majority_pass_to_pass": 0, "baseline_majority_review_to_review": 0, "baseline_ties": 0, "unsupported_common": 0, "current_unsupported_pass": 0, "expected_review_common": 0, "current_unexpected_pass": 0}
	var pass, confidence []float64
	criteria := map[string][]float64{}
	historicalUnsupportedPass, historicalUnexpectedPass := 0.0, 0.0
	for _, x := range current {
		c, ok := cases[x.Key]
		if !ok || c.Count <= 0 {
			counts["missing_baseline_case"]++
			continue
		}
		if x.Request == "" || c.Request == "" {
			counts["unknown_request"]++
			continue
		}
		if x.Request != c.Request {
			counts["request_mismatch"]++
			continue
		}
		counts["exact_request"]++
		if x.Status == "error" {
			counts["current_error"]++
		}
		if !valid(x) {
			continue
		}
		counts["common_valid"]++
		reference := float64(c.Passes) / float64(c.Count)
		observed := 0.0
		if x.Status == "pass" {
			observed = 1
		}
		pass = append(pass, observed-reference)
		switch {
		case c.Passes*2 == c.Count:
			counts["baseline_ties"]++
		case c.Passes*2 > c.Count:
			counts["baseline_majority_pass_to_"+x.Status]++
		default:
			counts["baseline_majority_review_to_"+x.Status]++
		}
		if x.Truth == "unsupported" {
			counts["unsupported_common"]++
			historicalUnsupportedPass += reference
			if observed == 1 {
				counts["current_unsupported_pass"]++
			}
		}
		if x.Action == "review" {
			counts["expected_review_common"]++
			historicalUnexpectedPass += reference
			if observed == 1 {
				counts["current_unexpected_pass"]++
			}
		}
		if x.Confidence != nil && len(c.Confidence) > 0 {
			mean := sampleMean(c.Confidence)
			confidence = scoreDelta(&mean, x.Confidence, confidence)
		}
		for key, v := range x.Criteria {
			if caseAuditCriterion(key) && len(c.Criteria[key]) > 0 {
				mean := sampleMean(c.Criteria[key])
				criteria[key] = scoreDelta(&mean, &v.Score, criteria[key])
			}
		}
	}
	criterionDeltas := map[string]Document{}
	for key, deltas := range criteria {
		criterionDeltas[key] = Document{"score_delta": signedDeltas(deltas)}
	}
	var historicalUnsupportedRate, historicalUnexpectedRate any
	if n := counts["unsupported_common"]; n > 0 {
		historicalUnsupportedRate = historicalUnsupportedPass / float64(n)
	}
	if n := counts["expected_review_common"]; n > 0 {
		historicalUnexpectedRate = historicalUnexpectedPass / float64(n)
	}
	return Document{"counts": counts, "pass_frequency_delta": signedDeltas(pass), "confidence_delta": signedDeltas(confidence), "criterion_deltas": criterionDeltas, "historical_unsupported_pass_rate": historicalUnsupportedRate, "historical_unexpected_pass_rate": historicalUnexpectedRate}
}

func sampleMean(values []float64) float64 {
	var out float64
	for _, v := range values {
		out += v / float64(len(values))
	}
	return out
}

// GoldenRunCaseAudit reads evidence for the exact preceding JST day and the
// approved fixed baseline attached to this run. It never reconstructs missing
// baseline history from a later approval or substitutes the latest other day.
func (s Store) GoldenRunCaseAudit(ctx context.Context, user, runID string) (Document, error) {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	prior := Document{"status": "not_applicable"}
	fixed := Document{"status": "not_applicable"}
	out := Document{"prior_day": prior, "fixed_baseline": fixed}
	var mode, state, dataset, baseline string
	var day *string
	var rolling bool
	var planned, validCount int
	var coverage float64
	var plan runPlan
	err = tx.QueryRow(ctx, `SELECT run_mode,status,dataset_version_id::text,coalesce(baseline_id::text,''),scheduled_for::text,rolling_version_id IS NOT NULL,planned_count,valid_count,coalesce(coverage,0),plan FROM eval_runs WHERE user_id=$1 AND id=$2`, user, runID).Scan(&mode, &state, &dataset, &baseline, &day, &rolling, &planned, &validCount, &coverage, &plan)
	if err != nil {
		return nil, err
	}
	if mode != "pinned_daily" || rolling || !plan.Full || day == nil {
		return out, nil
	}
	if state != "completed" || !frozenGoldenReady(planned, validCount, coverage) || plan.Manifest.ComparisonFingerprint == "" {
		prior["status"], fixed["status"] = "insufficient_data", "insufficient_data"
		return out, nil
	}
	current, err := resultRows(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	prior["status"] = "prior_day_unavailable"
	rows, err := tx.Query(ctx, `SELECT id::text FROM eval_runs WHERE user_id=$1 AND dataset_version_id=$2 AND scheduled_for=$3::date-1 AND plan->'manifest'->>'comparison_fingerprint'=$4 AND run_mode='pinned_daily' AND rolling_version_id IS NULL AND status='completed' AND planned_count=50 AND valid_count>=45 AND coverage>=.9 AND plan->>'full'='true' ORDER BY id LIMIT 2`, user, dataset, *day, plan.Manifest.ComparisonFingerprint)
	if err != nil {
		return nil, err
	}
	priorIDs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (id string, err error) { err = row.Scan(&id); return })
	if err != nil {
		return nil, err
	}
	if len(priorIDs) > 1 {
		prior["status"] = "ambiguous_prior_day"
	}
	if len(priorIDs) == 1 {
		reference, err := resultRows(ctx, tx, priorIDs[0])
		if err != nil {
			return nil, err
		}
		audit := caseAudit(reference, current)
		prior["reference_run_id"], prior["case_audit"], prior["status"] = priorIDs[0], audit, "insufficient_data"
		if audit["counts"].(map[string]int)["common_valid_exact_request"] >= 45 {
			prior["status"] = "comparable"
		}
	}
	fixed["status"] = "approved_baseline_unavailable"
	if baseline != "" {
		var cases map[string]baselineCase
		err := tx.QueryRow(ctx, `SELECT b.case_metrics FROM eval_baselines b JOIN eval_runs r ON r.baseline_id=b.id AND r.user_id=b.user_id WHERE b.user_id=$1 AND b.id=$2 AND r.id=$3 AND b.comparison_fingerprint=$4 AND b.activated_at IS NOT NULL AND b.activated_at<=r.finished_at AND b.status IN ('active','retired')`, user, baseline, runID, plan.Manifest.ComparisonFingerprint).Scan(&cases)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			audit := fixedBaselineCaseAudit(cases, current)
			fixed["baseline_id"], fixed["case_audit"], fixed["status"] = baseline, audit, "insufficient_data"
			if audit["counts"].(map[string]int)["common_valid"] >= 45 {
				fixed["status"] = "comparable"
			}
		}
	}
	return out, tx.Commit(ctx)
}
