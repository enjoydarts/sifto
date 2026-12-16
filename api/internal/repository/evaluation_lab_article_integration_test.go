package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestListArticleTaskCostsAsOfUsesJSTCohortAndPricingEvidence(t *testing.T) {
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
	user := uuid.NewString()
	source := uuid.NewString()
	item := uuid.NewString()
	nextDayItem := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2)`, user, user+"@article-cost-test.local"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
	if _, err := pool.Exec(ctx, `INSERT INTO sources(id,user_id,url,type,title) VALUES($1,$2,'https://article-cost.test/feed','rss','Fixture Feed')`, source, user); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO items(id,source_id,url,title,content_text,status,fetched_at,created_at) VALUES
	 ($1,$3,'https://article-cost.test/1','one','body','fetched','2026-12-01 14:59:59+00','2026-12-01 14:59:59+00'),
	 ($2,$3,'https://article-cost.test/2','two','body','fetched','2026-12-01 15:00:00+00','2026-12-01 15:00:00+00')`, item, nextDayItem, source); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
	 VALUES($1,$2,$3,'test','m','summary',50,10,0,'unknown',2,'2026-12-01 15:01:00+00')`, user, source, item); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
	 VALUES($1,$2,$3,'test','embed-model','embedding',10,0,.01,'fixture_pricing',1,'2026-12-02 14:00:00+00')`, user, source, item); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
	 VALUES($1,$2,$3,'test','m','summary',30,5,99,'unknown_vendor_rate',4,'2026-12-02 14:00:00+00'),
	       ($1,$2,$3,'test','m','summary',30,5,.25,'default',3,'2026-12-03 00:00:00+00')`, user, source, item); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
	 VALUES($1,$2,$3,'test','m','summary','success',1500,'2026-12-01 15:01:00+00')`, user, source, item); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
	 VALUES($1,$2,$3,'test','m','summary','failure',900000,'2026-12-03 00:00:00+00')`, user, source, item); err != nil {
		t.Fatal(err)
	}
	repo := NewEvaluationLabProductionRepo(pool)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 12, 3, 0, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))
	rows, err := repo.ListArticleTaskCostsAsOf(ctx, user, since, since, asOf)
	if err != nil {
		t.Fatal(err)
	}
	var got *ArticleTaskCostDay
	for i := range rows {
		if rows[i].Purpose == "summary" {
			got = &rows[i]
			break
		}
	}
	if got == nil {
		t.Fatal("summary cohort not returned")
	}
	if got.Articles != 1 || got.ReachedArticles != 1 || got.Calls != 6 || got.UnpricedCalls != 6 || !got.Mature {
		t.Fatalf("unexpected cohort counts: %+v", got)
	}
	if got.KnownCostUSD != nil || got.CostPerArticleUSD != nil || got.PriceCoverage == nil || *got.PriceCoverage != 0 {
		t.Fatalf("unknown price was guessed as cost: %+v", got)
	}
	if got.PricingSources["test/m/unknown"] != 2 || got.PricingSources["test/m/unknown_vendor_rate"] != 4 {
		t.Fatalf("pricing evidence=%v, want unknown and unknown_vendor_rate only", got.PricingSources)
	}
	if got.RuntimeP50MS == nil || *got.RuntimeP50MS != 1500 || got.RuntimeP95MS == nil || *got.RuntimeP95MS != 1500 || got.RuntimeCoverage == nil || *got.RuntimeCoverage != 1 || got.CompletionRate == nil || *got.CompletionRate != 1 {
		t.Fatalf("runtime observation missing: %+v", got)
	}
	var embeddingFound bool
	for _, row := range rows {
		if row.Purpose == "embedding" {
			embeddingFound = row.Articles == 1 && row.ReachedArticles == 1 && row.CostPerArticleUSD != nil && *row.CostPerArticleUSD == .01
		}
	}
	if !embeddingFound {
		t.Fatalf("observed linked production purpose was not included: %+v", rows)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO item_summaries(item_id,summary,topics,summarized_at) VALUES
	 ($1,'summary one',ARRAY['health'], '2026-12-02 10:00:00+00'),($2,'summary two',ARRAY['technology'],'2026-12-02 10:00:00+00')`, item, nextDayItem); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,confidence_threshold,gate_policy_version,decision,comparison_fingerprint,created_at) VALUES
	 ($1,'facts',0,'jev','model-a','model-a',0,0,'v1','accepted','fp-a','2026-12-02 10:00:00+00'),
	 ($2,'facts',0,'d1','model-b','model-b',0,0,'v1','escalated','fp-b','2026-12-02 10:00:00+00')`, item, nextDayItem); err != nil {
		t.Fatal(err)
	}
	composition, err := repo.compareInputCompositionAsOf(ctx, user, since, since, since.AddDate(0, 0, 1), since.AddDate(0, 0, 1), asOf)
	if err != nil {
		t.Fatal(err)
	}
	dimensions := map[string]InputCompositionDimension{}
	for _, d := range composition.Dimensions {
		dimensions[d.Name] = d
	}
	if dimensions["all:source"].BeforeCount != 1 || dimensions["all:source"].AfterCount != 1 {
		t.Fatalf("overall source composition=%+v", dimensions["all:source"])
	}
	if dimensions["facts/jev/model-a/fp-a:source"].BeforeCount != 1 || dimensions["facts/d1/model-b/fp-b:source"].AfterCount != 1 {
		t.Fatalf("model/fingerprint series mixed: %+v", dimensions)
	}
}

func TestEvaluateArticleTaskCostAlertsPersistsAndDeduplicates(t *testing.T) {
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
	user, actor, source, baseline := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2),($3,$4)`, user, user+"@article-alert-test.local", actor, actor+"@article-alert-test.local"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1 OR id=$2`, user, actor) })
	if _, err := pool.Exec(ctx, `INSERT INTO sources(id,user_id,url,type,title) VALUES($1,$2,'https://article-alert.test/feed','rss','Fixture Feed')`, source, user); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	for _, day := range []time.Time{start, end} {
		_, err = pool.Exec(ctx, `INSERT INTO items(source_id,url,title,content_text,status,fetched_at,created_at)
		 SELECT $1,'https://article-alert.test/'||$2::text||'/'||n::text,'fixture','body','fetched',
		 ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo'),($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')+interval '1 hour'
		 FROM generate_series(1,100) n`, source, day.Format(time.DateOnly))
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
		 SELECT $1,$2,i.id,'test','m','summary',100,20,.000131,'default',1,i.created_at FROM items i JOIN sources s ON s.id=i.source_id WHERE s.user_id=$1 AND i.url LIKE $3`, user, source, "https://article-alert.test/"+day.Format(time.DateOnly)+"/%")
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
		 SELECT $1,$2,i.id,'test','m','summary','success',1000,i.created_at FROM items i JOIN sources s ON s.id=i.source_id WHERE s.user_id=$1 AND i.url LIKE $3`, user, source, "https://article-alert.test/"+day.Format(time.DateOnly)+"/%")
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = pool.Exec(ctx, `INSERT INTO eval_article_task_cost_baselines(id,user_id,purpose,period_start,period_end,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,daily_values,status,created_by,reviewed_by,reviewed_at,review_reason)
		 VALUES($1,$2,'summary','2026-11-01','2026-11-07',7,.0001,'{"cost_per_article_usd":0.0001}'::jsonb,'{"test/m/default":true}'::jsonb,'[]'::jsonb,'active',$3,$3,now(),'fixture approved')`, baseline, user, actor); err != nil {
		t.Fatal(err)
	}
	repo := NewEvaluationLabProductionRepo(pool)
	asOf := time.Date(2026, 11, 13, 0, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, start, end, asOf); err != nil {
		t.Fatal(err)
	}
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, start, end, asOf); err != nil {
		t.Fatal(err)
	}
	laterAsOf := asOf.AddDate(0, 0, 1)
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, start, end, laterAsOf); err != nil {
		t.Fatal(err)
	}
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, start, end, asOf); err != nil {
		t.Fatal(err)
	}
	alerts, err := repo.ListArticleTaskCostAlerts(ctx, user, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 {
		t.Fatalf("alert count=%d, want one deduplicated incident: %+v", len(alerts), alerts)
	}
	if alerts[0].ReasonCode != "task_cost_shift" || alerts[0].SuspectedStartDay != "2026-11-10" || alerts[0].LastSeenDay != "2026-11-11" || alerts[0].OccurrenceCount != 1 {
		t.Fatalf("unexpected persisted alert: %+v", alerts[0])
	}
	if err := repo.ReviewArticleTaskCostAlert(ctx, user, alerts[0].ID, "reviewed fixture", false); err != nil {
		t.Fatal(err)
	}
	alerts, err = repo.ListArticleTaskCostAlerts(ctx, user, start, end)
	if err != nil || len(alerts) != 1 || alerts[0].Status != "acknowledged" {
		t.Fatalf("reviewed alert: %+v, %v", alerts, err)
	}
	snapshots, err := repo.ListArticleTaskCostSnapshots(ctx, user, start, end, true)
	if err != nil {
		t.Fatal(err)
	}
	var summarySnapshots []ArticleTaskCostSnapshot
	for _, snap := range snapshots {
		if snap.Purpose == "summary" {
			summarySnapshots = append(summarySnapshots, snap)
		}
	}
	if len(summarySnapshots) != 2 || summarySnapshots[0].Revision != 1 || summarySnapshots[1].Revision != 1 {
		t.Fatalf("initial summary snapshots=%+v", summarySnapshots)
	}
	for _, snap := range summarySnapshots {
		if !snap.LastProcessedAsOf.Equal(laterAsOf) || !snap.AsOf.Equal(asOf) || snap.BaselineID == nil {
			t.Fatalf("same evidence should preserve initial cutoff/revision and update processing time: %+v", snap)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE llm_usage_logs l SET estimated_cost_usd=.00014 FROM items i WHERE l.item_id=i.id AND l.user_id=$1 AND l.purpose='summary' AND i.created_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo') AND i.created_at<(($2::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')`, user, end.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, end, end, laterAsOf); err != nil {
		t.Fatal(err)
	}
	snapshots, err = repo.ListArticleTaskCostSnapshots(ctx, user, start, end, true)
	if err != nil {
		t.Fatal(err)
	}
	summarySnapshots = summarySnapshots[:0]
	for _, snap := range snapshots {
		if snap.Purpose == "summary" {
			summarySnapshots = append(summarySnapshots, snap)
		}
	}
	if len(summarySnapshots) != 3 {
		t.Fatalf("correction should append a revision: %+v", summarySnapshots)
	}
	var currentRevision int
	for _, snap := range summarySnapshots {
		if snap.LocalDate == end.Format(time.DateOnly) && snap.IsCurrent {
			currentRevision = snap.Revision
		}
	}
	if currentRevision != 2 {
		t.Fatalf("current correction revision=%d, want 2", currentRevision)
	}
	for _, day := range []time.Time{start.AddDate(0, 0, 2), start.AddDate(0, 0, 3)} {
		_, err = pool.Exec(ctx, `INSERT INTO items(source_id,url,title,content_text,status,fetched_at,created_at)
		 SELECT $1,'https://article-alert.test/'||$2::text||'/'||n::text,'fixture','body','fetched',
		 ($2::date::timestamp AT TIME ZONE 'Asia/Tokyo'),($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')+interval '1 hour'
		 FROM generate_series(1,100) n`, source, day.Format(time.DateOnly))
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
		 SELECT $1,$2,i.id,'test','m','summary',100,20,.0001,'default',1,i.created_at FROM items i JOIN sources s ON s.id=i.source_id WHERE s.user_id=$1 AND i.url LIKE $3`, user, source, "https://article-alert.test/"+day.Format(time.DateOnly)+"/%")
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
		 SELECT $1,$2,i.id,'test','m','summary','success',1000,i.created_at FROM items i JOIN sources s ON s.id=i.source_id WHERE s.user_id=$1 AND i.url LIKE $3`, user, source, "https://article-alert.test/"+day.Format(time.DateOnly)+"/%")
		if err != nil {
			t.Fatal(err)
		}
	}
	recoveryDay := start.AddDate(0, 0, 3)
	recoveryAsOf := time.Date(2026, 11, 15, 0, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, recoveryDay, recoveryDay, recoveryAsOf); err != nil {
		t.Fatal(err)
	}
	alerts, err = repo.ListArticleTaskCostAlerts(ctx, user, start, recoveryDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Status != "resolved" {
		t.Fatalf("two stable days should resolve the same alert: %+v", alerts)
	}
}
