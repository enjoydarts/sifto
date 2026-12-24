package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type evalLabObservationKey struct{ day, job string }

type evalLabJobObservation struct {
	firstStart, lastStart      time.Time
	lastFinish, lastSuccess    *time.Time
	runID                      *string
	planned, processed         int
	succeeded, failed          int
	attempts, retries          int
	running, expired           int
	reconciled                 int
	noops, successes, failures int
	partials                   int
	errors                     map[string]int
}

func (o evalLabJobObservation) status() string {
	switch {
	case o.partials > 0 || o.failures > 0 && o.successes+o.noops > 0:
		return "partial"
	case o.failures > 0:
		return "failed"
	case o.expired > 0:
		return "expired"
	case o.running > 0:
		return "running"
	case o.successes > 0:
		return "succeeded"
	default:
		return "noop"
	}
}

type evalLabJobObservations struct {
	installedAt *time.Time
	buckets     map[evalLabObservationKey]evalLabJobObservation
}

func (r evalLabJobObservations) apply(entry *EvalLabAuditJobEntry, asOf time.Time) {
	bucketEnd := entry.SortAt.AddDate(0, 0, 1)
	if !bucketEnd.After(asOf.Add(-90 * 24 * time.Hour)) {
		entry.Observability = "observation_retention_expired"
	}
	o, present := r.buckets[evalLabObservationKey{entry.BucketDate, entry.JobName}]
	if !present {
		if entry.Observability == "observation_retention_expired" {
			return
		}
		if entry.ExpectedAt != nil {
			switch {
			case entry.ExpectedAt.After(asOf):
				entry.Observability = "scheduled_slot_not_due"
				return
			case r.installedAt != nil && entry.ExpectedAt.Before(*r.installedAt):
				return
			}
		}
		if r.installedAt != nil && bucketEnd.After(*r.installedAt) && !asOf.Before(*r.installedAt) {
			entry.Observability = "tenant_execution_unobserved"
		}
		return
	}
	entry.EvidenceSource, entry.Observability = "job_observations", "direct_tenant_observation"
	entry.Status = o.status()
	entry.ObservationStatus = "recorded"
	entry.RunExecutionStatus = "unknown"
	if o.expired > 0 {
		entry.ObservationStatus = "stale_receipt"
	}
	entry.ActualStartedAt = &o.firstStart
	entry.ActualFinishedAt = o.lastFinish
	entry.LastAttempt, entry.LastSuccess = &o.lastStart, o.lastSuccess
	entry.RunID = o.runID
	if o.running+o.expired == 0 {
		entry.PlannedTargets, entry.ProcessedTargets = &o.planned, &o.processed
		entry.SucceededTargets, entry.FailedTargets = &o.succeeded, &o.failed
	}
	entry.AttemptCount, entry.RetryCount, entry.ExpiredRuns, entry.ExpiredObservations = &o.attempts, &o.retries, &o.expired, &o.expired
	entry.ReconciledObservations = &o.reconciled
	entry.ErrorCodeCounts = &o.errors
}

func loadEvalLabJobObservations(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow, job string) (evalLabJobObservations, error) {
	out := evalLabJobObservations{buckets: make(map[evalLabObservationKey]evalLabJobObservation)}
	if err := tx.QueryRow(ctx, `SELECT (SELECT installed_at FROM eval_lab_job_observation_policy WHERE id)`).Scan(&out.installedAt); err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, evalLabJobObservationBucketsSQL, user, w.From, w.Until, w.AsOf, job)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var key evalLabObservationKey
		var o evalLabJobObservation
		if err := rows.Scan(&key.day, &key.job, &o.firstStart, &o.lastStart, &o.lastFinish, &o.lastSuccess,
			&o.runID, &o.planned, &o.processed, &o.succeeded, &o.failed, &o.attempts, &o.retries,
			&o.running, &o.expired, &o.reconciled, &o.noops, &o.successes, &o.failures, &o.partials, &o.errors); err != nil {
			return out, err
		}
		out.buckets[key] = o
	}
	return out, rows.Err()
}

// Scope attempts before grouping. The slot keeps a retry on the originally
// scheduled day. Outcomes written after the snapshot are still unfinished.
const evalLabJobObservationBucketsSQL = `
WITH observed AS MATERIALIZED (
	SELECT *, (COALESCE(scheduled_slot,started_at) AT TIME ZONE 'Asia/Tokyo')::date AS day,
		CASE WHEN finished_at <= $4 THEN status
			WHEN started_at <= $4 - interval '30 minutes' THEN 'expired'
			ELSE 'running' END AS state,
		row_number() OVER (PARTITION BY job_name,run_key,(COALESCE(scheduled_slot,started_at) AT TIME ZONE 'Asia/Tokyo')::date ORDER BY attempt DESC,started_at DESC,id DESC) AS rank
	FROM eval_lab_job_observations
	WHERE user_id=$1 AND ($5='' OR job_name=$5)
		AND (scheduled_slot >= $2 AND scheduled_slot < $3 AND scheduled_slot <= $4
			OR scheduled_slot IS NULL AND started_at >= $2 AND started_at < $3)
		AND started_at BETWEEN $4::timestamptz-interval '2160 hours' AND $4
), error_counts AS (
	SELECT day,job_name,code,count(*) AS total FROM observed CROSS JOIN LATERAL unnest(error_codes) code
	WHERE finished_at <= $4 GROUP BY day,job_name,code
), errors AS (
	SELECT day,job_name,jsonb_object_agg(code,total) AS counts FROM error_counts GROUP BY day,job_name
), summary AS (
	SELECT day,job_name,min(started_at) AS first_start,max(started_at) AS last_start,
		CASE WHEN bool_and(finished_at IS NOT NULL AND finished_at <= $4) FILTER (WHERE rank=1)
			THEN max(finished_at) FILTER (WHERE rank=1) END AS last_finish,
		max(finished_at) FILTER (WHERE state IN ('succeeded','noop')) AS last_success,
		CASE WHEN count(*) FILTER (WHERE rank=1)=1 THEN min(run_key) FILTER (WHERE rank=1) END AS run_id,
		COALESCE(sum(planned_targets) FILTER (WHERE rank=1 AND finished_at <= $4),0) AS planned,
		COALESCE(sum(processed_targets) FILTER (WHERE rank=1 AND finished_at <= $4),0) AS processed,
		COALESCE(sum(succeeded_targets) FILTER (WHERE rank=1 AND finished_at <= $4),0) AS succeeded,
		COALESCE(sum(failed_targets) FILTER (WHERE rank=1 AND finished_at <= $4),0) AS failed,
		count(*) AS attempts,count(*)-count(DISTINCT run_key) AS retries,
		count(*) FILTER (WHERE rank=1 AND state='running') AS running,
		count(*) FILTER (WHERE rank=1 AND state='expired') AS expired,
		count(*) FILTER (WHERE rank=1 AND finished_at<=$4 AND finish_source='durable_step_result') AS reconciled,
		count(*) FILTER (WHERE rank=1 AND state='noop') AS noops,
		count(*) FILTER (WHERE rank=1 AND state='succeeded') AS successes,
		count(*) FILTER (WHERE rank=1 AND state='failed') AS failures,
		count(*) FILTER (WHERE rank=1 AND state='partial') AS partials
	FROM observed GROUP BY day,job_name
)
SELECT summary.day::text,summary.job_name,first_start,last_start,last_finish,last_success,run_id,
	planned,processed,succeeded,failed,attempts,retries,running,expired,reconciled,noops,successes,failures,partials,
	COALESCE(errors.counts,'{}'::jsonb)
FROM summary LEFT JOIN errors USING(day,job_name)`

type evalLabJobHealthEvidence struct {
	InstalledAt             *time.Time     `json:"installed_at"`
	ObservedJobDays         int            `json:"observed_job_days"`
	UnobservedJobDays       int            `json:"unobserved_job_days"`
	PartialOrFailedJobDays  int            `json:"partial_or_failed_job_days"`
	ExpiredRuns             int            `json:"expired_runs"`
	ExpiredObservations     int            `json:"expired_observations"`
	ReconciledObservations  int            `json:"reconciled_observations"`
	RunningRuns             int            `json:"running_runs"`
	Attempts                int            `json:"attempts"`
	Retries                 int            `json:"retries"`
	RetainedObservationDays int            `json:"retention_days"`
	ErrorCodeCounts         map[string]int `json:"error_code_counts"`
}

// Golden jobs are keyed by their schedule date. Production aggregates for a
// reporting day run on the next day; use the same 04:00 grace as signal health.
func evalLabAuditJobExecution(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (string, string, any, error) {
	obsWindow := w
	obsWindow.Until = w.Until.AddDate(0, 0, 1)
	observations, err := loadEvalLabJobObservations(ctx, tx, user, obsWindow, "")
	if err != nil {
		return "", "", nil, err
	}
	e := evalLabJobHealthEvidence{InstalledAt: observations.installedAt, RetainedObservationDays: 90, ErrorCodeCounts: make(map[string]int)}
	for day := w.From; day.Before(w.Until); day = day.AddDate(0, 0, 1) {
		for _, job := range evalLabAuditJobs {
			slotDay := day
			if job.name == auditAggregateJob {
				slotDay = day.AddDate(0, 0, 1)
			}
			if slotDay.After(w.AsOf) {
				continue
			}
			o, present := observations.buckets[evalLabObservationKey{slotDay.Format(time.DateOnly), job.name}]
			if !present {
				if job.daily && !slotDay.Add(4*time.Hour).After(w.AsOf) {
					e.UnobservedJobDays++
				}
				continue
			}
			e.ObservedJobDays++
			e.ExpiredRuns += o.expired
			e.ExpiredObservations += o.expired
			e.ReconciledObservations += o.reconciled
			e.RunningRuns += o.running
			e.Attempts += o.attempts
			e.Retries += o.retries
			if o.failures+o.partials > 0 {
				e.PartialOrFailedJobDays++
			}
			for code, count := range o.errors {
				e.ErrorCodeCounts[code] += count
			}
		}
	}
	switch {
	case e.PartialOrFailedJobDays > 0:
		return "warning", "job_partial_or_failed", e, nil
	case e.ExpiredRuns > 0:
		return "warning", "job_observation_expired", e, nil
	case e.ObservedJobDays == 0 || e.UnobservedJobDays > 0:
		return "unknown", "tenant_job_execution_not_fully_observed", e, nil
	case e.RunningRuns > 0:
		return "unknown", "job_observation_in_progress", e, nil
	default:
		return "healthy", "observed_jobs_finished_successfully", e, nil
	}
}
