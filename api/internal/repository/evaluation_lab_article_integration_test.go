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
	// An item-linked observation can predate its article's JST cohort, and an
	// execution-only purpose must still be discoverable without a usage row.
	if _, err := pool.Exec(ctx, `INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
	 VALUES($1,$2,$3,'test','m','runtime_only','success',120,'2026-11-20T00:00:00Z')`, user, source, item); err != nil {
		t.Fatal(err)
	}
	// The warmup period supplies pricing history but does not add output purposes.
	if _, err := pool.Exec(ctx, `WITH preceding AS (
	  INSERT INTO items(source_id,url,status,created_at) VALUES ($2,'https://article-cost.test/context','fetched','2026-11-25T00:00:00Z') RETURNING id
	 )
	 INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,request_count,created_at)
	 SELECT $1,$2,id,'test','m','source_suggestion',1,'2026-12-01T00:00:00Z' FROM preceding`, user, source); err != nil {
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
	if len(rows) != 9 { // Seven default purposes plus two observed on the requested day.
		t.Fatalf("unexpected purpose count: %d", len(rows))
	}
	var embeddingFound, runtimeFound bool
	for _, row := range rows {
		if row.LocalDate != "2026-12-01" || row.Purpose == "source_suggestion" {
			t.Fatalf("warmup evidence leaked into result: %s / %s", row.LocalDate, row.Purpose)
		}
		switch row.Purpose {
		case "embedding":
			known := row.PricingSourceCostsUSD["test/embed-model/fixture_pricing"]
			embeddingFound = row.Articles == 1 && row.ReachedArticles == 1 && row.CostPerArticleUSD != nil && *row.CostPerArticleUSD == .01 &&
				row.PricingSources["test/embed-model/fixture_pricing"] == 1 && known != nil && *known == .01
		case "runtime_only":
			runtimeFound = row.Calls == 0 && row.RuntimeObservedArticles == 1 && row.RuntimeP50MS != nil && *row.RuntimeP50MS == 120
		}
	}
	if !embeddingFound || !runtimeFound {
		t.Fatalf("missing linked purpose evidence: embedding=%t runtime_only=%t", embeddingFound, runtimeFound)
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
	for _, key := range []string{"all:language", "all:truncation_state"} {
		d := dimensions[key]
		if d.MeasurementStatus != "not_measured" || d.TVD != nil || d.Comparable {
			t.Fatalf("unknown input dimension must not imply a stable distribution: %+v", d)
		}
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
	if _, err = pool.Exec(ctx, `INSERT INTO eval_article_task_cost_baselines(id,user_id,purpose,period_start,period_end,eligible_day_count,baseline_cost_per_article_usd,baseline_metrics,pricing_signature,daily_values,status,created_by,reviewed_by,created_at,reviewed_at,review_reason)
		 VALUES($1,$2,'summary','2026-11-01','2026-11-07',7,.0001,'{"cost_per_article_usd":0.0001}'::jsonb,'{"test/m/default":true}'::jsonb,'[]'::jsonb,'active',$3,$3,'2026-11-08T12:00:00+09:00','2026-11-09T12:00:00+09:00','fixture approved')`, baseline, user, actor); err != nil {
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
		checks, ok := snap.MetricValues["detector_checks"].(map[string]any)
		if !ok {
			t.Fatalf("snapshot lacks detector completion evidence: %+v", snap.MetricValues)
		}
		cost, ok := checks["cost_per_article_usd"].(map[string]any)
		if !ok || cost["status"] != "success" || cost["baseline_id"] != baseline {
			t.Fatalf("cost check should record completion even without an alert: %+v", checks)
		}
		if skipped, ok := checks["output_tokens_per_article"].(map[string]any); !ok || skipped["status"] != "skipped" {
			t.Fatalf("unconfigured metric should have an explicit skip: %+v", checks)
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

func TestArticleTaskDetailedReviewCohortAndCompletionEvidence(t *testing.T) {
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
	user, other, source, foreignSource := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,email) VALUES($1,$2),($3,$4)`, user, user+"@article-task.test", other, other+"@article-task.test")
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, user, other) })
	exec(`INSERT INTO sources(id,user_id,url,type,title) VALUES($1,$2,'https://article-task.test/feed','rss','Fixture Feed'),($3,$4,'https://article-task.test/foreign','rss','Foreign Feed')`, source, user, foreignSource, other)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))
	end := start.AddDate(0, 0, 11)
	asOf := end.AddDate(0, 0, 2)
	exec(`INSERT INTO items(source_id,url,title,status,created_at)
	 SELECT $1,'https://article-task.test/'||day||'/'||article,'fixture','fetched',$2::timestamptz+make_interval(days=>day,hours=>23)
	 FROM generate_series(0,11) day CROSS JOIN generate_series(1,100) article`, source, start)
	exec(`INSERT INTO llm_usage_logs(idempotency_key,user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
	 SELECT i.id::text||'/'||review,$1,$2,i.id,'test','m','faithfulness_check',100,20,.02,'default',2,i.created_at+interval '2 hours'
	 FROM items i CROSS JOIN LATERAL generate_series(1,CASE split_part(i.url,'/',4) WHEN '7' THEN 4 WHEN '9' THEN 4 WHEN '10' THEN 4 WHEN '11' THEN 1 ELSE 3 END) review
	 WHERE i.source_id=$2 AND split_part(i.url,'/',5)::int <= 50 AND split_part(i.url,'/',4)<>'8'`, user, source)
	exec(`INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
	 SELECT $1,$2,i.id,'test','m','faithfulness_check','success',500,i.created_at+interval '2 hours'
	 FROM items i WHERE i.source_id=$2 AND split_part(i.url,'/',5)::int <= 50`, user, source)
	exec(`INSERT INTO item_summaries(item_id,summary,summarized_at)
	 SELECT id,CASE WHEN split_part(url,'/',5)='5' THEN ' ' ELSE 'saved summary' END,
	    created_at+CASE split_part(url,'/',5) WHEN '1' THEN interval '1 hour' WHEN '2' THEN interval '3 hours'
	    WHEN '3' THEN interval '30 days' WHEN '4' THEN interval '-1 minute' ELSE interval '2 hours' END
	 FROM items WHERE source_id=$1 AND url LIKE 'https://article-task.test/0/%' AND split_part(url,'/',5)::int <= 5`, source)
	exec(`INSERT INTO items(source_id,url,title,status,created_at) VALUES($1,'https://article-task.test/foreign-item','fixture','fetched',$2)`, foreignSource, start)
	exec(`INSERT INTO llm_usage_logs(idempotency_key,user_id,source_id,item_id,provider,model,purpose,request_count,created_at,execution_scope)
	 SELECT fixture.key,fixture.user_id,$2,i.id,'test','m','faithfulness_check',20,fixture.recorded_at,fixture.scope
	 FROM items i CROSS JOIN LATERAL (VALUES
	    (i.id::text||'/1',$1::uuid,i.created_at,'production'),
	    ('other-user-'||i.id,$3::uuid,i.created_at,'production'),
	    ('lab-'||i.id,$1::uuid,i.created_at,'evaluation_lab'),
	    ('late-'||i.id,$1::uuid,$4::timestamptz+interval '1 hour','production')
	 ) fixture(key,user_id,recorded_at,scope)
	 WHERE i.source_id=$2 AND i.url='https://article-task.test/0/1'
	 ON CONFLICT (idempotency_key) DO NOTHING`, user, source, other, asOf)
	exec(`INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,request_count,created_at)
	 SELECT $1::uuid,source_id,id,'test','m','faithfulness_check',20,created_at FROM items WHERE source_id=$2
	 UNION ALL SELECT $1::uuid,$3::uuid,NULL,'test','m','faithfulness_check',20,$4::timestamptz`, user, foreignSource, source, start)
	exec(`INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,request_count,created_at)
	 SELECT $1,$2,id,'test','m','facts_check',5,created_at FROM items WHERE source_id=$2 AND url='https://article-task.test/0/1'`, user, source)
	// Comparison days have logged review work without price, token or request-count evidence.
	exec(`UPDATE llm_usage_logs SET pricing_source='unknown',request_count=NULL,input_tokens=0,output_tokens=0
	 WHERE user_id=$1 AND item_id IN (SELECT id FROM items WHERE source_id=$2 AND created_at>=$3)`, user, source, start.AddDate(0, 0, 7))

	repo := NewEvaluationLabProductionRepo(pool)
	base, err := repo.CreateArticleTaskCostBaselineCandidate(ctx, user, "faithfulness_check", start, start.AddDate(0, 0, 6), asOf, &user)
	if err != nil {
		t.Fatal(err)
	}
	if got := base.BaselineMetrics[articleTaskDetailedReviewMetric]; got != 150 {
		t.Fatalf("detailed review median=%v, want 150 rows per 100 articles", got)
	}
	if err := repo.ApproveArticleTaskCostBaseline(ctx, user, base.ID, user, "fixture approval"); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE eval_article_task_cost_baselines SET created_at=$2,reviewed_at=$3 WHERE id=$1`,
		base.ID, start.AddDate(0, 0, 8), start.AddDate(0, 0, 8).Add(time.Hour))
	rows, err := repo.ListArticleTaskCostsAsOf(ctx, user, start, end, asOf)
	if err != nil {
		t.Fatal(err)
	}
	byPurposeAndDay := map[string]ArticleTaskCostDay{}
	for _, row := range rows {
		byPurposeAndDay[row.Purpose+row.LocalDate] = row
	}
	first := byPurposeAndDay["faithfulness_check2026-11-01"]
	if first.Articles != 100 || first.ReachedArticles != 50 || first.Calls != 300 || first.DetailedReviewLogs == nil || *first.DetailedReviewLogs != 150 || first.DetailedReviewLogsPer100 == nil || *first.DetailedReviewLogsPer100 != 150 {
		t.Fatalf("detailed check cohort/counts=%+v", first)
	}
	if first.ArticleCompletionObservedArticles == nil || *first.ArticleCompletionObservedArticles != 2 || first.ArticleCompletionCoverage == nil || *first.ArticleCompletionCoverage != .02 || first.ArticleCompletionP50MS == nil || *first.ArticleCompletionP50MS != float64((2*time.Hour).Milliseconds()) || first.ArticleCompletionP95MS == nil || *first.ArticleCompletionP95MS != float64((2*time.Hour+54*time.Minute).Milliseconds()) || first.RuntimeP50MS == nil || *first.RuntimeP50MS != 500 {
		t.Fatalf("unexpected persisted completion or purpose runtime: %+v", first)
	}
	facts := byPurposeAndDay["facts_check2026-11-01"]
	if facts.DetailedReviewLogs == nil || *facts.DetailedReviewLogs != 1 || facts.DetailedReviewLogsPer100 == nil || *facts.DetailedReviewLogsPer100 != 1 || facts.Calls != 5 {
		t.Fatalf("facts review counts mixed with another purpose: %+v", facts)
	}
	summary := byPurposeAndDay["summary2026-11-01"]
	if summary.DetailedReviewLogs != nil || summary.MetricEligibility[articleTaskDetailedReviewMetric] != "not_applicable" {
		t.Fatalf("non-review purpose has review counts: %+v", summary)
	}
	missing := byPurposeAndDay["faithfulness_check2026-11-09"]
	if missing.DetailedReviewLogs != nil || missing.DetailedReviewLogsPer100 != nil || missing.ArticleCompletionObservedArticles != nil || missing.ArticleCompletionP50MS != nil || missing.MetricEligibility[articleTaskDetailedReviewMetric] != "detailed_review_logs_unavailable" {
		t.Fatalf("missing evidence was measured: %+v", missing)
	}
	if err := repo.EvaluateArticleTaskCostAlerts(ctx, user, start, end, asOf); err != nil {
		t.Fatal(err)
	}
	alerts, err := repo.ListArticleTaskCostAlerts(ctx, user, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 2 {
		t.Fatalf("expected two distinct detailed review alerts: %+v", alerts)
	}
	for _, alert := range alerts {
		if alert.MetricKey != articleTaskDetailedReviewMetric {
			t.Fatalf("unrelated metric alerted: %+v", alert)
		}
		switch alert.Direction {
		case "up":
			if alert.ReasonCode != "task_metric_shift" || alert.Severity != "warning" || alert.SuspectedStartDay != "2026-11-10" || alert.LastSeenDay != "2026-11-11" || alert.Evidence["detailed_review_logs"] != float64(200) {
				t.Fatalf("missing day should break the two-day warning: %+v", alert)
			}
		case "down":
			if alert.ReasonCode != "task_metric_large_shift" || alert.Severity != "critical" || alert.SuspectedStartDay != "2026-11-12" || alert.Evidence["detailed_review_logs"] != float64(50) {
				t.Fatalf("single-day decrease should trigger priority investigation: %+v", alert)
			}
		default:
			t.Fatalf("unexpected alert direction: %+v", alert)
		}
	}
	snapshots, err := repo.ListArticleTaskCostSnapshots(ctx, user, start, start, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range snapshots {
		if snapshot.Purpose == "faithfulness_check" {
			if snapshot.MetricValues["detailed_review_logs"] != float64(150) || snapshot.MetricValues["article_completion_p50_ms"] != float64((2*time.Hour).Milliseconds()) {
				t.Fatalf("snapshot evidence=%+v", snapshot.MetricValues)
			}
			return
		}
	}
	t.Fatal("missing first day detailed review snapshot")
}
