package inngest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/inngest/inngestgo"
)

type d1DetailCacheSpy struct {
	service.NoopJSONCache
	onBump func(string)
}

func (c d1DetailCacheSpy) BumpVersion(_ context.Context, key string) (int64, error) {
	c.onBump(key)
	return 1, nil
}

func TestPersistD1InvalidatesDetailAfterSaving(t *testing.T) {
	ctx := context.Background()
	pool, err := repository.NewPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const userID = "00000000-0000-4000-8000-000000000176"
	const sourceID = "00000000-0000-4000-8000-000000000177"
	const itemID = "00000000-0000-4000-8000-000000000178"
	_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	for _, query := range []string{
		`INSERT INTO users (id, email) VALUES ('` + userID + `', 'd1-cache-test@example.com')`,
		`INSERT INTO sources (id, user_id, url, type) VALUES ('` + sourceID + `', '` + userID + `', 'https://example.com/d1-feed', 'rss')`,
		`INSERT INTO items (id, source_id, url) VALUES ('` + itemID + `', '` + sourceID + `', 'https://example.com/d1-cache')`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	repo := repository.NewItemQualityEvaluationRepo(pool)
	currentID := itemID
	config := jevPrecheckConfig{Provider: "d1", Kind: "facts", ItemID: &currentID,
		Catalog: service.JevCatalog{DefaultModel: "d1:free", GatePolicy: service.JevGatePolicy{Version: "test"}}}
	for _, decision := range []service.JevDecision{service.JevDecisionAccepted, service.JevDecisionError} {
		bumps := 0
		deps := processItemDeps{qualityRepo: repo, cache: d1DetailCacheSpy{onBump: func(key string) {
			bumps++
			if key != service.ItemDetailCacheVersionKey(itemID) {
				t.Fatalf("cache key = %s", key)
			}
			saved, err := repo.LoadLatestByKindAndProvider(ctx, itemID, "facts", "d1")
			if err != nil || saved == nil || saved.Decision != string(decision) {
				t.Fatalf("cache invalidated before saving: evaluation=%#v err=%v", saved, err)
			}
		}}}
		if err := persistJevPrecheck(ctx, deps, config, &jevPrecheckStepResult{Gate: service.JevGateResult{Decision: decision}}); err != nil {
			t.Fatal(err)
		}
		if bumps != 1 {
			t.Fatalf("D1 decision %s: detail cache invalidations = %d, want 1", decision, bumps)
		}
	}
	missingID := "00000000-0000-4000-8000-000000000179"
	config.ItemID = &missingID
	deps := processItemDeps{qualityRepo: repo, cache: d1DetailCacheSpy{onBump: func(string) { t.Fatal("invalidated cache after failed save") }}}
	if err := persistJevPrecheck(ctx, deps, config, &jevPrecheckStepResult{Gate: service.JevGateResult{Decision: service.JevDecisionError}}); err == nil {
		t.Fatal("expected save failure for missing item")
	}
}

func TestD1ShadowRecoversFromTimeoutWithoutChangingCandidate(t *testing.T) {
	calls := 0
	var waits []time.Duration
	config := jevPrecheckConfig{StepName: "d1-test", Catalog: service.JevCatalog{GatePolicy: service.JevGatePolicy{Version: "test"}}, Evaluate: func(ctx context.Context, key string) (*service.JevEvaluation, error) {
		if key != "key" {
			t.Fatalf("key = %q", key)
		}
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("D1 request: %w", context.DeadlineExceeded)
		}
		return &service.JevEvaluation{Dimensions: map[string]service.JevDimension{"coverage": {Score: 1, Confidence: 1}}}, nil
	}}
	result, err := runD1ShadowChecks(context.Background(), config, "key", func(_ context.Context, _ string, d time.Duration) { waits = append(waits, d) })
	if err != nil || result.Gate.Decision != service.JevDecisionAccepted || calls != 2 || len(waits) != 1 || waits[0] != time.Minute {
		t.Fatalf("result=%#v err=%v calls=%d waits=%v", result, err, calls, waits)
	}
}

func TestShadowFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "shadow_timeout"},
		{context.Canceled, "shadow_canceled"},
		{&service.JevHTTPError{StatusCode: 429}, "shadow_rate_limited"},
		{&service.JevHTTPError{StatusCode: 401}, "shadow_provider_authentication"},
		{&service.JevHTTPError{StatusCode: 503}, "shadow_provider_unavailable"},
		{&service.JevHTTPError{StatusCode: 400}, "shadow_provider_rejected"},
		{&service.JevResponseError{Err: errors.New("private body")}, "shadow_schema_invalid"},
		{&service.JevConfigurationError{Err: errors.New("private setting")}, "shadow_configuration_error"},
		{errD1KeyLookup, "shadow_key_lookup_failed"},
		{errors.New("unclassified private response"), "shadow_provider_error"},
	} {
		if got := classifyShadowFailure(tc.err); got != tc.want {
			t.Errorf("%T: got %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestD1ShadowBoundsRetriesAndKeepsFinalTimeout(t *testing.T) {
	calls := 0
	var waits []time.Duration
	config := jevPrecheckConfig{StepName: "d1-test", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
		calls++
		return nil, context.DeadlineExceeded
	}}
	result, err := runD1ShadowChecks(context.Background(), config, "key", func(_ context.Context, _ string, d time.Duration) { waits = append(waits, d) })
	if err != nil || calls != 3 || len(waits) != 2 || waits[0] != time.Minute || waits[1] != 2*time.Minute || result.EscalationReason != "timeout" {
		t.Fatalf("result=%#v err=%v calls=%d waits=%v", result, err, calls, waits)
	}
}

func TestD1ShadowObservationKeepsFailedRequestBeforeSuccess(t *testing.T) {
	calls := 0
	config := jevPrecheckConfig{StepName: "d1-observed", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
		calls++
		if calls == 1 {
			return nil, context.DeadlineExceeded
		}
		return &service.JevEvaluation{}, nil
	}}
	var statuses []string
	var confirmed []d1ShadowRequestStepReceipt
	result, err := runD1ShadowChecksObserved(context.Background(), config, "key", func(context.Context, string, time.Duration) {}, func(_ context.Context, attempt int) func(string, int, int, int, ...string) {
		return func(status string, processed, succeeded, failed int, codes ...string) {
			statuses = append(statuses, status)
			if attempt != len(statuses) || processed != 1 || succeeded+failed != 1 {
				t.Fatalf("attempt %d totals: %d processed, %d succeeded, %d failed", attempt, processed, succeeded, failed)
			}
			if attempt == 1 && (len(codes) != 2 || codes[0] != "shadow_evaluation_failed" || codes[1] != "shadow_timeout") {
				t.Fatalf("unexpected failure codes: %v", codes)
			}
		}
	}, func(requestNumber int) int { return requestNumber*1000 + 7 }, func(_ context.Context, receipt *d1ShadowRequestStepReceipt) {
		confirmed = append(confirmed, *receipt)
	})
	if err != nil || result.Evaluation == nil || len(statuses) != 2 || statuses[0] != "failed" || statuses[1] != "succeeded" || len(confirmed) != 2 {
		t.Fatalf("result=%#v err=%v statuses=%v confirmed=%+v", result, err, statuses, confirmed)
	}
	if confirmed[0].Attempt != 1007 || confirmed[0].Status != "failed" || confirmed[0].FailedTargets != 1 ||
		confirmed[1].Attempt != 2007 || confirmed[1].Status != "succeeded" || confirmed[1].SucceededTargets != 1 {
		t.Fatalf("durable confirmations lost original attempt or outcome: %+v", confirmed)
	}
}

func TestD1ShadowStepReceiptConfirmsOnlyKnownDurableOutcomes(t *testing.T) {
	calls := 0
	confirm := func(_ context.Context, receipt *d1ShadowRequestStepReceipt) {
		calls++
		if receipt.Attempt != 1002 || receipt.Status != "failed" || receipt.ProcessedTargets != 1 || receipt.FailedTargets != 1 ||
			len(receipt.ErrorCodes) != 2 || receipt.ErrorCodes[0] != "shadow_evaluation_failed" || receipt.ErrorCodes[1] != "shadow_timeout" {
			t.Fatalf("unsafe or incomplete receipt result: %+v", receipt)
		}
	}
	result := &d1ShadowAttemptResult{Receipt: &d1ShadowRequestStepReceipt{Attempt: 1002, Status: "failed", ProcessedTargets: 1, FailedTargets: 1,
		ErrorCodes: []string{"shadow_evaluation_failed", "shadow_timeout"}}}
	confirmD1ShadowStepResult(context.Background(), result, confirm)
	var legacyCached d1ShadowAttemptResult
	if err := json.Unmarshal([]byte(`{"result":{"skipped":true}}`), &legacyCached); err != nil {
		t.Fatal(err)
	}
	confirmD1ShadowStepResult(context.Background(), &legacyCached, confirm)
	confirmD1ShadowStepResult(context.Background(), nil, confirm)
	if calls != 1 {
		t.Fatalf("confirm called for %d outcomes, want only the outcome that carries a receipt", calls)
	}
}

func TestD1ShadowRequestObservationOrdersBothRetryLevels(t *testing.T) {
	first := d1ShadowRequestInvocation(inngestgo.InputCtx{RunID: "same-run", Attempt: 0}, 1)
	transportRetry := d1ShadowRequestInvocation(inngestgo.InputCtx{RunID: "same-run", Attempt: 3}, 1)
	applicationRetry := d1ShadowRequestInvocation(inngestgo.InputCtx{RunID: "same-run", Attempt: 0}, 2)
	if first.RunID != applicationRetry.RunID || first.Segment != applicationRetry.Segment ||
		first.Attempt >= transportRetry.Attempt || transportRetry.Attempt >= applicationRetry.Attempt ||
		applicationRetry.ScheduledSlot != nil || first.StartedAt.IsZero() {
		t.Fatalf("first=%+v transport retry=%+v application retry=%+v", first, transportRetry, applicationRetry)
	}
}

func TestD1ShadowDoesNotRetryPermanentErrors(t *testing.T) {
	for _, failure := range []error{&service.JevHTTPError{Provider: "D1", StatusCode: 401}, errors.New("invalid D1 response"), context.Canceled} {
		calls := 0
		config := jevPrecheckConfig{StepName: "d1-test", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
			calls++
			return nil, failure
		}}
		_, err := runD1ShadowChecks(context.Background(), config, "key", func(context.Context, string, time.Duration) { t.Fatal("permanent error retried") })
		if err != nil || calls != 1 {
			t.Fatalf("error=%v calls=%d err=%v", failure, calls, err)
		}
	}
}

func TestD1ShadowHonorsRateLimitCooldown(t *testing.T) {
	calls := 0
	config := jevPrecheckConfig{StepName: "d1-test", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
		calls++
		if calls == 1 {
			return nil, &service.JevHTTPError{Provider: "D1", StatusCode: 429, RetryAfter: 3 * time.Minute}
		}
		return &service.JevEvaluation{Dimensions: map[string]service.JevDimension{"coverage": {Score: 1}}}, nil
	}}
	_, err := runD1ShadowChecks(context.Background(), config, "key", func(_ context.Context, _ string, d time.Duration) {
		if d != 3*time.Minute {
			t.Fatalf("cooldown = %s", d)
		}
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestD1ShadowStopsWhenContextCanceledDuringCooldown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	config := jevPrecheckConfig{StepName: "d1-test", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
		calls++
		return nil, context.DeadlineExceeded
	}}
	_, err := runD1ShadowChecks(ctx, config, "key", func(context.Context, string, time.Duration) { cancel() })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

type stubD1ShadowKeyProvider struct {
	key *string
	err error
}

func (s stubD1ShadowKeyProvider) GetAPIKey(context.Context, string, string) (*string, error) {
	return s.key, s.err
}

func TestD1ShadowEnqueuesCandidateWithoutWaitingForEvaluation(t *testing.T) {
	key := "secret"
	data := service.D1ShadowEventData{ItemID: "item", UserID: "user", Kind: "facts", Content: "body", Facts: []string{"fact"}}
	sends := 0
	queued, err := enqueueD1Shadow(context.Background(), stubD1ShadowKeyProvider{key: &key}, data, func(_ context.Context, got service.D1ShadowEventData) error {
		sends++
		if got.ItemID != data.ItemID || got.Content != "body" || got.Facts[0] != "fact" {
			t.Fatalf("candidate = %#v", got)
		}
		return nil
	})
	if err != nil || !queued || sends != 1 {
		t.Fatalf("queued=%v sends=%d err=%v", queued, sends, err)
	}
}

func TestD1ShadowDoesNotEnqueueWithoutKey(t *testing.T) {
	queued, err := enqueueD1Shadow(context.Background(), stubD1ShadowKeyProvider{}, service.D1ShadowEventData{}, func(context.Context, service.D1ShadowEventData) error {
		t.Fatal("queued without key")
		return nil
	})
	if queued || err != nil {
		t.Fatalf("queued=%v err=%v", queued, err)
	}
}

func TestD1ShadowReportsEnqueueFailure(t *testing.T) {
	key := "secret"
	failure := errors.New("event service unavailable")
	queued, err := enqueueD1Shadow(context.Background(), stubD1ShadowKeyProvider{key: &key}, service.D1ShadowEventData{}, func(context.Context, service.D1ShadowEventData) error { return failure })
	if queued || !errors.Is(err, failure) {
		t.Fatalf("queued=%v err=%v", queued, err)
	}
}

func TestD1RetryDelayOnlyRetriesTransientFailures(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want time.Duration
	}{
		{&service.JevHTTPError{StatusCode: 429}, 2 * time.Minute},
		{&service.JevHTTPError{StatusCode: 503}, time.Minute},
		{&service.JevHTTPError{StatusCode: 400}, 0},
		{&service.JevHTTPError{StatusCode: 403}, 0},
		{errors.New("invalid D1 answer"), 0},
		{context.Canceled, 0},
	} {
		if got := d1RetryDelay(tc.err, 0); got != tc.want {
			t.Fatalf("error=%v delay=%s want=%s", tc.err, got, tc.want)
		}
	}
}

func TestD1ShadowSkipsKeyRemovedWhileQueued(t *testing.T) {
	config := jevPrecheckConfig{StepName: "d1-test", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
		return nil, errD1KeyNotConfigured
	}}
	result, err := runD1ShadowChecks(context.Background(), config, "", func(context.Context, string, time.Duration) { t.Fatal("removed key retried") })
	if err != nil || !result.Skipped {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}

func TestD1ShadowPreservesKeyConfigurationError(t *testing.T) {
	config := jevPrecheckConfig{StepName: "d1-test", Evaluate: func(context.Context, string) (*service.JevEvaluation, error) {
		return nil, fmt.Errorf("%w: decrypt failed", errD1KeyLookup)
	}}
	result, err := runD1ShadowChecks(context.Background(), config, "", func(context.Context, string, time.Duration) { t.Fatal("configuration error retried") })
	if err != nil || result.EscalationReason != "configuration_error" {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}
