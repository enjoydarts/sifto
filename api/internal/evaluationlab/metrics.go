package evaluationlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/jackc/pgx/v5"
)

type caseResult struct {
	Key        string
	Request    string
	Semantic   string
	Status     string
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

func resultRows(ctx context.Context, db queryer, run string) ([]caseResult, error) {
	rows, err := db.Query(ctx, `SELECT x.case_key,x.manifest->>'request_hash',x.manifest->>'semantic_input_hash',x.status,
		i.snapshot->>'expected_truth',i.snapshot->>'expected_action',i.snapshot->>'severity',i.snapshot->'issue_tags',
		x.observation->'raw_score',x.observation->'confidence',coalesce(x.observation->'criteria_scores','{}'),
		coalesce(x.observation->>'returned_model_id',''),x.observation->'latency_ms',x.observation->'cost_usd'
		FROM eval_run_results x JOIN eval_dataset_items i ON i.id=x.dataset_item_id WHERE x.run_id=$1 ORDER BY x.case_key`, run)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (caseResult, error) {
		var x caseResult
		err := row.Scan(&x.Key, &x.Request, &x.Semantic, &x.Status, &x.Truth, &x.Action, &x.Severity, &x.Tags,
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
		"latency_ms_summary": responseTime, "priced_valid_count": priced, "cost_per_priced_case_usd": costPerCase, "criterion_distribution": distributions, "returned_models": models}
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
	return evaluateGolden(ctx, tx, run)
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
	return documents(ctx, s.DB, `SELECT (to_jsonb(b)-'user_id'-'case_metrics') || jsonb_build_object('source_run_count',cardinality(source_run_ids),
		'status', CASE WHEN retired_at IS NULL THEN 'active' ELSE 'retired' END)
		FROM eval_baselines b WHERE user_id=$1 ORDER BY activated_at DESC LIMIT 200`, user)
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
			AND (plan->>'full')::boolean AND ($2='' OR plan->'manifest'->>'comparison_fingerprint'=$2)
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
		if _, err = tx.Exec(ctx, `UPDATE eval_baselines SET retired_at=now() WHERE user_id=$1 AND comparison_fingerprint=$2 AND retired_at IS NULL`, user, key); err != nil {
			return nil, err
		}
		doc, err := document(ctx, tx, `INSERT INTO eval_baselines AS b(user_id,comparison_fingerprint,source_run_ids,case_metrics,reason)
			VALUES ($1,$2,$3::text[]::uuid[],$4,$5) RETURNING (to_jsonb(b)-'user_id'-'case_metrics') || '{"status":"active"}'`, user, key, ids, cases, in.Reason)
		if err != nil {
			return nil, err
		}
		return doc, audit(ctx, tx, user, "baseline_activated", Document{"baseline_id": doc["id"], "source_run_ids": ids, "reason": in.Reason})
	})
}

func metricDirection(delta float64) string {
	if delta < 0 {
		return "down"
	}
	return "up"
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
	if err := tx.QueryRow(ctx, `SELECT user_id::text,scheduled_for::text,run_mode,status,plan,coalesce(coverage,0)
		FROM eval_runs WHERE id=$1`, run).Scan(&user, &day, &mode, &status, &plan, &coverage); err != nil {
		return err
	}
	results, err := resultRows(ctx, tx, run)
	if err != nil {
		return err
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
	var baseline string
	var cases map[string]baselineCase
	err = tx.QueryRow(ctx, `SELECT id::text,case_metrics FROM eval_baselines WHERE user_id=$1 AND comparison_fingerprint=$2 AND retired_at IS NULL`,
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
	if mode != "pinned_daily" || status != "completed" || coverage < .9 || matched < 40 {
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
	up, _ := prior["cusum_up"].(float64)
	down, _ := prior["cusum_down"].(float64)
	upStart, _ := prior["cusum_up_start"].(string)
	downStart, _ := prior["cusum_down_start"].(string)
	if up <= 0 {
		upStart = day
	}
	if down <= 0 {
		downStart = day
	}
	up = max(0, up+delta-.05)
	down = max(0, down-delta-.05)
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
	if math.Abs(delta) < .2 && (up+1e-10 >= .25 || down+1e-10 >= .25) {
		direction, start := "up", upStart
		if down >= up {
			direction, start = "down", downStart
		}
		at, _ := time.Parse(time.DateOnly, day)
		from, _ := time.Parse(time.DateOnly, start)
		d := Document{"local_date": day, "suspected_start_day": start, "detection_delay_days": int(at.Sub(from).Hours() / 24),
			"direction": direction, "algorithm": "tabular-cusum-v1", "k": .05, "h": .25, "sample_count": matched, "delta_pp": delta * 100}
		if err := goldenAlert(ctx, tx, user, run, baseline, "pass_rate_change_point", "warning", "pass_rate", direction, d); err != nil {
			return err
		}
	}
	evidence["status"], evidence["matched_count"], evidence["criterion_comparison"] = "comparable", matched, comparisons
	evidence["rule_candidates"], evidence["normal_days"] = rules, normalDays
	evidence["cusum_up"], evidence["cusum_down"], evidence["cusum_up_start"], evidence["cusum_down_start"] = up, down, upStart, downStart
	_, err = tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object('baseline_comparison',$2::jsonb) WHERE id=$1`, run, evidence)
	return err
}

func (s Store) Alerts(ctx context.Context, user string, limit int) ([]Document, error) {
	return documents(ctx, s.DB, `SELECT (to_jsonb(a)-'user_id')||a.evidence||'{"signal_source":"golden"}'::jsonb
		FROM eval_drift_alerts a WHERE user_id=$1 ORDER BY last_detected_at DESC LIMIT $2`, user, max(1, min(limit, 200)))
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
		case "rubric_hash":
			return "rubric_only", changed
		case "decision_rules_hash":
			return "decision_rules_only", changed
		}
	}
	return "combined_change", changed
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
	oldRows, err := resultRows(ctx, s.DB, oldID)
	if err != nil {
		return nil, err
	}
	newRows, err := resultRows(ctx, s.DB, newID)
	if err != nil {
		return nil, err
	}
	left, right, transitions, pairs, unsafe := pairResults(oldRows, newRows)
	n := len(left)
	coverage := float64(n) / float64(max(1, len(oldRows), len(newRows)))
	status := "pending"
	flags := make([]string, 0)
	if coverage < .9 || n < 40 || kind == "incompatible" || old["rubric_hash"] != newRun["rubric_hash"] {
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
	return Document{"comparison_kind": kind, "changed_fields": changed, "matched_count": n, "coverage": coverage,
		"calibration_delta_pp": delta, "transitions": transitions, "transition_breakdown": transitionBreakdown(left, right), "cases": pairs, "status": status, "policy_flags": flags,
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
