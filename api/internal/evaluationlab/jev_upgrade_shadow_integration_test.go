package evaluationlab

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestJevUpgradeShadowCampaign(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL must identify a disposable local database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := Store{DB: db}
	repo := repository.NewJevShadowRepo(db)
	readerConfig := db.Config()
	readerConfig.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	readerPool, err := pgxpool.NewWithConfig(ctx, readerConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer readerPool.Close()
	readRepo := repository.NewJevShadowRepo(readerPool)
	var readOnly string
	if err := readerPool.QueryRow(ctx, `SHOW default_transaction_read_only`).Scan(&readOnly); err != nil || readOnly != "on" {
		t.Fatalf("shadow report pool is not read-only: %q %v", readOnly, err)
	}
	user := uuid.NewString()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, user, user+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		db.Exec(context.Background(), `DELETE FROM llm_usage_logs WHERE user_id=$1`, user)
		if _, err := db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user); err != nil {
			t.Error(err)
		}
	}()
	now := time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)
	if report, err := repo.Report(ctx, user, now); err != nil || report.Status != "idle" {
		t.Fatalf("idle report: %+v %v", report, err)
	}
	if report, err := readRepo.Report(ctx, user, now); err != nil || report.Status != "idle" {
		t.Fatalf("read-only pool idle report: %+v %v", report, err)
	}
	dataset, err := store.CreateDataset(ctx, user, DatasetInput{Name: "Shadow fixture", EvaluationType: "faithfulness"})
	if err != nil {
		t.Fatal(err)
	}
	version, err := store.CreateVersion(ctx, user, dataset["id"].(string), "")
	if err != nil {
		t.Fatal(err)
	}
	versionID := version["id"].(string)
	items := make([]ItemInput, 50)
	for i := range items {
		text := fmt.Sprintf("Fixed source fact %d", i)
		items[i] = ItemInput{CaseKey: fmt.Sprintf("shadow-%02d", i), SourceSnapshot: text, FactsSnapshot: []string{text}, CandidateSnapshot: text, ExpectedTruth: "supported", ExpectedAction: "pass", Severity: "normal", ExpectedReason: "Same fixed input", Origin: "synthetic"}
	}
	written, err := store.WriteItems(ctx, user, versionID, "", items, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range written {
		if _, err := store.Approve(ctx, user, item["id"].(string)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SetVersionStatus(ctx, user, versionID, "published"); err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, model := range []string{"jev-1.14.0", "jev-1.16.0"} {
		target, err := store.SaveTarget(ctx, user, "", TargetInput{Name: model, Provider: "jev", ModelID: model, EvaluationType: "faithfulness", Config: TargetConfigInput{EvalLabTarget: service.EvalLabTarget{MaxOutputTokens: 512}}, Enabled: true, Approve: true})
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, target["id"].(string))
	}
	queued, err := store.Queue(ctx, user, RunInput{DatasetVersionID: versionID, TargetVersionIDs: targets, RunMode: "candidate_compare", RequestID: "shadow-integration"}, localDay(now))
	if err != nil {
		t.Fatal(err)
	}
	runs := queued["runs"].([]Document)
	ref, cand := runs[0]["id"].(string), runs[1]["id"].(string)
	if _, err := repo.Start(ctx, user, ref, cand, now); !errors.Is(err, repository.ErrJevShadowConflict) {
		t.Fatalf("queued pair allowed: %v", err)
	}
	// Simulate terminal provider observations while retaining actual queue manifests.
	for i, run := range []string{ref, cand} {
		model := []string{"jev-1.14.0", "jev-1.16.0"}[i]
		if _, err := db.Exec(ctx, `UPDATE eval_run_results SET status='pass', observation=jsonb_build_object('returned_model_id',$2::text) WHERE run_id=$1`, run, model); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `UPDATE eval_runs SET status='completed',valid_count=50,pass_count=50 WHERE id=$1`, run); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.Start(ctx, user, cand, ref, now); !errors.Is(err, repository.ErrJevShadowConflict) {
		t.Fatalf("reversed model IDs accepted: %v", err)
	}
	campaign, err := repo.Start(ctx, user, ref, cand, now)
	if err != nil {
		t.Fatal(err)
	}
	if campaign.StartAt.In(time.FixedZone("JST", 9*3600)).Format(time.DateOnly) != "2026-12-19" || campaign.EndAt.Sub(campaign.StartAt) != 7*24*time.Hour {
		t.Fatalf("incorrect observation window: %+v", campaign)
	}
	if report, err := readRepo.Report(ctx, user, now); err != nil || report.Status != "scheduled" || report.Campaign == nil {
		t.Fatalf("read-only pool scheduled report: %+v %v", report, err)
	}
	otherTenant, err := readRepo.Report(ctx, uuid.NewString(), now)
	if err != nil || otherTenant.Status != "idle" || otherTenant.Campaign != nil {
		t.Fatalf("other tenant received campaign data: %+v %v", otherTenant, err)
	}
	if _, err := repo.Start(ctx, user, ref, cand, now); !errors.Is(err, repository.ErrJevShadowConflict) {
		t.Fatalf("overlapping campaign accepted: %v", err)
	}
	var source string
	if err := db.QueryRow(ctx, `INSERT INTO sources(user_id,url,type) VALUES($1,$2,'manual') RETURNING id::text`, user, "https://example.invalid/"+user).Scan(&source); err != nil {
		t.Fatal(err)
	}
	articleIDs := make([]string, 2)
	for i := range articleIDs {
		if err := db.QueryRow(ctx, `INSERT INTO items(source_id,url) VALUES($1,$2) RETURNING id::text`, source, fmt.Sprintf("https://example.invalid/%s/%d", user, i)).Scan(&articleIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	old := repository.JevShadowOutcome{Model: "jev-1.14.0", Decision: "accepted", Dimensions: map[string]repository.JevShadowDimension{"facts_support": {Score: .75, Confidence: .8}}}
	if id, err := repo.Reserve(ctx, user, articleIDs[0], "faithfulness", "trigger-0", "hash-0", 0, old, now); err != nil || id != "" {
		t.Fatalf("premature reservation: %q %v", id, err)
	}
	at := campaign.StartAt.Add(time.Minute)
	// Two production articles racing for the same hour can reserve only one slot.
	ids := make([]string, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range articleIDs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ids[i], errs[i] = repo.Reserve(ctx, user, articleIDs[i], "faithfulness", fmt.Sprintf("trigger-%d", i), fmt.Sprintf("hash-%d", i), 0, old, at)
		}(i)
	}
	wg.Wait()
	winner := ""
	for i, id := range ids {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if id != "" {
			if winner != "" {
				t.Fatal("hourly limit violated")
			}
			winner = id
		}
	}
	if winner == "" {
		t.Fatal("no reservation")
	}
	if claimed, err := repo.Claim(ctx, user, winner, at); err != nil || !claimed {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if claimed, err := repo.Claim(ctx, user, winner, at); err != nil || claimed {
		t.Fatalf("duplicate claim: %v %v", claimed, err)
	}
	newResult := repository.JevShadowOutcome{Model: "jev-1.16.0", Decision: "escalated", Dimensions: map[string]repository.JevShadowDimension{"facts_support": {Score: .5, Confidence: .9}}, RequestAttempted: true, InputTokens: 100, EstimatedCostUSD: .0000021, PricingSource: "mock"}
	for i := 0; i < 2; i++ {
		if err := repo.Complete(ctx, user, winner, newResult); err != nil {
			t.Fatal(err)
		}
	}
	report, err := readRepo.Report(ctx, user, at)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "running" || len(report.Days) != 7 || report.Totals.Pairs != 1 || report.Reversals["reference_only"] != 1 || len(report.Criteria) != 1 || report.Criteria[0].CandidateScoreMean != .5 {
		t.Fatalf("unexpected report: %+v", report)
	}
	failureID, err := repo.Reserve(ctx, user, articleIDs[0], "facts", "failure-trigger", "failure-hash", 0, old, at)
	if err != nil || failureID == "" {
		t.Fatalf("failure sample reserve: %q %v", failureID, err)
	}
	if claimed, err := repo.Claim(ctx, user, failureID, at); err != nil || !claimed {
		t.Fatalf("failure claim: %v %v", claimed, err)
	}
	failed := repository.JevShadowOutcome{Decision: "error", ErrorKind: "http_error", ErrorCode: "shadow_rate_limited", RequestAttempted: true}
	if err := repo.Complete(ctx, user, failureID, failed); err != nil {
		t.Fatal(err)
	}
	report, err = readRepo.Report(ctx, user, at)
	if err != nil || report.Totals.Errors != 1 || len(report.ErrorCounts) != 1 || report.ErrorCounts[0].Code != "shadow_rate_limited" || report.ErrorCounts[0].Kind != "facts" || report.ErrorCounts[0].Count != 1 {
		t.Fatalf("classified failure not persisted or reported: %+v %v", report, err)
	}
	completed, err := readRepo.Report(ctx, user, campaign.EndAt)
	if err != nil || completed.Status != "completed" {
		t.Fatalf("read-only pool completed report: %+v %v", completed, err)
	}
	var usage int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM llm_usage_logs WHERE user_id=$1 AND execution_scope='evaluation_lab' AND requested_model='jev-1.16.0'`, user).Scan(&usage); err != nil || usage != 2 {
		t.Fatalf("usage logs: %d %v", usage, err)
	}
	if err := repo.Stop(ctx, user, at); err != nil {
		t.Fatal(err)
	}
	stopped, err := readRepo.Report(ctx, user, at)
	if err != nil || stopped.Status != "stopped" || stopped.Campaign == nil || stopped.Campaign.StoppedAt == nil {
		t.Fatalf("read-only pool stopped report: %+v %v", stopped, err)
	}
	if id, err := repo.Reserve(ctx, user, articleIDs[1], "facts", "trigger-new", "hash-new", 0, old, at); err != nil || id != "" {
		t.Fatalf("reservation after stop: %q %v", id, err)
	}
}
