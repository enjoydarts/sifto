package repository

import (
	"testing"
	"time"
)

func TestRecordedPricingCompatibilityAndModelMix(t *testing.T) {
	const pay = "xiaomi_mimo/mimo-v2.6-flash/xiaomi_mimo_pay_as_you_go_2026_11"
	const subscription = "xiaomi_mimo_token_plan/mimo-v2.6-flash/xiaomi_mimo_token_plan_subscription_2026_09"
	const deep = "deepinfra/meta-llama/model/prices_1"
	before := observedPricing(map[string]int64{pay: 140, subscription: 482, "anthropic/haiku/catalog": 69, deep: 1})
	after := observedPricing(map[string]int64{pay: 665, "anthropic/haiku/catalog": 4})
	later := observedPricing(map[string]int64{pay: 481, deep: 10, "otari/otari/reported": 38})
	if before.basis != "subscription_and_usage" || after.basis != "usage" || before.mix["deepinfra/meta-llama/model"] != 1 {
		t.Fatal(before, after)
	}
	if len(pricingChanges(before, after)) == 0 || len(pricingChanges(after, later)) != 0 {
		t.Fatal("unexpected compatibility", pricingChanges(before, after), pricingChanges(after, later))
	}
	changed := observedPricing(map[string]int64{pay: 480, "deepinfra/meta-llama/model/prices_2": 1})
	if got := pricingChanges(later, changed); len(got) != 1 || got[0] != "price_source_changed:deepinfra/meta-llama/model" {
		t.Fatal(got)
	}
	if got := pricingChanges(after, observedPricing(map[string]int64{"x/y/unknown": 4})); len(got) != 1 || got[0] != "pricing_evidence_unknown" {
		t.Fatal(got)
	}
}

func TestRecordedCostMonitoringReadinessAndLegacy(t *testing.T) {
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	const pay = "mimo/m/pay_as_you_go"
	const sub = "mimo_token_plan/m/subscription"
	createRows := func() []ArticleTaskCostDay {
		rows := make([]ArticleTaskCostDay, 9)
		for i := range rows {
			sources := map[string]int64{pay: 100}
			if i == 0 {
				sources[sub] = 1
			}
			if i%2 == 0 {
				sources["otari/otari/reported"] = 1
			}
			rows[i] = ArticleTaskCostDay{LocalDate: start.AddDate(0, 0, i).Format(time.DateOnly), Purpose: "facts", Articles: 100, Mature: true,
				PriceCoverage: ptrFloat(1), RuntimeCoverage: ptrFloat(1), CompletionRate: ptrFloat(1), PricingSources: sources, CostPerArticleUSD: ptrFloat(.025)}
		}
		return rows
	}
	reviewed := start.AddDate(0, 0, -1)
	asOf := start.AddDate(0, 0, 10)
	base := ArticleTaskCostBaseline{CreatedAt: reviewed.Add(-time.Hour), ReviewedAt: &reviewed, ID: "b", Purpose: "facts", Status: "active", PricingDefinitionVersion: "v3.1", BaselineCostPerArticleUSD: .01, BaselineMetrics: map[string]float64{"cost_per_article_usd": .01}, PricingSignature: map[string]bool{pay: true, sub: true}}
	rows := createRows()
	applyRecordedCostBaselines(rows, []ArticleTaskCostBaseline{base}, asOf)
	if rows[0].CostMonitoringState != "active" || rows[1].CostMonitoringState != "pricing_changed" || rows[1].ReferenceCostDeltaPct == nil || rows[1].CostDeltaPct != nil || rows[1].CostAlertReasonCode != "" {
		t.Fatal(rows[0], rows[1])
	}
	if rows[7].RegimeEligibleDays != 7 || rows[7].RegimeWindowStart != "2026-12-15" || rows[7].CostMonitoringReason != "candidate_ready_for_admin_review" {
		t.Fatal(rows[7])
	}
	pending := base
	pending.Status = "pending_review"
	pending.ReviewedAt = nil
	pending.PeriodEnd = rows[7].LocalDate
	pending.PricingSignature = map[string]bool{pay: true}
	rows = createRows()
	applyRecordedCostBaselines(rows, []ArticleTaskCostBaseline{base, pending}, asOf)
	if rows[7].CostMonitoringState != "pending_review" {
		t.Fatal(rows[7])
	}
	base.PricingSignature = map[string]bool{pay: true}
	base.PricingDefinitionVersion = "v3"
	rows = createRows()
	applyRecordedCostBaselines(rows, []ArticleTaskCostBaseline{base}, asOf)
	if rows[2].CostDeltaPct != nil || rows[1].CostDeltaPct == nil {
		t.Fatal(rows[2], rows[1])
	}
	rows = createRows()
	rows[5].PriceCoverage = ptrFloat(.94)
	rows[8].Mature = false
	applyRecordedCostBaselines(rows, nil, asOf)
	if rows[5].CostMonitoringState != "degraded" || rows[7].RegimeEligibleDays != 2 || rows[8].RegimeEligibleDays != 2 || rows[8].CostMonitoringState != "provisional" {
		t.Fatal(rows[5], rows[7], rows[8])
	}
}

func TestRecordedCostRegimeRetainsEarlierSharedSource(t *testing.T) {
	old := observedPricing(map[string]int64{"a/m/old": 1, "b/n/price": 2})
	without := observedPricing(map[string]int64{"b/n/price": 3})
	next := observedPricing(map[string]int64{"a/m/new": 1, "b/n/price": 2})
	w := appendPricingDay(nil, "2026-12-15", old, true)
	w = appendPricingDay(w, "2026-12-16", without, true)
	w = appendPricingDay(w, "2026-12-17", next, true)
	if len(w) != 2 || w[0].day != "2026-12-16" {
		t.Fatal(w)
	}
	w = appendPricingDay(w, "2026-12-19", next, true)
	if len(w) != 1 {
		t.Fatal(w)
	}
}

func TestRecordedCostCandidateRejectsMixedWindow(t *testing.T) {
	ctx, r, user, source := evaluationV3TestRepo(t)
	start := time.Date(2026, 12, 14, 0, 0, 0, 0, evaluationReportingZone)
	end := start.AddDate(0, 0, 7)
	cutoff := end.AddDate(0, 0, 2)
	_, err := r.db.Exec(ctx, `WITH inputs AS (
 INSERT INTO items(source_id,url,title,status,created_at)
 SELECT $2,'https://pricing/'||n||'/'||i,'fixture','fetched',$3::timestamptz+make_interval(days=>n)
 FROM generate_series(0,7)n CROSS JOIN generate_series(1,100)i RETURNING id,created_at,url
 ), events AS (
 INSERT INTO llm_execution_events(user_id,source_id,item_id,provider,model,purpose,status,worker_elapsed_ms,created_at)
 SELECT $1,$2,id,'mimo','m','facts','success',100,created_at FROM inputs
 )
 INSERT INTO llm_usage_logs(user_id,source_id,item_id,provider,model,purpose,input_tokens,output_tokens,estimated_cost_usd,pricing_source,request_count,created_at)
 SELECT $1,$2,id,'mimo','m','facts',100,10,CASE WHEN url LIKE 'https://pricing/0/%' THEN 0 ELSE .01 END,
 CASE WHEN url LIKE 'https://pricing/0/%' THEN 'token_plan_subscription' ELSE 'pay_as_you_go' END,1,created_at FROM inputs`, user, source, start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateArticleTaskCostBaselineCandidate(ctx, user, "facts", start, end.AddDate(0, 0, -1), cutoff, &user); err == nil {
		t.Fatal("mixed window accepted")
	}
	rows, err := r.ListArticleTaskCostsAsOf(ctx, user, end, end, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.LocalDate != end.Format(time.DateOnly) {
			t.Fatal(row.LocalDate)
		}
		if row.Purpose == "facts" {
			found = true
			if row.RegimeEligibleDays != 7 || row.RegimeWindowStart != "2026-12-15" || row.CostMonitoringReason != "candidate_ready_for_admin_review" {
				t.Fatal(row)
			}
		}
	}
	if !found {
		t.Fatal("facts absent")
	}
	b, err := r.CreateArticleTaskCostBaselineCandidate(ctx, user, "facts", start.AddDate(0, 0, 1), end, cutoff, &user)
	if err != nil || b.PricingDefinitionVersion != "v3.1" || b.Status != "pending_review" {
		t.Fatal(b, err)
	}
}

func TestCostBaselineKnowledgeAtCutoff(t *testing.T) {
	day := time.Date(2026, 11, 12, 0, 0, 0, 0, evaluationReportingZone)
	originalApproval := day.Add(2 * time.Hour)
	replacementApproval := day.Add(4 * time.Hour)
	signature := map[string]bool{"test/model/catalog": true}
	original := ArticleTaskCostBaseline{ID: "original", Purpose: "facts", Status: "retired", PricingDefinitionVersion: "v3.1",
		PeriodEnd: "2026-11-11", CreatedAt: day.Add(time.Hour), ReviewedAt: &originalApproval,
		BaselineCostPerArticleUSD: 1, BaselineMetrics: map[string]float64{"cost_per_article_usd": 1}, PricingSignature: signature}
	replacement := original
	replacement.ID, replacement.Status = "replacement", "active"
	replacement.CreatedAt, replacement.ReviewedAt = day.Add(3*time.Hour), &replacementApproval
	for _, tc := range []struct {
		asOf      time.Time
		id, state string
	}{
		{day, "", "baseline_required"},
		{day.Add(time.Hour), "", "pending_review"},
		{originalApproval, "original", "active"},
		{day.Add(3 * time.Hour), "original", "active"},
		{replacementApproval, "replacement", "active"},
	} {
		rows := []ArticleTaskCostDay{{Purpose: "facts", LocalDate: "2026-11-11", PricingSources: map[string]int64{"test/model/catalog": 100},
			Articles: 100, Mature: true, CostPerArticleUSD: ptrFloat(3), PriceCoverage: ptrFloat(1), RuntimeCoverage: ptrFloat(1), CompletionRate: ptrFloat(1)}}
		applyRecordedCostBaselines(rows, []ArticleTaskCostBaseline{replacement, original}, tc.asOf)
		row := rows[0]
		if row.BaselineID != tc.id || row.BaselineState != tc.state {
			t.Fatalf("cutoff %v: got %q %q, want %q %q", tc.asOf, row.BaselineID, row.BaselineState, tc.id, tc.state)
		}
		if tc.id != "" && (row.ReferenceCostDeltaPct == nil || *row.ReferenceCostDeltaPct != 200 || len(row.MetricAlerts) != 0 || row.CostDeltaPct != nil) {
			t.Fatalf("training day must retain a descriptive cost comparison only: %+v", row)
		}
	}
	rejected := original
	rejected.Status = "rejected"
	for _, tc := range []struct {
		asOf  time.Time
		state string
	}{{original.CreatedAt, "pending_review"}, {originalApproval, "baseline_required"}} {
		rows := []ArticleTaskCostDay{{Purpose: "facts", LocalDate: "2026-11-12", PricingSources: map[string]int64{"test/model/catalog": 1}}}
		applyRecordedCostBaselines(rows, []ArticleTaskCostBaseline{rejected}, tc.asOf)
		if rows[0].BaselineState != tc.state {
			t.Errorf("rejection cutoff %v: got %q, want %q", tc.asOf, rows[0].BaselineState, tc.state)
		}
	}
}
