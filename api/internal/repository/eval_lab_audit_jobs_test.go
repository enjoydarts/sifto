package repository

import (
	"context"
	"os"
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
