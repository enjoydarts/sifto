package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	auditAggregateJob = "aggregate-production-leading-signals"
	auditDeliveryJob  = "deliver-evaluation-lab-alerts"
	auditD1ShadowJob  = "evaluate-d1-shadow"
	auditProcessJob   = "process-evaluation-lab-queue"
	auditQueueJob     = "queue-evaluation-lab-daily"
)

type evalLabAuditJob struct {
	name         string
	period       time.Duration
	daily        bool
	artifactKind string
}

// Lexical order is part of the job history cursor.
var evalLabAuditJobs = [...]evalLabAuditJob{
	{name: auditAggregateJob, period: 24 * time.Hour, daily: true, artifactKind: "production_daily_signal_cutoffs"},
	{name: auditDeliveryJob, period: 5 * time.Minute, artifactKind: "delivery_rows"},
	{name: auditD1ShadowJob, artifactKind: "persisted_d1_shadow_evaluations"},
	{name: auditProcessJob, period: time.Minute, artifactKind: "evaluation_attempt_starts"},
	{name: auditQueueJob, period: 24 * time.Hour, daily: true, artifactKind: "pinned_daily_runs"},
}

func ValidEvalLabAuditJobName(name string) bool {
	if name == "" {
		return true
	}
	for _, job := range evalLabAuditJobs {
		if job.name == name {
			return true
		}
	}
	return false
}

func ValidEvalLabAuditJobStatus(status string) bool {
	switch status {
	case "", "unknown", "running", "expired", "succeeded", "noop", "partial", "failed":
		return true
	default:
		return false
	}
}

type EvalLabAuditJobFilter struct {
	Window          EvalLabAuditWindow
	JobName         string
	Status          string
	Limit           int
	AfterExpectedAt time.Time // The preceding row's SortAt, including for event-driven jobs.
	AfterJobName    string
}

type EvalLabAuditJobReport struct {
	Entries   []EvalLabAuditJobEntry `json:"entries"`
	Truncated bool                   `json:"truncated"`
}

type EvalLabAuditJobEntry struct {
	JobName                string          `json:"job_name"`
	BucketDate             string          `json:"bucket_date_jst"`
	SortAt                 time.Time       `json:"-"`
	ExpectedAt             *time.Time      `json:"expected_at"`
	NextExpectedAt         *time.Time      `json:"next_expected_at"`
	PeriodSeconds          *int64          `json:"period_seconds"`
	ActualStartedAt        *time.Time      `json:"actual_started_at"`
	ActualFinishedAt       *time.Time      `json:"actual_finished_at"`
	RunID                  *string         `json:"job_run_id"`
	Status                 string          `json:"status"`
	PlannedTargets         *int            `json:"planned_targets"`
	ProcessedTargets       *int            `json:"processed_targets"`
	SucceededTargets       *int            `json:"succeeded_targets"`
	FailedTargets          *int            `json:"failed_targets"`
	ErrorCodeCounts        *map[string]int `json:"error_code_counts"`
	AttemptCount           *int            `json:"attempt_count"`
	RetryCount             *int            `json:"retry_count"`
	ExpiredRuns            *int            `json:"expired_runs"`
	ExpiredObservations    *int            `json:"expired_observations"`
	ObservationStatus      string          `json:"observation_status,omitempty"`
	RunExecutionStatus     string          `json:"run_execution_status,omitempty"`
	ReconciledObservations *int            `json:"reconciled_observations,omitempty"`
	LastSuccess            *time.Time      `json:"last_success"`
	LastAttempt            *time.Time      `json:"last_attempt"`
	EvidenceSource         string          `json:"evidence_source"`
	Observability          string          `json:"observability"`
	ArtifactKind           string          `json:"artifact_kind"`
	ArtifactState          string          `json:"artifact_state"`
	ArtifactCount          int64           `json:"artifact_count"`
	FirstArtifactAt        *time.Time      `json:"first_artifact_at"`
	LastArtifactAt         *time.Time      `json:"last_artifact_at"`
}

type EvalLabAuditJobRepo struct {
	db *pgxpool.Pool
}

func NewEvalLabAuditJobRepo(db *pgxpool.Pool) *EvalLabAuditJobRepo {
	return &EvalLabAuditJobRepo{db: db}
}

func (r *EvalLabAuditJobRepo) AuditJobs(ctx context.Context, user string, filter EvalLabAuditJobFilter) (EvalLabAuditJobReport, error) {
	window := filter.Window
	if !ValidEvalLabAuditJobName(filter.JobName) || !ValidEvalLabAuditJobStatus(filter.Status) {
		return EvalLabAuditJobReport{}, fmt.Errorf("invalid Evaluation Lab audit job filter")
	}
	if window.From.IsZero() || window.AsOf.Before(window.From) ||
		!window.From.Before(window.Until) || window.Until.After(window.From.AddDate(0, 0, 31)) ||
		!window.From.Equal(auditJobDay(window.From)) || !window.Until.Equal(auditJobDay(window.Until)) {
		return EvalLabAuditJobReport{}, fmt.Errorf("invalid Evaluation Lab audit job window")
	}
	if filter.AfterExpectedAt.IsZero() != (filter.AfterJobName == "") ||
		!ValidEvalLabAuditJobName(filter.AfterJobName) {
		return EvalLabAuditJobReport{}, fmt.Errorf("invalid Evaluation Lab audit job position")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 100)
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return EvalLabAuditJobReport{}, err
	}
	defer tx.Rollback(ctx)
	observations, err := loadEvalLabJobObservations(ctx, tx, user, window, filter.JobName)
	if err != nil {
		return EvalLabAuditJobReport{}, err
	}
	entries := auditJobEntries(filter, 31*len(evalLabAuditJobs))
	matching := entries[:0]
	for _, entry := range entries {
		observations.apply(&entry, window.AsOf)
		if filter.Status == "" || filter.Status == entry.Status {
			matching = append(matching, entry)
		}
	}
	entries = matching
	report := EvalLabAuditJobReport{Entries: entries, Truncated: len(entries) > limit}
	if report.Truncated {
		report.Entries = report.Entries[:limit]
	}
	if len(report.Entries) == 0 {
		return report, tx.Commit(ctx)
	}

	// Limit reads to the days on this page. An upper bound of the next
	// midnight also permits pages that start or end within a JST day.
	from := report.Entries[len(report.Entries)-1].SortAt
	until := report.Entries[0].SortAt.AddDate(0, 0, 1)
	rows, err := tx.Query(ctx, evalLabAuditJobArtifactsSQL, user, from, until, window.AsOf,
		from.Format(time.DateOnly), until.Format(time.DateOnly), filter.JobName)
	if err != nil {
		return EvalLabAuditJobReport{}, err
	}
	defer rows.Close()
	type entryKey struct{ day, job string }
	byKey := make(map[entryKey]*EvalLabAuditJobEntry, len(report.Entries))
	for i := range report.Entries {
		entry := &report.Entries[i]
		byKey[entryKey{entry.BucketDate, entry.JobName}] = entry
	}
	for rows.Next() {
		var key entryKey
		var count int64
		var first, last time.Time
		if err := rows.Scan(&key.day, &key.job, &count, &first, &last); err != nil {
			return EvalLabAuditJobReport{}, err
		}
		if entry := byKey[key]; entry != nil {
			entry.ArtifactState = "observed"
			entry.ArtifactCount = count
			entry.FirstArtifactAt, entry.LastArtifactAt = &first, &last
		}
	}
	if err := rows.Err(); err != nil {
		return EvalLabAuditJobReport{}, err
	}
	rows.Close()
	return report, tx.Commit(ctx)
}

func auditJobDay(at time.Time) time.Time {
	local := at.In(evaluationReportingZone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, evaluationReportingZone)
}

func auditJobEntries(filter EvalLabAuditJobFilter, limit int) []EvalLabAuditJobEntry {
	entries := make([]EvalLabAuditJobEntry, 0, limit)
	for day := auditJobDay(filter.Window.Until).AddDate(0, 0, -1); !day.Before(filter.Window.From); day = day.AddDate(0, 0, -1) {
		if day.After(filter.Window.AsOf) {
			continue
		}
		for _, job := range evalLabAuditJobs {
			if filter.JobName != "" && job.name != filter.JobName {
				continue
			}
			if day.After(filter.AfterExpectedAt) && !filter.AfterExpectedAt.IsZero() ||
				day.Equal(filter.AfterExpectedAt) && job.name <= filter.AfterJobName {
				continue
			}
			entry := EvalLabAuditJobEntry{
				JobName: job.name, BucketDate: day.Format(time.DateOnly), SortAt: day,
				Status: "unknown", EvidenceSource: "derived_artifacts", Observability: "historical_execution_unavailable",
				ArtifactKind: job.artifactKind, ArtifactState: "no_artifacts",
			}
			if job.period > 0 {
				periodSeconds := int64(job.period / time.Second)
				entry.PeriodSeconds = &periodSeconds
				next := filter.Window.AsOf.In(evaluationReportingZone).Truncate(job.period).Add(job.period)
				if job.daily {
					expected := day.Add(3 * time.Hour)
					entry.ExpectedAt = &expected
					next = auditJobDay(filter.Window.AsOf).Add(3 * time.Hour)
					if !next.After(filter.Window.AsOf) {
						next = next.AddDate(0, 0, 1)
					}
				}
				entry.NextExpectedAt = &next
			}
			entries = append(entries, entry)
			if len(entries) == limit {
				return entries
			}
		}
	}
	return entries
}

// These timestamps belong to persisted artifacts or aggregation cutoffs. Some
// history can be overwritten or recorded by another path, and none proves a
// scheduler invocation, its result, or absence of work. Buckets use the
// scheduled JST date for queued Golden runs and the artifact JST date otherwise.
const evalLabAuditJobArtifactsSQL = `
WITH artifacts AS (
	SELECT scheduled_for AS day, 'queue-evaluation-lab-daily' AS job, id::text AS artifact_id, created_at AS artifact_at
	FROM eval_runs
	WHERE user_id=$1 AND run_mode='pinned_daily' AND scheduled_for >= $5::date AND scheduled_for < $6::date
		AND created_at <= $4 AND $7 IN ('', 'queue-evaluation-lab-daily')
	UNION ALL
	SELECT (a.started_at AT TIME ZONE 'Asia/Tokyo')::date, 'process-evaluation-lab-queue',
		concat(a.run_id, ':', a.dataset_item_id, ':', a.attempt), a.started_at
	FROM eval_attempts a
	WHERE a.user_id=$1 AND a.reserved_day >= $5::date AND a.reserved_day < $6::date
		AND a.started_at >= $2 AND a.started_at < $3 AND a.started_at <= $4
		AND $7 IN ('', 'process-evaluation-lab-queue')
	UNION ALL
	SELECT (cutoff.at AT TIME ZONE 'Asia/Tokyo')::date, 'aggregate-production-leading-signals', cutoff.id::text, cutoff.at
	FROM (
		SELECT s.id, s.aggregated_at AS at
		FROM eval_daily_signals s
		WHERE s.user_id=$1 AND s.signal_source='production'
			AND s.aggregated_at >= $2 AND s.aggregated_at < $3 AND s.aggregated_at <= $4
		UNION ALL
		SELECT s.id, h.aggregation_cutoff
		FROM eval_daily_signals s JOIN eval_daily_signal_revisions h ON h.signal_day_id=s.id
		WHERE s.user_id=$1 AND s.signal_source='production'
			AND h.aggregation_cutoff >= $2 AND h.aggregation_cutoff < $3 AND h.aggregation_cutoff <= $4
	) cutoff
	WHERE $7 IN ('', 'aggregate-production-leading-signals')
	UNION ALL
	SELECT (e.at AT TIME ZONE 'Asia/Tokyo')::date, 'deliver-evaluation-lab-alerts', d.id::text, e.at
	FROM eval_lab_alert_deliveries d
	CROSS JOIN LATERAL (VALUES (d.created_at), (d.first_claimed_at), (d.accepted_at)) AS e(at)
	WHERE d.user_id=$1 AND d.created_at < $3 AND e.at >= $2 AND e.at < $3 AND e.at <= $4
		AND $7 IN ('', 'deliver-evaluation-lab-alerts')
	UNION ALL
	SELECT (q.updated_at AT TIME ZONE 'Asia/Tokyo')::date, 'evaluate-d1-shadow', q.id::text, q.updated_at
	FROM sources s JOIN items i ON i.source_id=s.id JOIN item_quality_evaluations q ON q.item_id=i.id
	WHERE s.user_id=$1 AND q.provider='d1' AND q.gate_policy_version='d1-shadow-v1'
		AND q.updated_at >= $2 AND q.updated_at < $3 AND q.updated_at <= $4
		AND $7 IN ('', 'evaluate-d1-shadow')
)
SELECT day::text, job, count(DISTINCT artifact_id), min(artifact_at), max(artifact_at)
FROM artifacts GROUP BY day, job`
