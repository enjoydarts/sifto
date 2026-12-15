package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProductionWorkloadProxyCountsLogsInsteadOfRouting(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, source, item := uuid.NewString(), uuid.NewString(), uuid.NewString()
	defer func() {
		_, err := db.Exec(ctx, `DELETE FROM llm_usage_logs WHERE user_id=$1`, user)
		if err != nil {
			t.Error(err)
		}
		_, err = db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user)
		if err != nil {
			t.Error(err)
		}
	}()
	day := time.Date(2026, 11, 1, 12, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users(id,email) VALUES ($1,$2)`, []any{user, user + "@example.invalid"}},
		{`INSERT INTO sources(id,user_id,url,type) VALUES ($1,$2,$3,'manual')`, []any{source, user, "https://example.invalid/" + source}},
		{`INSERT INTO items(id,source_id,url,status) VALUES ($1,$2,$3,'summarized')`, []any{item, source, "https://example.invalid/" + item}},
		{`INSERT INTO item_summaries(item_id,summary,summarized_at) VALUES ($1,'Fixture summary.',$2)`, []any{item, day}},
		{`INSERT INTO llm_usage_logs(user_id,item_id,provider,model,purpose,created_at) VALUES
			($1,$2,'openai','fixture','faithfulness_check',$3),($1,$2,'openai','fixture','faithfulness_check',$3)`, []any{user, item, day}},
	} {
		if _, err := db.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	repo := NewEvaluationLabProductionRepo(db)
	rows, err := repo.ListEscalationWorkload(ctx, user, day, day)
	if err != nil {
		t.Fatal(err)
	}
	var faithful *ProductionWorkloadDay
	for i := range rows {
		if rows[i].EvaluationType == "faithfulness" {
			faithful = &rows[i]
		}
	}
	if faithful == nil || faithful.DetailedReviewLogs != 2 || faithful.SummarizedArticles != 1 ||
		faithful.LogsPer100Articles == nil || *faithful.LogsPer100Articles != 200 {
		t.Fatalf("unexpected historical workload: %#v", rows)
	}
	if err := repo.RecordRoute(ctx, item, "fixture-review", "faithfulness", 0, "review_requested", "precheck_not_accepted", "", "fixture-policy", day); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordRoute(ctx, item, "fixture-review", "faithfulness", 0, "review_requested", "duplicate", "", "fixture-policy", day.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordRoute(ctx, item, "fixture-continue", "faithfulness", 0, "continue", "precheck_accepted", "jev", "fixture-policy", day); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkReviewDispatched(ctx, item, "fixture-review", "faithfulness", 0, "detail-check", day.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkReviewCompleted(ctx, item, "fixture-review", "faithfulness", 0, "completed", day.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	quality := NewItemQualityEvaluationRepo(db)
	if err := quality.Upsert(ctx, ItemQualityEvaluationInput{
		ItemID: item, Kind: "faithfulness", Provider: "jev", RequestedModel: "fixture-model", Model: "resolved-fixture",
		GatePolicyVersion: "fixture-v1", Decision: "accepted", ComparisonFingerprint: "fixture-evaluator",
		PromptHash: "fixture-prompt", RubricHash: "fixture-rubric", FormatHash: "fixture-format",
		DecisionRulesHash: "fixture-rules", ExecutionConfigHash: "fixture-execution",
		Dimensions:          map[string]map[string]float64{"inference_control": {"score": .6, "confidence": .9}},
		DimensionThresholds: map[string]float64{"inference_control": .75},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE item_quality_evaluations SET created_at=$2 WHERE item_id=$1`, item, day); err != nil {
		t.Fatal(err)
	}
	if err := repo.AggregateDay(ctx, user, day); err != nil {
		t.Fatal(err)
	}
	signals, err := repo.ListSignals(ctx, user, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(signals) != 2 {
		t.Fatalf("aggregated measurements not separated: %+v", signals)
	}
	for _, signal := range signals {
		if signal.ConfigUnknown {
			t.Fatalf("expected known configuration: %+v", signal)
		}
		switch signal.Provider {
		case "routing":
			if signal.UniqueRoutes != 2 || signal.ReviewRequested != 1 || signal.ReviewDispatched != 1 || signal.ReviewCompleted != 1 ||
				signal.ReviewRequestedRate == nil || *signal.ReviewRequestedRate != .5 {
				t.Fatalf("routing cohort was split by outcome or counted duplicates: %+v", signal)
			}
		case "jev":
			if signal.UniqueRoutes != 0 || signal.ValidCount != 1 || signal.Configuration["prompt_hash"] != "fixture-prompt" ||
				signal.CriterionDistribution["inference_control"] == nil {
				t.Fatalf("evaluator measurement leaked routing or configuration: %+v", signal)
			}
		default:
			t.Fatalf("unrecognized signal: %+v", signal)
		}
	}
	if err := repo.AggregateDay(ctx, user, day); err != nil {
		t.Fatal(err)
	}
	var signalID string
	var revision int
	if err := db.QueryRow(ctx, `SELECT id::text,revision FROM eval_daily_signals WHERE user_id=$1 AND provider='routing'`, user).Scan(&signalID, &revision); err != nil || revision != 1 {
		t.Fatalf("identical re-aggregation created a revision: revision=%d err=%v", revision, err)
	}
	if err := repo.MarkReviewCompleted(ctx, item, "fixture-review", "faithfulness", 0, "failed", day.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if err := repo.AggregateDay(ctx, user, day); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := db.QueryRow(ctx, `SELECT (snapshot->>'review_completed_count')::int FROM eval_daily_signal_revisions
		WHERE signal_day_id=$1 AND revision=1`, signalID).Scan(&before); err != nil || before != 1 {
		t.Fatalf("previous cutoff snapshot lost: completed=%d err=%v", before, err)
	}
	if err := db.QueryRow(ctx, `SELECT revision FROM eval_daily_signals WHERE id=$1`, signalID).Scan(&revision); err != nil || revision != 2 {
		t.Fatalf("late follow-up did not revise the canonical cohort: revision=%d err=%v", revision, err)
	}
	rows, err = repo.ListEscalationWorkload(ctx, user, day, day)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.EvaluationType == "faithfulness" {
			t.Fatalf("logged route cohort must use direct measurement: %#v", row)
		}
	}
}
