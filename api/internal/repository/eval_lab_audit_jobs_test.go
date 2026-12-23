package repository

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEvalLabAuditJobEntriesUseJSTBucketAndStableCursor(t *testing.T) {
	start := time.Date(2026, 12, 2, 0, 0, 0, 0, evaluationReportingZone)
	asOf := start.AddDate(0, 0, 1).Add(3 * time.Hour)
	filter := EvalLabAuditJobFilter{Window: EvalLabAuditWindow{
		From: start, Until: start.AddDate(0, 0, 2), AsOf: asOf,
	}}
	page := auditJobEntries(filter, 3)
	if len(page) != 3 || page[0].JobName != auditAggregateJob || page[1].JobName != auditDeliveryJob || page[2].JobName != auditD1ShadowJob {
		t.Fatalf("unexpected first page: %+v", page)
	}
	daily, periodic, event := page[0], page[1], page[2]
	if daily.ExpectedAt == nil || !daily.ExpectedAt.Equal(asOf) || daily.NextExpectedAt == nil || !daily.NextExpectedAt.Equal(asOf.AddDate(0, 0, 1)) {
		t.Fatalf("unexpected daily schedule: %+v", daily)
	}
	if periodic.ExpectedAt != nil || periodic.NextExpectedAt == nil || !periodic.NextExpectedAt.Equal(asOf.Add(5*time.Minute)) {
		t.Fatalf("unexpected periodic schedule for daily bucket: %+v", periodic)
	}
	if event.ExpectedAt != nil || event.NextExpectedAt != nil || event.ActualStartedAt != nil || event.Status != "unknown" ||
		event.ArtifactState != "no_artifacts" || event.LastSuccess != nil {
		t.Fatalf("event-driven row implied a schedule or execution: %+v", event)
	}
	filter.AfterExpectedAt, filter.AfterJobName = event.SortAt.UTC(), event.JobName
	page = auditJobEntries(filter, 3)
	if len(page) != 3 || page[0].JobName != auditProcessJob || page[1].JobName != auditQueueJob || page[2].JobName != auditAggregateJob ||
		!page[2].SortAt.Equal(start) {
		t.Fatalf("unexpected continuation: %+v", page)
	}
}

func TestEvalLabAuditJobsAggregateArtifactsWithoutInferringJobStatus(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	fixture := func() (user, item string) {
		t.Helper()
		user, source, item := uuid.NewString(), uuid.NewString(), uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, user, user+"@eval-lab-job-audit.test"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
		if _, err := pool.Exec(ctx, `INSERT INTO sources(id,user_id,url,type,title) VALUES($1,$2,$3,'rss','Fixture')`, source, user, "https://eval-lab-job-audit.test/feed/"+source); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO items(id,source_id,url,status) VALUES($1,$2,$3,'fetched')`, item, source, "https://eval-lab-job-audit.test/item/"+item); err != nil {
			t.Fatal(err)
		}
		return user, item
	}
	user, item := fixture()
	anotherUser, anotherItem := fixture()

	day := time.Date(2026, 12, 2, 0, 0, 0, 0, evaluationReportingZone)
	asOf := day.Add(12 * time.Hour)
	before := day.Add(3 * time.Hour)
	after := asOf.Add(time.Hour)
	seedEvaluation := func(item, policy string, at time.Time, attempt int) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO item_quality_evaluations
			(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,confidence_threshold,gate_policy_version,decision,created_at,updated_at)
			VALUES($1,'facts',$2,'d1','test-model','test-model',.8,.8,$3,'accepted',$4,$4)`, item, attempt, policy, at); err != nil {
			t.Fatal(err)
		}
	}
	seedEvaluation(item, "d1-shadow-v1", before, 0)
	seedEvaluation(item, "d1-conditional-gate-v1", before, 1)
	seedEvaluation(item, "d1-shadow-v1", after, 2)
	seedEvaluation(anotherItem, "d1-shadow-v1", before, 0)

	seedSignal := func(owner string, signalDay time.Time, cutoff time.Time) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO eval_daily_signals
			(user_id,signal_source,local_date,evaluation_type,provider,model_id,comparison_fingerprint,aggregated_at)
			VALUES($1,'production',$2::date,'facts','d1','test-model','test-fingerprint',$3)
			RETURNING id::text`, owner, signalDay.Format(time.DateOnly), cutoff).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	signalID := seedSignal(user, day.AddDate(0, 0, -1), after)
	if _, err := pool.Exec(ctx, `INSERT INTO eval_daily_signal_revisions(signal_day_id,revision,aggregation_cutoff,snapshot)
		VALUES($1,1,$2,'{}')`, signalID, before); err != nil {
		t.Fatal(err)
	}
	seedSignal(anotherUser, day.AddDate(0, 0, -1), before)
	if _, err := pool.Exec(ctx, `INSERT INTO eval_lab_alert_deliveries
		(user_id,scope,alert_id,channel,snapshot,status,created_at,first_claimed_at,accepted_at)
		VALUES ($1,'golden_drift',$2,'email','{}','accepted',$3,$4,$5)`, user, uuid.NewString(), before, before.Add(time.Minute), before.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	repo := NewEvalLabAuditJobRepo(pool)
	report, err := repo.AuditJobs(ctx, user, EvalLabAuditJobFilter{
		Window: EvalLabAuditWindow{From: day, Until: day.AddDate(0, 0, 1), AsOf: asOf},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Entries) != 5 || report.Truncated {
		t.Fatalf("unexpected jobs: %+v", report)
	}
	entries := make(map[string]EvalLabAuditJobEntry, len(report.Entries))
	for _, entry := range report.Entries {
		entries[entry.JobName] = entry
		if entry.Status != "unknown" || entry.LastSuccess != nil || entry.LastAttempt != nil ||
			entry.SucceededTargets != nil || entry.ActualStartedAt != nil || entry.ActualFinishedAt != nil {
			t.Fatalf("artifact was treated as a job execution result: %+v", entry)
		}
	}
	for _, name := range []string{auditAggregateJob, auditD1ShadowJob, auditDeliveryJob} {
		entry := entries[name]
		if entry.ArtifactState != "observed" || entry.ArtifactCount != 1 || entry.FirstArtifactAt == nil || !entry.FirstArtifactAt.Equal(before) {
			t.Errorf("%s should have one pre-cutoff owned artifact: %+v", name, entry)
		}
	}
	if entry := entries[auditDeliveryJob]; entry.LastArtifactAt == nil || !entry.LastArtifactAt.Equal(before.Add(2*time.Minute)) {
		t.Errorf("accepted provider timestamp should be evidence only: %+v", entry)
	}
	if entry := entries[auditQueueJob]; entry.ArtifactState != "no_artifacts" || entry.ArtifactCount != 0 || entry.FirstArtifactAt != nil {
		t.Errorf("artifact absence should stay visible independently of job status: %+v", entry)
	}
}

func TestEvalLabAuditJobObservationsRespectSnapshotAndTenant(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	owner, outsider := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2),($3,$4)`,
		owner, owner+"@eval-lab-observation.test", outsider, outsider+"@eval-lab-observation.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, owner, outsider)
	})
	day := auditJobDay(time.Now())
	slot := day.Add(3 * time.Hour)
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, err := pool.Exec(ctx, `INSERT INTO eval_lab_job_observations
		(user_id,job_name,scheduled_slot,run_key,attempt,started_at,finished_at,status,planned_targets,
		 processed_targets,succeeded_targets,failed_targets,error_codes)
		VALUES ($1,$3,$5,$4,0,$5,$5,'failed',1,1,0,1,ARRAY['queue_daily_failed']),
		       ($1,$3,$5,$4,1,$5+interval '1 minute',$5+interval '2 minutes','noop',0,0,0,0,'{}'),
		       ($2,$6,$5,$4,0,$5,$5,'succeeded',1,1,1,0,'{}')`,
		owner, outsider, auditQueueJob, key, slot, auditAggregateJob); err != nil {
		t.Fatal(err)
	}

	repo := NewEvalLabAuditJobRepo(pool)
	filter := EvalLabAuditJobFilter{Window: EvalLabAuditWindow{From: day, Until: day.AddDate(0, 0, 1),
		AsOf: slot.Add(90 * time.Second)}, Status: "running", Limit: 1}
	report, err := repo.AuditJobs(ctx, owner, filter)
	if err != nil || len(report.Entries) != 1 {
		t.Fatalf("query at active retry: %+v, %v", report, err)
	}
	entry := report.Entries[0]
	if entry.JobName != auditQueueJob || entry.Status != "running" || entry.ActualFinishedAt != nil ||
		entry.ProcessedTargets != nil || entry.RetryCount == nil || *entry.RetryCount != 1 {
		t.Fatalf("finish after as_of leaked or retry was hidden: %+v", entry)
	}

	filter.Window.AsOf = slot.Add(time.Hour)
	filter.Status = "noop"
	report, err = repo.AuditJobs(ctx, owner, filter)
	if err != nil || len(report.Entries) != 1 || report.Truncated {
		t.Fatalf("filtered no-op query: %+v, %v", report, err)
	}
	entry = report.Entries[0]
	if entry.EvidenceSource != "job_observations" || entry.ObservationStatus != "recorded" || entry.RunExecutionStatus != "unknown" ||
		entry.ExpiredObservations == nil || *entry.ExpiredObservations != 0 || entry.AttemptCount == nil || *entry.AttemptCount != 2 ||
		entry.ErrorCodeCounts == nil || (*entry.ErrorCodeCounts)["queue_daily_failed"] != 1 ||
		entry.ProcessedTargets == nil || *entry.ProcessedTargets != 0 {
		t.Fatalf("no-op did not preserve retry evidence: %+v", entry)
	}
	filter.Status = "succeeded"
	report, err = repo.AuditJobs(ctx, owner, filter)
	if err != nil || len(report.Entries) != 0 {
		t.Fatalf("different tenant influenced job filter: %+v, %v", report, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO eval_lab_job_observations
		(user_id,job_name,scheduled_slot,run_key,attempt,started_at,finished_at,status,planned_targets,
		 processed_targets,succeeded_targets,failed_targets,error_codes)
		VALUES ($1,$2,$4,$3,0,$4,$4,'partial',3,3,2,1,ARRAY['change_detection_failed']),
		       ($1,$5,NULL,$3,0,$4,NULL,'running',1,0,0,0,'{}')`,
		owner, auditAggregateJob, key, slot, auditD1ShadowJob); err != nil {
		t.Fatal(err)
	}
	filter.Status = "expired"
	report, err = repo.AuditJobs(ctx, owner, filter)
	if err != nil || len(report.Entries) != 1 || report.Entries[0].JobName != auditD1ShadowJob ||
		report.Entries[0].FailedTargets != nil || report.Entries[0].Status != "expired" ||
		report.Entries[0].ObservationStatus != "stale_receipt" || report.Entries[0].RunExecutionStatus != "unknown" ||
		report.Entries[0].ExpiredObservations == nil || *report.Entries[0].ExpiredObservations != 1 {
		t.Fatalf("unfinished attempt should expire without proving failure: %+v, %v", report, err)
	}
	health, err := NewEvalLabAuditHealthRepo(pool).AuditHealth(ctx, owner, EvalLabAuditWindow{
		From: day.AddDate(0, 0, -1), Until: day.AddDate(0, 0, 1), AsOf: filter.Window.AsOf,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range health.Checks {
		if check.Key == "job_execution" {
			e, ok := check.Evidence.(evalLabJobHealthEvidence)
			if check.Status != "warning" || !ok || e.PartialOrFailedJobDays != 1 || e.ExpiredObservations != 1 ||
				e.ErrorCodeCounts["change_detection_failed"] != 1 || !slices.Contains(check.ReasonCodes, "job_partial_or_failed") ||
				!slices.Contains(check.ReasonCodes, "job_observation_expired") {
				t.Fatalf("aggregate failure was not tied to the preceding reporting day: %+v", check)
			}
			return
		}
	}
	t.Fatal("missing job execution health check")

}
