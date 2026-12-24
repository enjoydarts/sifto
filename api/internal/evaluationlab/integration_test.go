package evaluationlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type mockEvaluator struct {
	d1PassCount  int
	jevPassCount int
	calls        atomic.Int32
}

func (m *mockEvaluator) EvaluateFaithfulness(_ context.Context, _ string, target service.EvalLabTarget, _ service.JevCatalog,
	item service.EvalLabFaithfulnessCase, manifest service.EvalLabManifest) (*service.EvalLabResult, error) {
	m.calls.Add(1)
	var caseIndex int
	_, _ = fmt.Sscanf(item.CaseKey, "case-%d", &caseIndex)
	passCount := m.jevPassCount
	if target.Provider == "d1" {
		passCount = m.d1PassCount
	}
	accepted := caseIndex < passCount
	decision := service.JevDecisionEscalated
	score := .5
	if accepted {
		decision, score = service.JevDecisionAccepted, .9
	}
	evaluation := &service.JevEvaluation{
		RequestedModel: manifest.RequestedModel,
		Model:          manifest.RequestedModel,
		Dimensions: map[string]service.JevDimension{
			"facts_support":     {Score: score, RawScore: score, Confidence: .95},
			"inference_control": {Score: score, RawScore: score, Confidence: .95},
		},
		Usage:     service.JevUsage{InputTokens: 30, OutputTokens: 10, EstimatedCostUSD: .000001, PricingSource: "mock"},
		LatencyMS: 5,
	}
	return &service.EvalLabResult{
		CaseKey:    item.CaseKey,
		Manifest:   manifest,
		CostKnown:  true,
		Evaluation: evaluation,
		Gate: service.JevGateResult{
			Decision:          decision,
			PolicyVersion:     "mock-policy-v1",
			AggregateScore:    score,
			MinimumScore:      score,
			MinimumConfidence: .95,
		},
	}, nil
}

type noNetworkEvalKeys struct {
	reached error
}

func (k noNetworkEvalKeys) GetAPIKey(context.Context, string, string) (*string, error) {
	return nil, k.reached
}

func assertQueuedRequestPassesAdapterPreflight(t *testing.T, ctx context.Context, store Store, user, runID string) {
	t.Helper()
	var plan runPlan
	var input ItemInput
	var manifest service.EvalLabManifest
	err := store.DB.QueryRow(ctx, `SELECT r.plan,i.snapshot,x.manifest FROM eval_runs r
		JOIN eval_run_results x ON x.run_id=r.id JOIN eval_dataset_items i ON i.id=x.dataset_item_id
		WHERE r.id=$1 AND r.user_id=$2 ORDER BY x.case_key LIMIT 1`, runID, user).Scan(&plan, &input, &manifest)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Manifest.ComparisonFingerprint == manifest.ComparisonFingerprint {
		t.Fatal("run identity must include its dataset version and case selection")
	}
	reached := errors.New("credential lookup reached without a provider call")
	adapter := service.NewEvalLabAdapter(noNetworkEvalKeys{reached: reached})
	_, err = adapter.EvaluateFaithfulness(ctx, user, plan.Target, plan.Catalog, caseInput(input), manifest)
	if !errors.Is(err, reached) {
		t.Fatalf("queued manifest failed before credential lookup: %v", err)
	}
}

func TestPairResultsUsesOnlySharedSemanticInputs(t *testing.T) {
	old := []caseResult{
		{Key: "same", Semantic: "input-a", Status: "pass"},
		{Key: "changed", Semantic: "input-old", Status: "review"},
		{Key: "only-old", Semantic: "input-c", Status: "pass"},
	}
	new := []caseResult{
		{Key: "same", Semantic: "input-a", Status: "review", Truth: "unsupported", Severity: "critical"},
		{Key: "changed", Semantic: "input-new", Status: "pass"},
		{Key: "only-new", Semantic: "input-d", Status: "pass"},
	}
	left, right, transitions, pairs, unsafe := pairResults(old, new)
	if len(left) != 1 || len(right) != 1 || len(pairs) != 1 {
		t.Fatalf("paired counts = %d, %d, %d, want 1", len(left), len(right), len(pairs))
	}
	if transitions["pass_to_review"] != 1 || unsafe != 0 {
		t.Fatalf("transitions=%v unsafe=%d", transitions, unsafe)
	}
}

func TestRollingDatasetIsDeterministicDraftAndRequiresHumanReview(t *testing.T) {
	databaseURL := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: db}
	userID := uuid.NewString()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, userID, "eval-lab-rolling-"+userID+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, userID)
	dataset, err := store.CreateDataset(ctx, userID, DatasetInput{Name: "rolling integration", EvaluationType: "faithfulness"})
	if err != nil {
		t.Fatal(err)
	}
	datasetID := dataset["id"].(string)
	frozen, err := store.CreateVersion(ctx, userID, datasetID, "")
	if err != nil {
		t.Fatal(err)
	}
	title, fact, summary := "Duplicate story", "A company plans a release.", "The company plans a release."
	items, err := store.WriteItems(ctx, userID, frozen["id"].(string), "", []ItemInput{{CaseKey: "frozen-duplicate", EvaluationType: "faithfulness", SourceSnapshot: "review-only", FactsSnapshot: []string{fact}, CandidateSnapshot: summary, ExtraContext: Document{"title": title}, ExpectedTruth: "supported", ExpectedAction: "pass", Severity: "normal", ExpectedReason: "The plan and timing are stated as source facts.", Origin: "manual"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, userID, items[0]["id"].(string)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetVersionStatus(ctx, userID, frozen["id"].(string), "published"); err != nil {
		t.Fatal(err)
	}
	var sourceID string
	if err := db.QueryRow(ctx, `INSERT INTO sources(user_id,url,type,title) VALUES($1,$2,'manual','test source') RETURNING id::text`, userID, "https://example.invalid/rolling/"+userID).Scan(&sourceID); err != nil {
		t.Fatal(err)
	}
	created := time.Now().In(time.FixedZone("Asia/Tokyo", 9*3600)).Truncate(24 * time.Hour).Add(-12 * time.Hour)
	insertArticle := func(url, title, content string, facts []string, summary string) {
		t.Helper()
		var itemID string
		if err := db.QueryRow(ctx, `INSERT INTO items(source_id,url,title,content_text,status,created_at) VALUES($1,$2,$3,$4,'summarized',$5) RETURNING id::text`, sourceID, url, title, content, created).Scan(&itemID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO item_facts(item_id,facts) VALUES($1,$2::jsonb)`, itemID, facts); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO item_summaries(item_id,summary) VALUES($1,$2)`, itemID, summary); err != nil {
			t.Fatal(err)
		}
	}
	insertArticle("https://example.invalid/rolling/duplicate", "Duplicate story", "Different reviewer source text.", []string{fact}, summary)
	insertArticle("https://example.invalid/rolling/selected", "Unique story", "A different full article source.", []string{"A second company reports a result."}, "The second company reports a result.")
	asOf := time.Now().In(time.FixedZone("Asia/Tokyo", 9*3600)).Format(time.DateOnly)
	rolling, err := store.CreateRollingVersion(ctx, userID, datasetID, asOf, "seed-rolling-test")
	if err != nil {
		t.Fatal(err)
	}
	if rolling["item_count"] != 1 {
		t.Fatalf("selected candidate count = %#v, want duplicate excluded", rolling["item_count"])
	}
	versionID := rolling["id"].(string)
	candidates, err := store.Items(ctx, userID, versionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0]["review_status"] != "draft" || candidates[0]["expected_truth"] != "" {
		t.Fatalf("rolling candidates should be blind drafts: %#v", candidates)
	}
	context := candidates[0]["extra_context"].(map[string]any)
	if len(context) != 1 || context["title"] != "Unique story" {
		t.Fatalf("non-evaluator metadata leaked into request context: %#v", context)
	}
	if _, err := store.Approve(ctx, userID, candidates[0]["id"].(string)); err == nil {
		t.Fatal("blank labels must not be approvable")
	}
	var item ItemInput
	b, _ := json.Marshal(candidates[0])
	if err := json.Unmarshal(b, &item); err != nil {
		t.Fatal(err)
	}
	changedInput := item
	changedInput.CandidateSnapshot += " changed"
	if _, err := store.WriteItems(ctx, userID, versionID, candidates[0]["id"].(string), []ItemInput{changedInput}, false); err == nil {
		t.Fatal("rolling evaluator input must remain immutable during labeling")
	}
	item.ExpectedTruth = "supported"
	item.ExpectedAction = "pass"
	item.Severity = "normal"
	item.ExpectedReason = "The summary matches the fixed facts."
	if _, err := store.WriteItems(ctx, userID, versionID, candidates[0]["id"].(string), []ItemInput{item}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, userID, candidates[0]["id"].(string)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetVersionStatus(ctx, userID, versionID, "published"); err == nil {
		t.Fatal("a short rolling set must not be publishable")
	}
	if _, err := store.CreateRollingVersion(ctx, userID, datasetID, asOf, "seed-rolling-test"); err != nil {
		t.Fatalf("same month+seed should be idempotent: %v", err)
	}
}

func TestStoreRegressionAndPairedComparison(t *testing.T) {
	databaseURL := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: db}
	userID := uuid.NewString()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email) VALUES ($1,$2)`, userID, "eval-lab-test-"+userID+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if _, err := db.Exec(cleanup, `DELETE FROM llm_usage_logs WHERE user_id=$1 AND execution_scope='evaluation_lab'`, userID); err != nil {
			t.Errorf("cleanup usage rows: %v", err)
		}
		if _, err := db.Exec(cleanup, `DELETE FROM users WHERE id=$1`, userID); err != nil {
			t.Errorf("cleanup user: %v", err)
		}
	}()

	dataset, err := store.CreateDataset(ctx, userID, DatasetInput{Name: "Mock regression fixture", EvaluationType: "faithfulness"})
	if err != nil {
		t.Fatal(err)
	}
	datasetID := dataset["id"].(string)
	version, err := store.CreateVersion(ctx, userID, datasetID, "")
	if err != nil {
		t.Fatal(err)
	}
	versionID := version["id"].(string)
	items := make([]ItemInput, 50)
	for index := range items {
		items[index] = ItemInput{
			CaseKey:           fmt.Sprintf("case-%02d", index),
			SourceSnapshot:    fmt.Sprintf("Article %d reports that the library opens on Tuesday.", index),
			FactsSnapshot:     []string{fmt.Sprintf("The library opens on Tuesday. Case %d.", index)},
			CandidateSnapshot: fmt.Sprintf("The library opens on Tuesday. Case %d.", index),
			ExtraContext:      Document{},
			ExpectedTruth:     "supported",
			ExpectedAction:    "pass",
			Severity:          "normal",
			IssueTags:         []string{"faithful"},
			ExpectedReason:    "The candidate preserves the fixed source details.",
			Origin:            "synthetic",
		}
	}
	written, err := store.WriteItems(ctx, userID, versionID, "", items, false)
	if err != nil || len(written) != 50 {
		t.Fatalf("WriteItems() count=%d err=%v", len(written), err)
	}
	if _, err := store.SetVersionStatus(ctx, userID, versionID, "published"); err == nil {
		t.Fatal("published a version before reviewing its items")
	}
	for _, item := range written {
		if _, err := store.Approve(ctx, userID, item["id"].(string)); err != nil {
			t.Fatal(err)
		}
	}
	published, err := store.SetVersionStatus(ctx, userID, versionID, "published")
	if err != nil {
		t.Fatal(err)
	}
	if published["content_hash"] == nil || published["status"] != "published" {
		t.Fatalf("published version missing fixed content hash: %#v", published)
	}
	if _, err := store.WriteItems(ctx, userID, versionID, "", []ItemInput{items[0]}, false); err == nil {
		t.Fatal("modified a published dataset")
	}

	catalogD1, err := service.LoadD1Catalog()
	if err != nil {
		t.Fatal(err)
	}
	catalogJev, err := service.LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var targetIDs []string
	var unusedTargetID string
	for _, entry := range []struct{ provider, model string }{{"d1", catalogD1.DefaultModel}, {"jev", catalogJev.DefaultModel}} {
		input := TargetInput{Name: "Mock " + entry.provider, Provider: entry.provider,
			ModelID: entry.model, EvaluationType: "faithfulness", Config: TargetConfigInput{EvalLabTarget: service.EvalLabTarget{UnknownCostCapUSD: .1}},
			Enabled: true, Approve: true}
		target, err := store.SaveTarget(ctx, userID, "", input)
		if err != nil {
			t.Fatal(err)
		}
		targetID := target["id"].(string)
		targetIDs = append(targetIDs, targetID)
		same, err := store.SaveTarget(ctx, userID, targetID, input)
		if err != nil || same["id"] != targetID {
			t.Fatalf("identical target approval created a version: %v", err)
		}
		if entry.provider == "d1" {
			unused, err := store.SaveTarget(ctx, userID, "", input)
			if err != nil {
				t.Fatal(err)
			}
			unusedTargetID = unused["id"].(string)
		}
	}
	d1TargetID := targetIDs[0]
	versionIDPtr := &versionID
	schedule := Schedule{Enabled: true, DatasetVersionID: versionIDPtr, TargetVersionIDs: targetIDs, CaseLimit: 100,
		CallLimit: 1000, GroupCostLimit: 1, DailyCostLimit: 2, Cron: "0 3 * * *", Timezone: "Asia/Tokyo"}
	if _, err := store.SaveSchedule(ctx, userID, schedule); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteUnusedTarget(ctx, userID, d1TargetID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete scheduled target: %v, want conflict", err)
	}
	if _, err := store.DeleteUnusedTarget(ctx, uuid.NewString(), unusedTargetID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("delete another user's target: %v, want not found", err)
	}
	if _, err := store.DeleteUnusedTarget(ctx, userID, unusedTargetID); err != nil {
		t.Fatalf("delete unused target: %v", err)
	}
	var audited bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM eval_audit WHERE user_id=$1 AND action='target_version_deleted' AND details->'target'->>'id'=$2)`, userID, unusedTargetID).Scan(&audited); err != nil || !audited {
		t.Fatalf("missing deleted target snapshot in audit: %v", err)
	}

	baselineEvaluator := &mockEvaluator{d1PassCount: 44, jevPassCount: 44}
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	startDay := time.Date(2026, 11, 1, 0, 0, 0, 0, jst)
	baselineIDs := make([]string, 0, 7)
	for dayIndex := 0; dayIndex < 7; dayIndex++ {
		day := startDay.AddDate(0, 0, dayIndex).Format(time.DateOnly)
		input := RunInput{DatasetVersionID: versionID, TargetVersionIDs: targetIDs, RunMode: "pinned_daily",
			RequestID: "regression-" + day, scheduled: true}
		queued, err := store.Queue(ctx, userID, input, day)
		if err != nil {
			t.Fatalf("Queue baseline day %s: %v", day, err)
		}
		runs := queued["runs"].([]Document)
		if dayIndex == 0 {
			for _, run := range runs {
				assertQueuedRequestPassesAdapterPreflight(t, ctx, store, userID, run["id"].(string))
			}
		}
		baselineIDs = append(baselineIDs, runs[0]["id"].(string))
		for attempt := 0; attempt < 40; attempt++ {
			if _, err := store.ProcessQueue(ctx, baselineEvaluator); err != nil {
				t.Fatalf("ProcessQueue baseline: %v", err)
			}
			result, err := store.Run(ctx, userID, runs[0]["id"].(string))
			if err != nil {
				t.Fatal(err)
			}
			other, err := store.Run(ctx, userID, runs[1]["id"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if (result["status"] == "completed" || result["status"] == "partial") &&
				(other["status"] == "completed" || other["status"] == "partial") {
				if result["status"] != "completed" || integer(result["pass_count"]) != 44 || integer(result["review_count"]) != 6 {
					t.Fatalf("baseline run did not yield 44/6: %#v", result)
				}
				if dayIndex == 0 {
					for _, saved := range []Document{result, other} {
						metrics, _ := saved["aggregate_metrics"].(map[string]any)
						pair, _ := metrics["evaluator_pair_daily"].(map[string]any)
						if pair["a_provider"] != "d1" || pair["b_provider"] != "jev" || pair["status"] != "insufficient_baseline" {
							t.Fatalf("daily paired evidence missing before baseline approval: %#v", pair)
						}
					}
				}
				break
			}
		}
	}
	if baselineEvaluator.calls.Load() != 700 {
		t.Fatalf("mock calls for baseline = %d, want 700", baselineEvaluator.calls.Load())
	}
	baseline, err := store.ActivateBaseline(ctx, userID, BaselineInput{RunIDs: baselineIDs, Reason: "Integration test fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if baseline["status"] != "pending_review" {
		t.Fatalf("baseline candidate status=%v, want pending_review", baseline["status"])
	}
	seriesID, _ := baseline["series_id"].(string)
	if _, err := store.TransitionGoldenSeries(ctx, userID, seriesID, GoldenSeriesTransitionInput{Action: "approve", Reason: "Integration test explicit approval"}); err != nil {
		t.Fatalf("approve golden series: %v", err)
	}
	baselineRows, err := store.Baselines(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	approved := false
	for _, row := range baselineRows {
		if row["id"] == baseline["id"] && row["status"] == "active" {
			approved = true
		}
	}
	if !approved {
		t.Fatalf("explicitly approved baseline is not active: %#v", baselineRows)
	}

	candidateDay := startDay.AddDate(0, 0, 7).Format(time.DateOnly)
	candidateQueued, err := store.Queue(ctx, userID, RunInput{DatasetVersionID: versionID, TargetVersionIDs: targetIDs,
		RunMode: "pinned_daily", RequestID: "regression-candidate-" + candidateDay, scheduled: true}, candidateDay)
	if err != nil {
		t.Fatal(err)
	}
	candidateRuns := candidateQueued["runs"].([]Document)
	candidateRunID := candidateRuns[0]["id"].(string)
	duplicate, err := store.Queue(ctx, userID, RunInput{DatasetVersionID: versionID, TargetVersionIDs: targetIDs,
		RunMode: "pinned_daily", RequestID: "regression-candidate-" + candidateDay, scheduled: true}, candidateDay)
	if err != nil || duplicate["duplicate"] != true {
		t.Fatalf("duplicate schedule enqueue = %#v, %v", duplicate, err)
	}
	candidateEvaluator := &mockEvaluator{d1PassCount: 22, jevPassCount: 44}
	for attempt := 0; attempt < 40; attempt++ {
		if _, err := store.ProcessQueue(ctx, candidateEvaluator); err != nil {
			t.Fatalf("ProcessQueue candidate: %v", err)
		}
		result, err := store.Run(ctx, userID, candidateRunID)
		if err != nil {
			t.Fatal(err)
		}
		other, err := store.Run(ctx, userID, candidateRuns[1]["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if (result["status"] == "completed" || result["status"] == "partial") &&
			(other["status"] == "completed" || other["status"] == "partial") {
			if result["status"] != "completed" || integer(result["pass_count"]) != 22 || integer(result["review_count"]) != 28 {
				t.Fatalf("candidate run did not yield 22/28: %#v", result)
			}
			break
		}
	}
	if candidateEvaluator.calls.Load() != 100 {
		t.Fatalf("candidate mock calls = %d, want 100", candidateEvaluator.calls.Load())
	}
	stable, err := store.Run(ctx, userID, candidateRuns[1]["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if integer(stable["pass_count"]) != 44 || stable["provider"] != "jev" {
		t.Fatalf("stable evaluator was incorrectly attributed the regression: %+v", stable)
	}
	candidate, err := store.Run(ctx, userID, candidateRunID)
	if err != nil {
		t.Fatal(err)
	}
	comparison, err := store.Compare(ctx, userID, baselineIDs[0], candidateRunID)
	if err != nil {
		t.Fatal(err)
	}
	if comparison["matched_count"] != 50 || comparison["calibration_delta_pp"] != float64(-44) {
		t.Fatalf("paired comparison = %#v, want 50 cases and -44pp", comparison)
	}
	transitions := comparison["transitions"].(map[string]int)
	if transitions["pass_to_pass"] != 22 || transitions["pass_to_review"] != 22 || transitions["review_to_review"] != 6 {
		t.Fatalf("unexpected paired decisions: %#v", transitions)
	}
	audit, err := store.GoldenRunCaseAudit(ctx, userID, candidateRunID)
	if err != nil {
		t.Fatal(err)
	}
	priorAudit := audit["prior_day"].(Document)
	fixedAudit := audit["fixed_baseline"].(Document)
	if priorAudit["status"] != "comparable" || priorAudit["reference_run_id"] != baselineIDs[6] || fixedAudit["status"] != "comparable" || fixedAudit["baseline_id"] != baseline["id"] {
		t.Fatalf("case audit comparison availability: %+v", audit)
	}
	priorTransitions := priorAudit["case_audit"].(Document)["transitions"].(map[string]int)
	fixedCounts := fixedAudit["case_audit"].(Document)["counts"].(map[string]int)
	if priorTransitions["pass_to_review"] != 22 || fixedCounts["baseline_majority_pass_to_review"] != 22 || fixedCounts["exact_request"] != 50 {
		t.Fatalf("case audit regression evidence: %+v", audit)
	}
	historicalAudit, err := store.GoldenRunCaseAudit(ctx, userID, baselineIDs[0])
	if err != nil || historicalAudit["prior_day"].(Document)["status"] != "prior_day_unavailable" || historicalAudit["fixed_baseline"].(Document)["status"] != "approved_baseline_unavailable" {
		t.Fatalf("historical run should not gain retrospective baseline: %+v %v", historicalAudit, err)
	}
	if _, err := store.GoldenRunCaseAudit(ctx, uuid.NewString(), candidateRunID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-tenant case audit: %v", err)
	}
	metrics := candidate["aggregate_metrics"].(map[string]any)
	comparisonMetrics := metrics["baseline_comparison"].(map[string]any)
	if comparisonMetrics["status"] != "comparable" || integer(comparisonMetrics["matched_count"]) != 50 {
		t.Fatalf("candidate baseline comparison = %#v", comparisonMetrics)
	}
	checks := metrics["detector_checks"].(map[string]any)
	for _, key := range []string{"golden_coverage", "golden_fixed", "golden_criterion"} {
		if check, ok := checks[key].(map[string]any); !ok || check["status"] != "success" {
			t.Fatalf("missing completed %s check: %#v", key, checks)
		}
	}
	if check, ok := checks["golden_rolling"].(map[string]any); !ok || check["status"] != "skipped" || check["reason"] != "insufficient_history" {
		t.Fatalf("rolling preparation must be an explicit skipped check: %#v", checks)
	}
	alerts, err := store.Alerts(ctx, userID, 20)
	if err != nil {
		t.Fatal(err)
	}
	largeShift := false
	for _, alert := range alerts {
		if alert["reason_code"] == "pass_rate_large_shift" && alert["severity"] == "critical" {
			largeShift = true
			break
		}
	}
	if !largeShift {
		t.Fatalf("44pp regression did not create critical alert: %#v", alerts)
	}
	var afterUsage int64
	if err := db.QueryRow(ctx, `SELECT count(*) FROM llm_usage_logs WHERE user_id=$1 AND execution_scope='evaluation_lab'`, userID).Scan(&afterUsage); err != nil {
		t.Fatal(err)
	}
	if afterUsage != 800 {
		t.Fatalf("usage rows added=%d, want 800 scoped records", afterUsage)
	}
	var productionRows int64
	if err := db.QueryRow(ctx, `SELECT count(*) FROM llm_usage_logs WHERE execution_scope='production' AND user_id=$1`, userID).Scan(&productionRows); err != nil {
		t.Fatal(err)
	}
	if productionRows != 0 {
		t.Fatalf("Evaluation Lab wrote %d production usage rows", productionRows)
	}
	// Historical fixtures above share one real reservation date. Limit the next
	// experiment to its first two calls, then verify the unrun cases stay skipped.
	schedule.CallLimit = 802
	if _, err := store.SaveSchedule(ctx, userID, schedule); err != nil {
		t.Fatal(err)
	}
	limited, err := store.Queue(ctx, userID, RunInput{DatasetVersionID: versionID, TargetVersionIDs: []string{d1TargetID}, RunMode: "candidate_compare", RequestID: "verify-call-cap"}, localDay(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	limitedID := limited["runs"].([]Document)[0]["id"].(string)
	for i := 0; i < 30; i++ {
		if _, err := store.ProcessQueue(ctx, candidateEvaluator); err != nil {
			t.Fatal(err)
		}
	}
	limitedRun, err := store.Run(ctx, userID, limitedID)
	if err != nil {
		t.Fatal(err)
	}
	if limitedRun["status"] != "partial" || integer(limitedRun["valid_count"]) != 2 || integer(limitedRun["skipped_count"]) != 48 ||
		integer(limitedRun["error_count"]) != 0 || candidateEvaluator.calls.Load() != 102 {
		t.Fatalf("budget cap did not stop new calls: %v, calls=%d", limitedRun, candidateEvaluator.calls.Load())
	}
	schedule.TargetVersionIDs = targetIDs[1:]
	if _, err := store.SaveSchedule(ctx, userID, schedule); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteUnusedTarget(ctx, userID, d1TargetID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete target used by run history: %v, want conflict", err)
	}
}

func integer(value any) int {
	switch v := value.(type) {
	case int32:
		return int(v)
	case int64:
		return int(v)
	case int:
		return v
	case float64:
		return int(v)
	default:
		return 0
	}
}
