package repository

import (
	"testing"
	"time"
)

func TestPairDefinitionSeriesAndPublication(t *testing.T) {
	ctx, r, user, source := evaluationV3TestRepo(t)
	day := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	first := day.Add(time.Hour)
	second := first.Add(time.Hour)
	_, err := r.db.Exec(ctx, `WITH inputs AS (
 INSERT INTO items(id,source_id,url) SELECT gen_random_uuid(),$1::uuid,'https://test/'||n FROM generate_series(1,1004)n RETURNING id,url
 ), input_numbers AS (SELECT *,regexp_replace(url,'^.*/','')::int n FROM inputs),
 plans AS (INSERT INTO eval_production_pair_plans(user_id,item_id,kind,trigger_id,attempt_index,planned_at)
 SELECT $2,id,'facts','run',0,$3 FROM input_numbers WHERE n<=1001)
 INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,
 confidence_threshold,gate_policy_version,decision,comparison_fingerprint,eval_logical_trigger,eval_material_hash,eval_pair_planned,created_at,updated_at)
 SELECT id,'facts',0,p,'test','model',.7,.6,'v','accepted',p||CASE WHEN n<=400 THEN '1' ELSE '2' END,
 CASE WHEN n=1003 THEN NULL ELSE 'run' END,'material',CASE WHEN n=1002 THEN false ELSE NULL END,$3,$3
 FROM input_numbers CROSS JOIN unnest(ARRAY['d1','jev']) p WHERE n<>1001`, source, user, day)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(at time.Time) {
		t.Helper()
		tx, err := r.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := writeProductionPairDays(ctx, tx, user, day.Format(time.DateOnly), at); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	publish(first)
	list := func(cutoff *time.Time) []ProductionEvaluatorPairDay {
		t.Helper()
		ds, err := r.ListProductionPairsAsOf(ctx, user, day, day, "v3.1", cutoff)
		if err != nil {
			t.Fatal(err)
		}
		return ds
	}
	days := list(nil)
	if len(days) != 4 {
		t.Fatal(days)
	}
	series := map[int]bool{}
	for _, d := range days {
		if d.ValidPairs != d.BothPass+d.AOnlyPass+d.BOnlyPass+d.BothReview {
			t.Fatal(d)
		}
		switch d.AggregationLevel {
		case "overall":
			if d.PlannedPairs != 1001 || d.ValidPairs != 1000 || d.UnplannedValidPairs != 1 || d.UnknownPlanValidPairs != 1 || d.UnverifiedAttempts != 1 || d.MissingBoth != 1 || d.MissingA != 1 || d.MissingB != 1 || d.MissingEither == nil || *d.MissingEither != 1 || d.UnassignedPlannedPairs != 1 || d.PairCoverageDefinition != "valid_planned_pairs_over_all_planned_pairs" {
				t.Fatal(d)
			}
		case "unassigned":
			if d.MissingBoth != 1 || d.ValidPairs != 0 {
				t.Fatal(d)
			}
		case "series":
			if d.PairCoverage == nil || *d.PairCoverage != 1 || d.ComparisonStatus != "comparable" {
				t.Fatal(d)
			}
			series[d.PlannedPairs] = true
		}
	}
	if !series[400] || !series[600] {
		t.Fatal(series)
	}
	_, err = r.db.Exec(ctx, `UPDATE item_quality_evaluations q SET comparison_fingerprint=provider||'2',updated_at=$2
 FROM items i WHERE i.id=q.item_id AND i.source_id=$1 AND comparison_fingerprint IN ('d11','jev1')`, source, second)
	if err != nil {
		t.Fatal(err)
	}
	publish(first)
	if ds := list(nil); len(ds) != 4 || ds[0].Revision != days[0].Revision {
		t.Fatal(ds)
	}
	publish(second)
	if ds := list(nil); len(ds) != 3 {
		t.Fatal(ds)
	}
	if ds := list(&first); len(ds) != 4 {
		t.Fatal(ds)
	}
	before := day.Add(-time.Second)
	if ds := list(&before); len(ds) != 0 {
		t.Fatal(ds)
	}
}

func TestPairDefinitionThresholds(t *testing.T) {
	config := "known"
	for _, tc := range []struct {
		valid, planned int
		want           string
	}{
		{0, 0, "insufficient_data"}, {99, 99, "insufficient_data"}, {180, 200, "comparable"}, {179, 200, "insufficient_data"},
	} {
		d := ProductionEvaluatorPairDay{AggregationLevel: "series", AFingerprint: &config, BFingerprint: &config, PlannedPairs: tc.planned, ValidPairs: tc.valid}
		d.setRates()
		if d.ComparisonStatus != tc.want || tc.planned == 0 && d.PairCoverage != nil {
			t.Fatal(d)
		}
	}
}

func TestPairBaselineCandidateUsesIndependentSevenDayWindowAndApproval(t *testing.T) {
	ctx, repo, user, _ := evaluationV3TestRepo(t)
	start := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	end := start.AddDate(0, 0, 6)
	fixedStart, fixedEnd := start.AddDate(0, 0, -1), end.AddDate(0, 0, -1)
	var aID, bID string
	if err := repo.db.QueryRow(ctx, `INSERT INTO eval_production_baselines(user_id,evaluation_type,provider,model_id,comparison_fingerprint,
		config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,status,approved_by,activated_at)
		VALUES($1,'facts','d1','a','fa',false,'fixed_condition',$2::date,$3::date,7,700,500,.71,'active',$1,$4),
		($1,'facts','jev','b','fb',false,'fixed_condition',$2::date,$3::date,7,700,500,.71,'active',$1,$4) RETURNING id::text`, user, fixedStart.Format(time.DateOnly), fixedEnd.Format(time.DateOnly), start.Add(-24*time.Hour)).Scan(&aID); err != nil {
		t.Fatal(err)
	}
	if err := repo.db.QueryRow(ctx, `SELECT id::text FROM eval_production_baselines WHERE user_id=$1 AND provider='jev' AND model_id='b'`, user).Scan(&bID); err != nil {
		t.Fatal(err)
	}
	series := ""
	if err := repo.db.QueryRow(ctx, `SELECT md5(jsonb_build_array('a','b','fa','fb')::text)`).Scan(&series); err != nil {
		t.Fatal(err)
	}
	insertPairDay := func(day time.Time) {
		t.Helper()
		asOf := day.Add(20 * time.Hour)
		if _, err := repo.db.Exec(ctx, `INSERT INTO eval_pair_day_snapshots(user_id,local_date,as_of) VALUES($1,$2::date,$3)`, user, day.Format(time.DateOnly), asOf); err != nil {
			t.Fatal(err)
		}
		metrics := `{"comparison_status":"comparable","valid_pairs":100,"a_only_pass":3,"b_only_pass":2}`
		if _, err := repo.db.Exec(ctx, `INSERT INTO eval_evaluator_pair_days_v31(user_id,local_date,evaluation_type,series_key,as_of,metrics)
			VALUES($1,$2::date,'facts',$3,$4,$5::jsonb)`, user, day.Format(time.DateOnly), series, asOf, metrics); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 7; i++ {
		insertPairDay(start.AddDate(0, 0, i))
	}
	cutoff := end.AddDate(0, 0, 1).Add(23 * time.Hour)
	tx, err := repo.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := createPairBaselineCandidates(ctx, tx, user, cutoff.Format(time.DateOnly), cutoff); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	candidates, err := repo.ListProductionPairBaselines(ctx, user)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("candidate not created from seven pair days: rows=%v err=%v", candidates, err)
	}
	candidate := candidates[0]
	if candidate.Status != "pending_review" || candidate.DayCount != 7 || candidate.SampleCount != 700 || candidate.DisagreementRate != .05 || candidate.ABaselineID != aID || candidate.BBaselineID != bID {
		t.Fatalf("unexpected pending pair candidate: %#v", candidate)
	}
	if err := repo.ReviewProductionPairBaseline(ctx, user, candidate.ID, &user, false, "Rejected identical pair learning window"); err != nil {
		t.Fatal(err)
	}
	tx, err = repo.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := createPairBaselineCandidates(ctx, tx, user, cutoff.Format(time.DateOnly), cutoff); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	candidates, err = repo.ListProductionPairBaselines(ctx, user)
	if err != nil || len(candidates) != 1 || candidates[0].Status != "rejected" {
		t.Fatalf("rejected identical window was recreated: rows=%v err=%v", candidates, err)
	}
	insertPairDay(end.AddDate(0, 0, 1))
	newCutoff := end.AddDate(0, 0, 2).Add(23 * time.Hour)
	tx, err = repo.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := createPairBaselineCandidates(ctx, tx, user, newCutoff.Format(time.DateOnly), newCutoff); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	candidates, err = repo.ListProductionPairBaselines(ctx, user)
	var nextCandidate *ProductionPairBaseline
	for i := range candidates {
		if candidates[i].Status == "pending_review" {
			nextCandidate = &candidates[i]
		}
	}
	if err != nil || len(candidates) != 2 || nextCandidate == nil || nextCandidate.PeriodEnd.Format(time.DateOnly) != end.AddDate(0, 0, 1).Format(time.DateOnly) {
		t.Fatalf("newly matured window did not create a new candidate: rows=%v err=%v", candidates, err)
	}
	if err := repo.ReviewProductionPairBaseline(ctx, user, nextCandidate.ID, &user, true, "Reviewed next pair learning window"); err != nil {
		t.Fatal(err)
	}
	var activeFixed int
	if err := repo.db.QueryRow(ctx, `SELECT count(*) FROM eval_production_baselines WHERE id IN ($1::uuid,$2::uuid) AND status='active'`, aID, bID).Scan(&activeFixed); err != nil || activeFixed != 2 {
		t.Fatalf("pair approval changed fixed baselines: active=%d err=%v", activeFixed, err)
	}
}

func TestPairDefinitionMissingPlannedBranch(t *testing.T) {
	ctx, r, user, source := evaluationV3TestRepo(t)
	day := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	_, err := r.db.Exec(ctx, `WITH items_added AS (
 INSERT INTO items(id,source_id,url) SELECT gen_random_uuid(),$1::uuid,'https://pair/'||n FROM generate_series(1,4)n RETURNING id,url
 ), plans AS (INSERT INTO eval_production_pair_plans(user_id,item_id,kind,trigger_id,attempt_index,planned_at,
 a_model,b_model,a_gate_fingerprint,a_shadow_fingerprint,b_fingerprint,d1_branch,branch_decided_at,material_hash)
 SELECT $2,id,'facts','t',0,$3,'model','model','gate','shadow','jev',
 CASE WHEN url LIKE '%1' OR url LIKE '%4' THEN 'gate' WHEN url LIKE '%2' THEN 'shadow' END,$3,'hash' FROM items_added)
 INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,
 confidence_threshold,gate_policy_version,decision,comparison_fingerprint,eval_logical_trigger,eval_material_hash,created_at,updated_at)
 SELECT id,'facts',0,'jev','model',CASE WHEN url LIKE '%4' THEN 'other' ELSE 'model' END,.7,.6,'v','accepted','jev','t','hash',$3,$3 FROM items_added`, source, user, day)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := writeProductionPairDays(ctx, tx, user, day.Format(time.DateOnly), day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	ds, err := r.ListProductionPairs(ctx, user, day, day)
	if err != nil || len(ds) != 4 {
		t.Fatalf("%+v %v", ds, err)
	}
	for _, d := range ds {
		switch d.AggregationLevel {
		case "series":
			if d.PlannedPairs != 1 || d.MissingA != 1 || d.PairCoverage == nil || *d.PairCoverage != 0 {
				t.Fatal(d)
			}
		case "unassigned":
			if d.PlannedPairs != 2 {
				t.Fatal(d)
			}
		case "overall":
			if d.PlannedPairs != 4 || d.ValidPairs != 0 {
				t.Fatal(d)
			}
		}
	}
}

func TestPairDefinitionDriftUsesApprovedMatchingSeries(t *testing.T) {
	ctx, r, user, _ := evaluationV3TestRepo(t)
	tx, err := r.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO eval_pair_day_snapshots(user_id,local_date,as_of)
 SELECT $1,'2026-11-01'::date+n,'2026-11-02'::date+n FROM generate_series(0,8)n`)
	exec(`INSERT INTO eval_evaluator_pair_days_v31(user_id,local_date,as_of,series_key,evaluation_type,metric_definition_version,metrics)
 SELECT user_id,local_date,as_of,'matched','facts','v3.1',jsonb_build_object(
 'a_model','model','b_model','model','a_fingerprint','a','b_fingerprint','b','a_only_pass',10,'b_only_pass',0,
 'valid_pairs',100,'comparison_status','comparable','disagreement_rate',CASE WHEN local_date>'2026-11-07' THEN .20 ELSE .10 END)
 FROM eval_pair_day_snapshots WHERE user_id=$1`)
	check := func(n int) {
		t.Helper()
		if err := detectProductionPairChanges(ctx, tx, user, "2026-11-09", time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM eval_change_points WHERE user_id=$1`, user).Scan(&count); err != nil || count != n {
			t.Fatalf("%d want %d, err=%v", count, n, err)
		}
	}
	check(0)
	exec(`INSERT INTO eval_production_baselines(user_id,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,status,approved_by,activated_at)
 SELECT $1,'facts',p,'model',CASE WHEN p='d1' THEN 'a' ELSE 'b' END,false,'fixed_condition','2026-11-01','2026-11-07',7,700,600,.85,'active',$1,'2026-11-07T12:00:00Z' FROM unnest(ARRAY['d1','jev']) p`)
	exec(`UPDATE eval_evaluator_pair_days_v31 SET series_key='legacy-only' WHERE user_id=$1 AND local_date='2026-11-01'`)
	check(0)
	exec(`UPDATE eval_evaluator_pair_days_v31 SET series_key='matched' WHERE user_id=$1 AND local_date='2026-11-01'`)
	exec(`UPDATE eval_evaluator_pair_days_v31 SET series_key='other' WHERE user_id=$1 AND local_date='2026-11-08'`)
	check(0)
	exec(`UPDATE eval_evaluator_pair_days_v31 SET series_key='matched',metrics=jsonb_set(metrics,'{comparison_status}','"insufficient_data"') WHERE user_id=$1 AND local_date='2026-11-08'`)
	check(0)
	exec(`UPDATE eval_evaluator_pair_days_v31 SET metrics=jsonb_set(metrics,'{comparison_status}','"comparable"') WHERE user_id=$1 AND local_date='2026-11-08'`)
	check(1)
	check(1)
}

func TestPairLegacyPublicationRequiresExplicitBackfill(t *testing.T) {
	ctx, r, user, _ := evaluationV3TestRepo(t)
	day := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	cutoff := day.AddDate(0, 0, 1).Add(3 * time.Hour)
	_, err := r.db.Exec(ctx, `INSERT INTO eval_evaluator_pair_days(user_id,local_date,evaluation_type,series_key,as_of,metrics,revision)
	VALUES($1,$2::date,'facts','legacy',$3,'{"comparison_status":"insufficient_data","pair_coverage":0.5,"valid_pairs":50,"planned_pairs":100}'::jsonb,1) ON CONFLICT(user_id,local_date,evaluation_type,series_key) DO UPDATE SET metrics=excluded.metrics`, user, day.Format(time.DateOnly), cutoff)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := r.ListProductionPairsAsOf(ctx, user, day, day, "latest", nil)
	if err != nil || len(legacy) != 1 || legacy[0].MetricDefinitionVersion != "v3" || legacy[0].ComparisonStatus != "legacy_definition" || legacy[0].LegacyComparisonStatus != "insufficient_data" || legacy[0].PairCoverageDefinition != "legacy_v3_observed_series" || legacy[0].MissingEither != nil {
		t.Fatalf("legacy projection: %+v %v", legacy, err)
	}
	if _, err := r.PreviewProductionPairDays(ctx, user, day.Format(time.DateOnly), cutoff); err != nil {
		t.Fatal(err)
	}
	if err := r.BackfillSignalsAsOf(ctx, user, day, day, cutoff); err != nil {
		t.Fatal(err)
	}
	var publications int
	if err := r.db.QueryRow(ctx, `SELECT count(*) FROM eval_pair_day_snapshots WHERE user_id=$1`, user).Scan(&publications); err != nil || publications != 0 {
		t.Fatalf("preview or periodic job published historical pairs: %d %v", publications, err)
	}
	if err := r.backfillSignalsAsOf(ctx, user, day, day, cutoff.Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	latest, err := r.ListProductionPairsAsOf(ctx, user, day, day, "latest", nil)
	if err != nil || len(latest) != 0 {
		t.Fatalf("empty new publication resurrected legacy series: %+v %v", latest, err)
	}
	legacy, err = r.ListProductionPairsAsOf(ctx, user, day, day, "v3", nil)
	if err != nil || len(legacy) != 1 {
		t.Fatalf("archived legacy publication missing: %+v %v", legacy, err)
	}
}

func TestPairOutcomesSurviveOperationalRowReuse(t *testing.T) {
	ctx, r, user, source := evaluationV3TestRepo(t)
	day := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	var item string
	if err := r.db.QueryRow(ctx, `INSERT INTO items(source_id,url) VALUES($1,'https://test/reprocessed') RETURNING id`, source).Scan(&item); err != nil {
		t.Fatal(err)
	}
	_, err := r.db.Exec(ctx, `INSERT INTO item_quality_evaluations(item_id,kind,attempt_index,provider,requested_model,model,quality_threshold,confidence_threshold,gate_policy_version,decision,comparison_fingerprint,eval_logical_trigger,eval_material_hash,eval_pair_planned,created_at,updated_at)
 SELECT $1,'facts',0,p,'model','model',.7,.7,'test','accepted',p,'first','hash',true,$2,$2 FROM unnest(ARRAY['d1','jev'])p`, item, day)
	if err != nil {
		t.Fatal(err)
	}
	changed := day.Add(time.Hour)
	_, err = r.db.Exec(ctx, `UPDATE item_quality_evaluations SET eval_logical_trigger='second',updated_at=$2,decision='escalated' WHERE item_id=$1`, item, changed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.db.Exec(ctx, `UPDATE item_quality_evaluations SET updated_at=$2 WHERE item_id=$1`, item, changed.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := r.db.QueryRow(ctx, `SELECT count(*) FROM eval_pair_outcomes WHERE item_id=$1`, item).Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	for i, date := range []time.Time{day, changed} {
		ds, err := r.PreviewProductionPairDays(ctx, user, day.Format(time.DateOnly), date)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 2 {
			t.Fatal(ds)
		}
		for _, d := range ds {
			if d.ValidPairs != 1+i || d.BothPass != 1 || d.BothReview != i {
				t.Fatal(d)
			}
		}
	}
	_, err = r.db.Exec(ctx, `INSERT INTO eval_production_pair_plans(user_id,item_id,kind,trigger_id,attempt_index,a_model,b_model,a_gate_fingerprint,b_fingerprint,material_hash,d1_branch,branch_decided_at,planned_at)
 VALUES($1,$2,'facts','third',0,'model','model','d1','jev','hash','gate',$3,$3)`, user, item, changed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.db.Exec(ctx, `UPDATE item_quality_evaluations SET eval_logical_trigger='third',comparison_fingerprint=CASE WHEN provider='jev' THEN NULL ELSE provider END,updated_at=$2 WHERE item_id=$1`, item, changed.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ds, err := r.PreviewProductionPairDays(ctx, user, day.Format(time.DateOnly), changed.Add(time.Hour))
	if err != nil || len(ds) != 2 {
		t.Fatal(ds, err)
	}
	for _, d := range ds {
		if d.ValidPairs != 2 || d.PlannedPairs != 3 || d.UnverifiedConfiguration != 1 || d.UnassignedPlannedPairs != 0 {
			t.Fatal(d)
		}
	}
}
