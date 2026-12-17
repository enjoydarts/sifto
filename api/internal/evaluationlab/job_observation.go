package evaluationlab

import "context"

// JobObserver records attempted work for a tenant selected by the job.
type JobObserver func(ctx context.Context, userID string, planned int) func(status string, processed, succeeded, failed int, codes ...string)

func startJobObservation(ctx context.Context, observe JobObserver, userID string, planned int) func(string, int, int, int, ...string) {
	if observe != nil {
		return observe(ctx, userID, planned)
	}
	return func(string, int, int, int, ...string) {}
}

type caseJobObservation struct {
	complete          func(string, int, int, int, ...string)
	planned, visited  int
	succeeded, failed int
}

type caseJobObservations map[string]*caseJobObservation

func startCaseObservations(ctx context.Context, observe JobObserver, counts map[string]int) caseJobObservations {
	batch := make(caseJobObservations, len(counts))
	for userID, planned := range counts {
		batch[userID] = &caseJobObservation{
			complete: startJobObservation(ctx, observe, userID, planned), planned: planned,
		}
	}
	return batch
}

func (batch caseJobObservations) record(userID string, outcome caseOutcome, err error) {
	item := batch[userID]
	item.visited++
	if err != nil || outcome == caseFailed {
		item.failed++
	} else if outcome == caseSucceeded {
		item.succeeded++
	}
}

func (batch caseJobObservations) finish() {
	for _, item := range batch {
		processed := item.succeeded + item.failed
		switch {
		case item.failed > 0 && item.succeeded > 0:
			item.complete("partial", processed, item.succeeded, item.failed, "queue_processing_failed")
		case item.failed > 0:
			item.complete("failed", processed, 0, item.failed, "queue_processing_failed")
		case item.visited < item.planned:
			// Recovery can stop before reaching the remaining selected tenants.
			// Keep their outcome open for the observation expiry policy.
		case item.succeeded > 0:
			item.complete("succeeded", processed, item.succeeded, 0)
		default:
			item.complete("noop", 0, 0, 0)
		}
	}
}
