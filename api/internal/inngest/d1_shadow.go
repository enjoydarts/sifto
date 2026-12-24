package inngest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/inngest/inngestgo"
	"github.com/inngest/inngestgo/step"
	"github.com/jackc/pgx/v5/pgxpool"
)

type d1ShadowAttemptResult struct {
	Result     *jevPrecheckStepResult      `json:"result"`
	RetryDelay time.Duration               `json:"retry_delay"`
	Receipt    *d1ShadowRequestStepReceipt `json:"receipt,omitempty"`
}

// d1ShadowRequestStepReceipt contains only bounded, non-sensitive terminal
// metadata needed to repair a receipt after Inngest replays a completed step.
type d1ShadowRequestStepReceipt struct {
	Attempt          int      `json:"attempt"`
	Status           string   `json:"status"`
	ProcessedTargets int      `json:"processed_targets"`
	SucceededTargets int      `json:"succeeded_targets"`
	FailedTargets    int      `json:"failed_targets"`
	ErrorCodes       []string `json:"error_codes,omitempty"`
}

var (
	errD1KeyNotConfigured = errors.New("D1 API key is not configured")
	errD1KeyLookup        = errors.New("D1 API key lookup failed")
)

func classifyShadowFailure(err error) string {
	if err == nil {
		return "shadow_failure_unknown"
	}
	if errors.Is(err, context.Canceled) {
		return "shadow_canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "shadow_timeout"
	}
	var httpErr *service.JevHTTPError
	if errors.As(err, &httpErr) {
		switch {
		case httpErr.StatusCode == 429:
			return "shadow_rate_limited"
		case httpErr.StatusCode == 401 || httpErr.StatusCode == 403:
			return "shadow_provider_authentication"
		case httpErr.StatusCode >= 500:
			return "shadow_provider_unavailable"
		default:
			return "shadow_provider_rejected"
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "shadow_timeout"
		}
		return "shadow_transport_error"
	}
	var configurationErr *service.JevConfigurationError
	if errors.Is(err, errD1KeyLookup) {
		return "shadow_key_lookup_failed"
	}
	if errors.Is(err, errD1KeyNotConfigured) || errors.As(err, &configurationErr) {
		return "shadow_configuration_error"
	}
	var responseErr *service.JevResponseError
	if errors.As(err, &responseErr) {
		return "shadow_schema_invalid"
	}
	return "shadow_provider_error"
}

func runD1ShadowChecks(ctx context.Context, config jevPrecheckConfig, key string, sleep func(context.Context, string, time.Duration)) (*jevPrecheckStepResult, error) {
	return runD1ShadowChecksObserved(ctx, config, key, sleep, nil, nil, nil)
}

func runD1ShadowChecksObserved(ctx context.Context, config jevPrecheckConfig, key string, sleep func(context.Context, string, time.Duration), observe func(context.Context, int) func(string, int, int, int, ...string), receiptAttempt func(int) int, confirm func(context.Context, *d1ShadowRequestStepReceipt)) (*jevPrecheckStepResult, error) {
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := step.Run(ctx, fmt.Sprintf("%s-request-%d", config.StepName, attempt+1), func(callCtx context.Context) (*d1ShadowAttemptResult, error) {
			finish := func(string, int, int, int, ...string) {}
			originalAttempt := 0
			if receiptAttempt != nil {
				originalAttempt = receiptAttempt(attempt + 1)
			}
			if observe != nil {
				finish = observe(callCtx, attempt+1)
			}
			evaluation, evalErr := config.Evaluate(callCtx, key)
			if errors.Is(evalErr, errD1KeyNotConfigured) {
				finish("noop", 0, 0, 0)
				return &d1ShadowAttemptResult{Result: &jevPrecheckStepResult{Skipped: true}, Receipt: &d1ShadowRequestStepReceipt{Attempt: originalAttempt, Status: "noop"}}, nil
			}
			if evalErr != nil {
				reason := classifyJevEscalation(evalErr)
				if errors.Is(evalErr, errD1KeyLookup) {
					reason = service.JevEscalationConfigurationError
				}
				codes := []string{"shadow_evaluation_failed", classifyShadowFailure(evalErr)}
				finish("failed", 1, 0, 1, codes...)
				return &d1ShadowAttemptResult{Result: jevErrorStepResult(reason, evalErr), RetryDelay: d1RetryDelay(evalErr, attempt),
					Receipt: &d1ShadowRequestStepReceipt{Attempt: originalAttempt, Status: "failed", ProcessedTargets: 1, FailedTargets: 1, ErrorCodes: codes}}, nil
			}
			if evaluation == nil {
				codes := []string{"shadow_evaluation_failed", "shadow_schema_invalid"}
				finish("failed", 1, 0, 1, codes...)
				return &d1ShadowAttemptResult{Result: jevErrorStepResult(service.JevEscalationSchemaError, errors.New("D1 returned no evaluation")),
					Receipt: &d1ShadowRequestStepReceipt{Attempt: originalAttempt, Status: "failed", ProcessedTargets: 1, FailedTargets: 1, ErrorCodes: codes}}, nil
			}
			gate := service.EvaluateJevGate(evaluation.Dimensions, evaluation.Signals, config.Critical, config.Catalog.GatePolicy)
			finish("succeeded", 1, 1, 0)
			return &d1ShadowAttemptResult{Result: &jevPrecheckStepResult{Evaluation: evaluation, Gate: gate, EscalationReason: string(gate.EscalationReason)},
				Receipt: &d1ShadowRequestStepReceipt{Attempt: originalAttempt, Status: "succeeded", ProcessedTargets: 1, SucceededTargets: 1}}, nil
		})
		if err != nil {
			return nil, err
		}
		confirmD1ShadowStepResult(ctx, result, confirm)
		if result == nil {
			return nil, errors.New("D1 durable request returned no result")
		}
		if result.RetryDelay == 0 || attempt == 2 {
			return result.Result, nil
		}
		log.Printf("D1 retry item_id=%s kind=%s request=%d delay=%s reason=%s", ptrStringValue(config.ItemID), config.Kind, attempt+1, result.RetryDelay, result.Result.EscalationReason)
		sleep(ctx, fmt.Sprintf("%s-cooldown-%d", config.StepName, attempt+1), result.RetryDelay)
	}
	return nil, errors.New("D1 retry limit reached")
}

func confirmD1ShadowStepResult(ctx context.Context, result *d1ShadowAttemptResult, confirm func(context.Context, *d1ShadowRequestStepReceipt)) {
	if confirm != nil && result != nil && result.Receipt != nil {
		confirm(ctx, result.Receipt)
	}
}

func d1RetryDelay(err error, attempt int) time.Duration {
	if errors.Is(err, context.Canceled) {
		return 0
	}
	delay := time.Duration(attempt+1) * time.Minute
	var httpErr *service.JevHTTPError
	if errors.As(err, &httpErr) {
		if httpErr.StatusCode != 429 && (httpErr.StatusCode < 500 || httpErr.StatusCode > 599) {
			return 0
		}
		if httpErr.StatusCode == 429 && delay < 2*time.Minute {
			delay = 2 * time.Minute
		}
		if httpErr.RetryAfter > delay {
			delay = httpErr.RetryAfter
		}
		return delay
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) {
		return delay
	}
	return 0
}

type d1ShadowKeyProvider interface {
	GetAPIKey(context.Context, string, string) (*string, error)
}

func enqueueD1Shadow(ctx context.Context, keys d1ShadowKeyProvider, data service.D1ShadowEventData, send func(context.Context, service.D1ShadowEventData) error) (bool, error) {
	key, err := keys.GetAPIKey(ctx, data.UserID, "d1")
	if err != nil {
		return false, err
	}
	if key == nil || strings.TrimSpace(*key) == "" {
		return false, nil
	}
	if err := send(ctx, data); err != nil {
		return false, err
	}
	return true, nil
}

func dispatchD1Shadow(ctx context.Context, deps processItemDeps, data service.D1ShadowEventData) {
	if deps.d1 == nil || deps.keyProvider == nil || deps.publisher == nil || strings.TrimSpace(data.UserID) == "" {
		return
	}
	_, err := step.Run(ctx, jevStepName("enqueue-d1-"+data.Kind, deps.d1Catalog.GatePolicy.Version, data.Attempt), func(callCtx context.Context) (bool, error) {
		return enqueueD1Shadow(callCtx, deps.keyProvider, data, deps.publisher.SendD1ShadowE)
	})
	if err != nil {
		log.Printf("enqueue D1 shadow failed open item_id=%s kind=%s err=%v", data.ItemID, data.Kind, err)
	}
}

func d1ShadowFn(client inngestgo.Client, db *pgxpool.Pool, keys *service.UserKeyProvider, cache service.JSONCache) (inngestgo.ServableFunction, error) {
	catalog, err := service.LoadD1Catalog()
	if err != nil {
		return nil, err
	}
	deps := processItemDeps{d1: service.NewD1ClientFromCatalog(catalog), d1Catalog: catalog, keyProvider: keys, cache: cache,
		qualityRepo: repository.NewItemQualityEvaluationRepo(db), llmUsageRepo: repository.NewLLMUsageLogRepo(db), llmExecutionRepo: repository.NewLLMExecutionEventRepo(db)}
	observations := repository.NewEvalLabJobObservationRepo(db)
	options, err := functionOptsWithStepConcurrency(inngestgo.FunctionOpts{
		ID: "evaluate-d1-shadow", Name: "Evaluate D1 Shadow",
	}, []inngestgo.ConfigStepConcurrency{{Limit: 1}})
	if err != nil {
		return nil, err
	}
	return inngestgo.CreateFunction(client, options, inngestgo.EventTrigger("item/d1-shadow.requested", nil), func(ctx context.Context, input inngestgo.Input[service.D1ShadowEventData]) (any, error) {
		data := input.Event.Data
		if data.ItemID == "" || data.UserID == "" || (data.Kind != "facts" && data.Kind != "faithfulness") {
			return map[string]any{"skipped": true}, nil
		}
		ctx = withLLMExecutionTrigger(ctx, data.TriggerID, data.Reason)
		// Resolve the key on every request without putting secrets in step results or events.
		config := jevPrecheckConfig{Provider: "d1", Catalog: catalog, Client: deps.d1,
			StepName: jevStepName("evaluate-d1-"+data.Kind, catalog.GatePolicy.Version, data.Attempt), Kind: data.Kind,
			Purpose: "facts_check_precheck", Attempt: data.Attempt, UserID: &data.UserID, SourceID: &data.SourceID, ItemID: &data.ItemID,
			Critical: []string{"source_support", "contradiction_free"}}
		config.TriggerID = ptrStringOrNil(&data.TriggerID)
		config.LogicalTrigger = data.TriggerID
		config.Title, config.Facts, config.Content, config.Candidate = data.Title, data.Facts, data.Content, data.Summary
		if data.Kind == "faithfulness" {
			config.Purpose = "faithfulness_check_precheck"
			config.Critical = []string{"facts_support", "contradiction_free"}
		}
		config.Evaluate = func(callCtx context.Context, _ string) (*service.JevEvaluation, error) {
			key, err := keys.GetAPIKey(callCtx, data.UserID, "d1")
			if err != nil {
				return nil, fmt.Errorf("%w: %v", errD1KeyLookup, err)
			}
			if key == nil || strings.TrimSpace(*key) == "" {
				return nil, errD1KeyNotConfigured
			}
			if data.Kind == "facts" {
				return deps.d1.EvaluateFacts(callCtx, *key, data.Title, data.Content, data.Facts)
			}
			return deps.d1.EvaluateFaithfulness(callCtx, *key, data.Title, data.Facts, data.Summary)
		}
		result, err := runD1ShadowChecksObserved(ctx, config, "", step.Sleep, func(callCtx context.Context, attempt int) func(string, int, int, int, ...string) {
			invocation := d1ShadowRequestInvocation(input.InputCtx, attempt)
			return observations.StartForItem(callCtx, data.UserID, data.ItemID, invocation, 1)
		}, func(requestNumber int) int {
			return d1ShadowRequestInvocation(input.InputCtx, requestNumber).Attempt
		}, func(confirmCtx context.Context, receipt *d1ShadowRequestStepReceipt) {
			if receipt == nil || receipt.Attempt < 0 {
				return
			}
			invocation := d1ShadowRequestInvocation(input.InputCtx, 1)
			invocation.Attempt = receipt.Attempt
			observations.ConfirmShadowRequest(confirmCtx, data.UserID, data.ItemID, invocation,
				receipt.Status, receipt.ProcessedTargets, receipt.SucceededTargets, receipt.FailedTargets, receipt.ErrorCodes...)
		})
		if err != nil {
			return nil, err
		}
		if result.Skipped {
			return result, nil
		}
		_, err = step.Run(ctx, "persist-d1-evaluation", func(callCtx context.Context) (bool, error) {
			invocation := evalLabJobInvocation(input.InputCtx, "evaluate-d1-shadow", "persist", 0, 0)
			finish := observations.StartForItem(callCtx, data.UserID, data.ItemID, invocation, 1)
			err := persistJevPrecheck(callCtx, deps, config, result)
			switch {
			case err != nil:
				finish("failed", 1, 0, 1, "shadow_persistence_failed", "shadow_persistence_database_error")
			case result.Evaluation == nil:
				finish("failed", 1, 0, 1, "shadow_evaluation_failed")
			default:
				finish("succeeded", 1, 1, 0)
			}
			return true, err
		})
		return result, err
	})
}

func d1ShadowRequestInvocation(ctx inngestgo.InputCtx, requestNumber int) repository.EvalLabJobInvocation {
	invocation := evalLabJobInvocation(ctx, "evaluate-d1-shadow", "request", 0, 0)
	// Inngest counts retries independently for each durable step. Keep the
	// application requests in order and retain each step's transport retries.
	invocation.Attempt += (requestNumber - 1) * 1000
	return invocation
}
