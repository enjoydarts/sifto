package evaluationlab

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCaseScoreObservationPreservesMissingAndZeroAndOmitsUnknownFields(t *testing.T) {
	observation := numericObservation{
		RawScore: json.RawMessage(`0`),
		Criteria: map[string]json.RawMessage{
			"facts_support": json.RawMessage(`{"score":0,"raw_score":0,"confidence":0,"legend":{"secret":"private"}}`),
			"api_key":       json.RawMessage(`{"score":1,"raw_score":4,"confidence":1}`),
			"coverage":      json.RawMessage(`{"raw_score":3}`),
		},
	}
	got := caseScoreObservation(observation, "pass")
	if got["raw_score"] != float64(0) || got["confidence"] != nil || got["decision"] != "pass" {
		t.Fatalf("aggregate scores should preserve zero and missing values: %#v", got)
	}
	criteria := got["criteria"].(map[string]Document)
	if len(criteria) != 2 {
		t.Fatalf("criterion allowlist was not applied: %#v", criteria)
	}
	facts := criteria["facts_support"]
	if facts["score"] != float64(0) || facts["raw_score"] != float64(0) || facts["confidence"] != float64(0) {
		t.Fatalf("criterion numeric zero was not preserved: %#v", facts)
	}
	coverage := criteria["coverage"]
	if coverage["score"] != nil || coverage["confidence"] != nil || coverage["raw_score"] != float64(3) {
		t.Fatalf("missing criterion fields should be null: %#v", coverage)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) == "" || strings.Contains(string(encoded), "legend") || strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "api_key") || strings.Contains(string(encoded), "private") {
		t.Fatalf("unexpected provider or private data in output: %s", encoded)
	}
}

func TestCompareCaseScoresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: db}
	user := uuid.NewString()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, user, user+"@case-scores.invalid"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user); err != nil {
			t.Error(err)
		}
	}()

	dataset, err := store.CreateDataset(ctx, user, DatasetInput{Name: "case score fixture", EvaluationType: "faithfulness"})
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
		text := fmt.Sprintf("Fixed fact %d", i)
		items[i] = ItemInput{CaseKey: fmt.Sprintf("case-%02d", i), SourceSnapshot: text, FactsSnapshot: []string{text}, CandidateSnapshot: text,
			ExpectedTruth: "supported", ExpectedAction: "pass", Severity: "normal", ExpectedReason: "Fixture case", Origin: "synthetic"}
	}
	written, err := store.WriteItems(ctx, user, versionID, "", items, false)
	if err != nil || len(written) != len(items) {
		t.Fatalf("write fixture items: count=%d err=%v", len(written), err)
	}
	for _, item := range written {
		if _, err := store.Approve(ctx, user, item["id"].(string)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SetVersionStatus(ctx, user, versionID, "published"); err != nil {
		t.Fatal(err)
	}
	catalog, err := service.LoadJevCatalog()
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.SaveTarget(ctx, user, "", TargetInput{Name: "case score mock", Provider: "jev", ModelID: catalog.DefaultModel,
		EvaluationType: "faithfulness", Config: TargetConfigInput{EvalLabTarget: service.EvalLabTarget{UnknownCostCapUSD: .1}}, Enabled: true, Approve: true})
	if err != nil {
		t.Fatal(err)
	}
	day := time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.DateOnly)
	var runIDs []string
	for _, suffix := range []string{"base", "candidate"} {
		queued, err := store.Queue(ctx, user, RunInput{DatasetVersionID: versionID, TargetVersionIDs: []string{target["id"].(string)},
			RunMode: "candidate_compare", RequestID: "case-scores-" + suffix}, day)
		if err != nil {
			t.Fatal(err)
		}
		runs := queued["runs"].([]Document)
		runIDs = append(runIDs, runs[0]["id"].(string))
	}
	evaluator := &mockEvaluator{jevPassCount: 50}
	for i := 0; i < 150; i++ {
		if _, err := store.ProcessQueue(ctx, evaluator); err != nil {
			t.Fatal(err)
		}
		pending := 0
		for _, runID := range runIDs {
			var runPending int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM eval_run_results WHERE run_id=$1 AND status IN ('pending','running')`, runID).Scan(&runPending); err != nil {
				t.Fatal(err)
			}
			pending += runPending
		}
		if pending == 0 {
			break
		}
	}
	var pending int
	for _, runID := range runIDs {
		var runPending int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM eval_run_results WHERE run_id=$1 AND status IN ('pending','running')`, runID).Scan(&runPending); err != nil {
			t.Fatal(err)
		}
		pending += runPending
	}
	if pending != 0 {
		t.Fatalf("fixture evaluator left %d cases pending", pending)
	}
	if _, err := db.Exec(ctx, `UPDATE eval_run_results SET manifest=jsonb_set(manifest,'{semantic_input_hash}','"different-input"') WHERE run_id=$1 AND case_key='case-01'`, runIDs[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE eval_run_results SET observation=jsonb_set(observation,'{raw_score}','0'::jsonb) WHERE run_id=$1 AND case_key='case-00'`, runIDs[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE eval_run_results SET observation='{}'::jsonb WHERE run_id=$1 AND case_key='case-02'`, runIDs[1]); err != nil {
		t.Fatal(err)
	}
	result, err := store.CompareCaseScores(ctx, user, runIDs[0], runIDs[1], 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if result["total_common_valid_cases"] != 49 || result["returned_count"] != 49 || result["cases_with_paired_score_observations"] != 48 || result["status"] != "partially_available" || result["provider_raw_response_status"] != "not_saved_not_available" {
		t.Fatalf("case pair result does not match fixture: %#v", result)
	}
	cases := result["cases"].([]any)
	var zeroPreserved, missingPreserved bool
	for _, item := range cases {
		row := item.(Document)
		switch row["case_key"] {
		case "case-00":
			candidate := row["candidate"].(Document)
			zeroPreserved = candidate["raw_score"] == float64(0)
		case "case-02":
			candidate := row["candidate"].(Document)
			criteria := candidate["criteria"].(map[string]Document)
			missingPreserved = candidate["raw_score"] == nil && len(criteria) == 0
		}
	}
	if !zeroPreserved || !missingPreserved {
		t.Fatalf("zero/missing distinction lost: %#v", cases[:3])
	}
	paged, err := store.CompareCaseScores(ctx, user, runIDs[0], runIDs[1], 50, 10)
	if err != nil || paged["returned_count"] != 39 || paged["has_more"] != false {
		t.Fatalf("case score pagination: %#v err=%v", paged, err)
	}
	if _, err := store.CompareCaseScores(ctx, uuid.NewString(), runIDs[0], runIDs[1], 50, 0); err == nil {
		t.Fatal("cross-tenant run access was allowed")
	}
}

func TestHasNumericCriterionIgnoresJSONNullAndUnknownCriterion(t *testing.T) {
	if hasNumericCriterion(map[string]json.RawMessage{
		"facts_support": json.RawMessage(`{"score":null,"raw_score":null,"confidence":null}`),
		"private":       json.RawMessage(`{"score":0.4}`),
	}) {
		t.Fatal("null and non-allowlisted criterion values must not count as available numeric observations")
	}
	if !hasNumericCriterion(map[string]json.RawMessage{"facts_support": json.RawMessage(`{"score":0}`)}) {
		t.Fatal("numeric zero must count as an observed value")
	}
}
