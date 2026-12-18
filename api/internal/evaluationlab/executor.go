package evaluationlab

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/jackc/pgx/v5"
)

type Evaluator interface {
	EvaluateFaithfulness(context.Context, string, service.EvalLabTarget, service.JevCatalog, service.EvalLabFaithfulnessCase, service.EvalLabManifest) (*service.EvalLabResult, error)
}

type claim struct {
	user, run, item, key string
	number               int
	plan                 runPlan
	manifest             service.EvalLabManifest
	input                ItemInput
}

func (s Store) reserve(ctx context.Context, run, item string) (*claim, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (*claim, error) {
		c := claim{run: run, item: item}
		if err := tx.QueryRow(ctx, `SELECT user_id::text FROM eval_runs WHERE id=$1`, run).Scan(&c.user); err != nil {
			return nil, err
		}
		if err := reserveLock(ctx, tx, c.user); err != nil {
			return nil, err
		}
		err := tx.QueryRow(ctx, `SELECT r.plan,x.manifest,x.case_key,i.snapshot FROM eval_run_results x
			JOIN eval_runs r ON r.id=x.run_id JOIN eval_dataset_items i ON i.id=x.dataset_item_id
			WHERE x.run_id=$1 AND x.dataset_item_id=$2 AND x.status='pending' AND r.status IN ('queued','running') FOR UPDATE OF r,x`,
			run, item).Scan(&c.plan, &c.manifest, &c.key, &c.input)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		schedule, err := getSchedule(ctx, tx, c.user)
		if err != nil {
			return nil, err
		}
		day := localDay(time.Now())
		var mode string
		if err := tx.QueryRow(ctx, `SELECT run_mode FROM eval_runs WHERE id=$1`, run).Scan(&mode); err != nil {
			return nil, err
		}
		if mode == "pinned_daily" && !schedule.Enabled {
			_, err := tx.Exec(ctx, `UPDATE eval_run_results SET status='skipped',finished_at=now(),error_code='schedule_disabled'
				WHERE run_id=$1 AND status='pending'`, run)
			if err != nil {
				return nil, err
			}
			return nil, finishRun(ctx, tx, run)
		}
		var calls, active int
		var daily, group float64
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE a.reserved_day=$2::date AND a.provider_attempted),
			coalesce(sum(greatest(a.reserved_usd,coalesce(a.cost_usd,0))) FILTER (WHERE a.reserved_day=$2::date),0)::float8,
			coalesce(sum(greatest(a.reserved_usd,coalesce(a.cost_usd,0))) FILTER (WHERE r.experiment_group_id=(SELECT experiment_group_id FROM eval_runs WHERE id=$3)),0)::float8,
			count(*) FILTER (WHERE a.finished_at IS NULL AND r.plan->'manifest'->>'provider'=$4)
			FROM eval_attempts a JOIN eval_runs r ON r.id=a.run_id WHERE a.user_id=$1`,
			c.user, day, run, c.plan.Target.Provider).Scan(&calls, &daily, &group, &active); err != nil {
			return nil, err
		}
		if active >= 2 {
			return nil, nil
		}
		estimate := c.manifest.EstimatedCostUSD
		if !c.manifest.CostEstimateKnown {
			estimate = c.plan.Target.UnknownCostCapUSD
		}
		if estimate < 0 || !c.manifest.CostEstimateKnown && estimate == 0 || calls >= schedule.CallLimit || daily+estimate > schedule.DailyCostLimit+1e-10 || group+estimate > schedule.GroupCostLimit+1e-10 {
			_, err := tx.Exec(ctx, `UPDATE eval_run_results SET status='skipped',finished_at=now(),error_code='budget_exhausted'
				WHERE run_id=$1 AND dataset_item_id=$2`, run, item)
			if err != nil {
				return nil, err
			}
			return nil, finishRun(ctx, tx, run)
		}
		if c.plan.Target.Provider != "" {
			var backoff bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM eval_run_results x JOIN eval_runs r ON r.id=x.run_id
				WHERE r.user_id=$1 AND r.plan->'manifest'->>'provider'=$2 AND x.error_code='rate_limited'
					AND (x.observation->>'retry_after')::timestamptz>now())`, c.user, c.plan.Target.Provider).Scan(&backoff); err != nil {
				return nil, err
			}
			if backoff {
				return nil, nil
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO eval_attempts(run_id,dataset_item_id,attempt,user_id,reserved_day,reserved_usd)
			SELECT $1,$2,coalesce(max(attempt),0)+1,$3,$4::date,$5 FROM eval_attempts WHERE run_id=$1 AND dataset_item_id=$2 RETURNING attempt`,
			run, item, c.user, day, estimate).Scan(&c.number); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `UPDATE eval_runs SET status='running',started_at=coalesce(started_at,now()) WHERE id=$1`, run)
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `UPDATE eval_run_results SET status='running',started_at=coalesce(started_at,now()) WHERE run_id=$1 AND dataset_item_id=$2`, run, item)
		return &c, err
	})
}

type caseOutcome int

const (
	caseSkipped caseOutcome = iota
	caseSucceeded
	caseFailed
)

func (s Store) perform(ctx context.Context, evaluator Evaluator, run, item string) (caseOutcome, error) {
	c, err := s.reserve(ctx, run, item)
	if err != nil || c == nil {
		return caseSkipped, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	result, callErr := evaluator.EvaluateFaithfulness(callCtx, c.user, c.plan.Target, c.plan.Catalog, caseInput(c.input), c.manifest)
	cancel()
	persistCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer finish()
	return s.complete(persistCtx, c, result, callErr)
}

func (s Store) complete(ctx context.Context, c *claim, result *service.EvalLabResult, callErr error) (caseOutcome, error) {
	return transact(ctx, s.DB, func(tx pgx.Tx) (caseOutcome, error) {
		if err := reserveLock(ctx, tx, c.user); err != nil {
			return caseSkipped, err
		}
		var runStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM eval_runs WHERE id=$1 FOR UPDATE`, c.run).Scan(&runStatus); err != nil {
			return caseSkipped, err
		}
		var finished bool
		if err := tx.QueryRow(ctx, `SELECT finished_at IS NOT NULL FROM eval_attempts
			WHERE run_id=$1 AND dataset_item_id=$2 AND attempt=$3 FOR UPDATE`, c.run, c.item, c.number).Scan(&finished); err != nil || finished {
			return caseSkipped, err
		}
		state, errorCode := "error", "provider_response_unknown"
		observation := Document{"cost_status": "unknown", "attempts": c.number}
		var cost *float64
		var usageID *string
		if result != nil && result.Evaluation != nil {
			e := result.Evaluation
			var score, confidence any
			if len(e.Dimensions) > 0 {
				score, confidence = result.Gate.AggregateScore, result.Gate.MinimumConfidence
			}
			if callErr == nil && result.Gate.Decision == service.JevDecisionAccepted {
				state, errorCode = "pass", ""
			} else if callErr == nil && result.Gate.Decision == service.JevDecisionEscalated {
				state, errorCode = "review", ""
			}
			if c.plan.Target.Provider == "jev" && c.plan.Target.RequestedModel == "jev-1.16.0" && e.Model != c.plan.Target.RequestedModel {
				state, errorCode = "error", "returned_model_mismatch"
			}
			observation = Document{"raw_score": score, "confidence": confidence, "criteria_scores": e.Dimensions,
				"decision_reasons": []string{string(result.Gate.EscalationReason)}, "evaluation_decision": state,
				"returned_model_id": e.Model, "latency_ms": e.LatencyMS, "token_usage": e.Usage,
				"pricing_source": e.Usage.PricingSource, "provider_request_id": e.ProviderRequestID, "gate": result.Gate, "attempts": c.number}
			if result.CostKnown {
				value := e.Usage.EstimatedCostUSD
				cost = &value
				observation["cost_usd"], observation["cost_status"] = value, "estimated"
			} else {
				observation["cost_usd"], observation["cost_status"] = nil, "unknown"
			}
		}
		var providerErr *service.JevHTTPError
		if errors.As(callErr, &providerErr) {
			switch {
			case providerErr.StatusCode == 429:
				errorCode = "rate_limited"
				observation["retry_after"] = time.Now().UTC().Add(max(time.Minute, providerErr.RetryAfter))
				if c.number == 1 && runStatus != "canceled" {
					state = "pending"
				}
			case providerErr.StatusCode == 401 || providerErr.StatusCode == 403:
				errorCode = "provider_authentication"
				_, err := tx.Exec(ctx, `UPDATE eval_run_results SET status='skipped',finished_at=now(),error_code=$2
					WHERE run_id=$1 AND status='pending'`, c.run, errorCode)
				if err != nil {
					return caseSkipped, err
				}
			case providerErr.StatusCode >= 500:
				errorCode = "provider_unavailable"
			default:
				errorCode = "provider_rejected"
			}
		}
		if state == "pending" || state == "error" {
			observation["evaluation_decision"] = nil
		}
		var attempted *service.EvalLabProviderCallError
		isProviderAttempt := callErr == nil || errors.As(callErr, &attempted) || errors.As(callErr, &providerErr) || errors.Is(callErr, context.DeadlineExceeded) || result != nil
		if !isProviderAttempt {
			errorCode = "dispatch_preflight_failed"
			observation["cost_status"] = "not_attempted"
			_, err := tx.Exec(ctx, `UPDATE eval_run_results SET status='skipped',finished_at=now(),error_code=$2
				WHERE run_id=$1 AND status='pending'`, c.run, errorCode)
			if err != nil {
				return caseSkipped, err
			}
		}
		if isProviderAttempt {
			var id string
			model, input, output, pricing := "", 0, 0, "unknown"
			if result != nil && result.Evaluation != nil {
				e := result.Evaluation
				model, input, output = e.Model, e.Usage.InputTokens, e.Usage.OutputTokens
				if cost != nil {
					pricing = e.Usage.PricingSource
				}
			}
			err := tx.QueryRow(ctx, `INSERT INTO llm_usage_logs(idempotency_key,user_id,provider,model,requested_model,resolved_model,
				purpose,execution_scope,eval_run_id,eval_case_key,pricing_source,input_tokens,output_tokens,estimated_cost_usd,request_count)
				VALUES ($1,$2,$3,coalesce(nullif($4,''),$5),$5,nullif($4,''),'evaluation_lab','evaluation_lab',$6,$7,$8,$9,$10,coalesce($11::numeric,0),1)
				RETURNING id::text`, fmt.Sprintf("eval-lab:%s:%s:%d", c.run, c.item, c.number), c.user, c.plan.Target.Provider, model,
				c.plan.Target.RequestedModel, c.run, c.key, pricing, input, output, cost).Scan(&id)
			if err != nil {
				return caseSkipped, err
			}
			usageID = &id
		}
		_, err := tx.Exec(ctx, `UPDATE eval_attempts SET cost_usd=$4,usage_log_id=$5,finished_at=now(),
			provider_attempted=$6,reserved_usd=CASE WHEN $6 THEN reserved_usd ELSE 0 END
			WHERE run_id=$1 AND dataset_item_id=$2 AND attempt=$3`, c.run, c.item, c.number, cost, usageID, isProviderAttempt)
		if err != nil {
			return caseSkipped, err
		}
		_, err = tx.Exec(ctx, `UPDATE eval_run_results SET status=$3,observation=$4,error_code=nullif($5,''),
			finished_at=CASE WHEN $3='pending' THEN NULL ELSE now() END WHERE run_id=$1 AND dataset_item_id=$2`,
			c.run, c.item, state, observation, errorCode)
		if err != nil {
			return caseSkipped, err
		}
		if err := finishRun(ctx, tx, c.run); err != nil {
			return caseSkipped, err
		}
		if state == "pass" || state == "review" {
			return caseSucceeded, nil
		}
		return caseFailed, nil
	})
}

func (s Store) recoverExpired(ctx context.Context, observe JobObserver) error {
	rows, err := s.DB.Query(ctx, `SELECT a.run_id::text,a.dataset_item_id::text,a.user_id::text,a.attempt,r.plan,x.case_key
		FROM eval_attempts a JOIN eval_runs r ON r.id=a.run_id JOIN eval_run_results x
			ON x.run_id=a.run_id AND x.dataset_item_id=a.dataset_item_id
		WHERE a.finished_at IS NULL AND a.started_at<now()-interval '5 minutes' LIMIT 50`)
	if err != nil {
		return err
	}
	expired, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (claim, error) {
		var c claim
		err := row.Scan(&c.run, &c.item, &c.user, &c.number, &c.plan, &c.key)
		return c, err
	})
	if err != nil {
		return err
	}
	counts := make(map[string]int)
	for _, item := range expired {
		counts[item.user]++
	}
	batch := startCaseObservations(ctx, observe, counts)
	defer batch.finish()
	for i := range expired {
		outcome, err := s.complete(ctx, &expired[i], nil, context.DeadlineExceeded)
		batch.record(expired[i].user, outcome, err)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s Store) ProcessQueue(ctx context.Context, evaluator Evaluator) (int, error) {
	return s.ProcessQueueObserved(ctx, evaluator, nil, nil)
}

func (s Store) ProcessQueueObserved(ctx context.Context, evaluator Evaluator, observe, observeExpired JobObserver) (int, error) {
	if err := s.recoverExpired(ctx, observeExpired); err != nil {
		return 0, err
	}
	rows, err := s.DB.Query(ctx, `SELECT run_id,dataset_item_id,user_id FROM (
		SELECT x.run_id::text AS run_id,x.dataset_item_id::text AS dataset_item_id,r.user_id::text AS user_id,r.created_at,
			row_number() OVER(PARTITION BY r.user_id,r.plan->'manifest'->>'provider' ORDER BY r.created_at,r.id,x.case_key) AS slot
		FROM eval_run_results x JOIN eval_runs r ON r.id=x.run_id
		WHERE r.status IN ('queued','running') AND x.status='pending'
			AND NOT EXISTS (SELECT 1 FROM eval_run_results limited JOIN eval_runs related ON related.id=limited.run_id
				WHERE related.user_id=r.user_id AND related.plan->'manifest'->>'provider'=r.plan->'manifest'->>'provider'
				AND limited.error_code='rate_limited' AND (limited.observation->>'retry_after')::timestamptz>now())
		) candidates WHERE slot<=2 ORDER BY created_at,slot LIMIT 12`)
	if err != nil {
		return 0, err
	}
	type workItem struct{ run, item, user string }
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (workItem, error) {
		var c workItem
		err := row.Scan(&c.run, &c.item, &c.user)
		return c, err
	})
	if err != nil {
		return 0, err
	}
	counts := make(map[string]int)
	for _, item := range items {
		counts[item.user]++
	}
	batch := startCaseObservations(ctx, observe, counts)
	defer batch.finish()
	type workResult struct {
		user    string
		outcome caseOutcome
		err     error
	}
	var wg sync.WaitGroup
	results := make(chan workResult, len(items))
	for _, item := range items {
		wg.Go(func() {
			outcome, err := s.perform(ctx, evaluator, item.run, item.item)
			results <- workResult{item.user, outcome, err}
		})
	}
	wg.Wait()
	close(results)
	var result error
	for work := range results {
		batch.record(work.user, work.outcome, work.err)
		result = errors.Join(result, work.err)
	}
	return len(items), result
}
