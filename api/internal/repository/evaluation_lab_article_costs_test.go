package repository

import "testing"

import "time"

func TestWeightedCommonLayerRatesRemovesMixEffect(t *testing.T) {
	// Before mix: 82% articles in stratum A (100% PASS), 18% in B (0% PASS).
	// After mix reverses to 58/42, yielding 58% raw PASS despite unchanged
	// within-stratum behavior. Reweighting after by the before mix returns 82%.
	strata := []InputCompositionStratum{
		{Value: "A", BeforeCount: 82, AfterCount: 58, BeforeEvaluated: 82, AfterEvaluated: 58, BeforePassRate: float64ptr(1), AfterPassRate: float64ptr(1)},
		{Value: "B", BeforeCount: 18, AfterCount: 42, BeforeEvaluated: 18, AfterEvaluated: 42, BeforePassRate: float64ptr(0), AfterPassRate: float64ptr(0)},
	}
	b, a, bc, ac, ok := weightedCommonLayerRates(strata)
	if !ok {
		t.Fatal("expected comparable common strata")
	}
	if b != .82 || a != .82 || bc != 1 || ac != 1 {
		t.Fatalf("weighted before/after/coverage = %v/%v/%v/%v, want .82/.82/1/1", b, a, bc, ac)
	}
	if raw := (82.0 + 18*0) / (82 + 18); raw != .82 {
		t.Fatalf("fixture baseline=%v", raw)
	}
	if raw := (58.0 + 42*0) / (58 + 42); raw != .58 {
		t.Fatalf("fixture raw after=%v", raw)
	}
}

func TestCompositionCommonLayerUsesBeforeMixForBothRates(t *testing.T) {
	strata := []InputCompositionStratum{
		{Value: "a", BeforeCount: 80, AfterCount: 20, BeforeEvaluated: 80, AfterEvaluated: 20, BeforePassRate: float64ptr(.9), AfterPassRate: float64ptr(.5)},
		{Value: "b", BeforeCount: 20, AfterCount: 80, BeforeEvaluated: 20, AfterEvaluated: 80, BeforePassRate: float64ptr(.1), AfterPassRate: float64ptr(.5)},
	}
	d := InputCompositionDimension{Comparable: true, Strata: strata}
	applyCompositionCommonLayer(&d, "facts/jev/model/fp", 100, 100)
	if d.CommonLayerBeforePassRate == nil || *d.CommonLayerBeforePassRate != .74 {
		t.Fatalf("common before rate=%v, want .74", d.CommonLayerBeforePassRate)
	}
	if d.CommonLayerAfterPassRate == nil || *d.CommonLayerAfterPassRate != .5 {
		t.Fatalf("common after rate=%v, want .5 (must use before-period denominator)", d.CommonLayerAfterPassRate)
	}
	if !d.Comparable || *d.CommonLayerCoverageBefore != 1 || *d.CommonLayerCoverageAfter != 1 {
		t.Fatalf("common comparison unexpectedly non-comparable: %+v", d)
	}
}

func TestCompositionEvaluatorWithoutCommonScoredStrataIsNotComparable(t *testing.T) {
	d := InputCompositionDimension{Comparable: true, Strata: []InputCompositionStratum{{Value: "a", BeforeCount: 9, AfterCount: 9}}}
	applyCompositionCommonLayer(&d, "facts/jev/model/fp", 9, 9)
	if d.Comparable {
		t.Fatal("evaluator series without qualifying common scored strata must be explicitly non-comparable")
	}
	inputOnly := InputCompositionDimension{Comparable: true}
	applyCompositionCommonLayer(&inputOnly, "all", 9, 9)
	if !inputOnly.Comparable {
		t.Fatal("input-only distribution should remain comparable without evaluator scores")
	}
}

func TestCompositionPeriodAggregationIncludesSingleCharacterPeriod(t *testing.T) {
	cells := map[string]compositionPeriod{"b\x00x": {count: 3, passed: 2, evaluated: 3}, "a\x00x": {count: 4, passed: 1, evaluated: 2}}
	if got := sumPeriod(cells, "a"); got != 4 {
		t.Fatalf("single-character period count=%d, want 4", got)
	}
	if got := sumEvaluated(cells, "a"); got != 2 {
		t.Fatalf("single-character period evaluated=%d, want 2", got)
	}
	if got := rawRate(cells, "a"); got == nil || *got != .5 {
		t.Fatalf("single-character period pass rate=%v, want .5", got)
	}
}

func TestArticleTaskUnitValuesKeepUnknownCostMissing(t *testing.T) {
	// An unpriced call is unknown, not a free call.
	var knownCost *float64
	if knownCost != nil {
		t.Fatal("unknown-price fixture must have nil cost")
	}
	if got := safeRatio(0, 0); got != nil {
		t.Fatalf("zero denominator ratio=%v, want nil", *got)
	}
	if got := safeRatio(9, 10); got == nil || *got != .9 {
		t.Fatalf("coverage=%v, want 0.9", got)
	}
}

func TestArticleTaskCostEligibilityAndMaturityBoundaries(t *testing.T) {
	cutoff := time.Date(2026, 12, 3, 0, 0, 0, 0, time.FixedZone("Asia/Tokyo", 9*60*60))
	if articleCohortMature("2026-12-01", cutoff.Add(-time.Nanosecond)) {
		t.Fatal("cohort matured before the 24h post-day cutoff")
	}
	if !articleCohortMature("2026-12-01", cutoff) {
		t.Fatal("cohort should mature exactly at 24h after JST day end")
	}
	x := ArticleTaskCostDay{Mature: true, Articles: 100, PriceCoverage: float64ptr(.95), RuntimeCoverage: float64ptr(.9), CompletionRate: float64ptr(.9), CostPerArticleUSD: float64ptr(.01)}
	if got := articleTaskEligibilityFailure(x); got != "" {
		t.Fatalf("eligible day rejected: %s", got)
	}
	x.PriceCoverage = float64ptr(.949)
	if got := articleTaskEligibilityFailure(x); got != "known_price_coverage_below_95_percent" {
		t.Fatalf("price coverage reason=%s", got)
	}
	x.PriceCoverage = float64ptr(1)
	x.CostPerArticleUSD = nil
	if got := articleTaskEligibilityFailure(x); got != "cost_unavailable" {
		t.Fatalf("missing cost reason=%s", got)
	}
}

func TestMedianFloatUsesOnlyObservedValues(t *testing.T) {
	if got := medianFloat([]float64{.01, .03, .02, .04, .05, .07, .06}); got != .04 {
		t.Fatalf("seven-day median=%v, want .04", got)
	}
}

func TestArticleTaskCostAlertThresholds(t *testing.T) {
	prior := 32.0
	if got := classifyArticleTaskCostDelta(31, &prior); got != "task_cost_shift" {
		t.Fatalf("two-day shift code=%s", got)
	}
	if got := classifyArticleTaskCostDelta(-31, &prior); got != "" {
		t.Fatalf("opposite direction should not be consecutive, got %s", got)
	}
	if got := classifyArticleTaskCostDelta(-50, nil); got != "task_cost_large_shift" {
		t.Fatalf("single 50%% shift code=%s", got)
	}
	if got := classifyArticleTaskCostDelta(29, nil); got != "" {
		t.Fatalf("sub-threshold shift code=%s", got)
	}
}

func TestArticleTaskMetricEligibilityAndPricingSignature(t *testing.T) {
	x := ArticleTaskCostDay{Mature: true, Articles: 100, RuntimeCoverage: float64ptr(.95), CompletionRate: float64ptr(.95), CallsPerItem: float64ptr(2), TokenCoverage: float64ptr(.95), InputTokensPerItem: float64ptr(50), OutputTokensPerItem: float64ptr(10)}
	if got := articleTaskMetricEligibilityFailure(x, "calls_per_article"); got != "" {
		t.Fatalf("call metric rejected: %s", got)
	}
	x.CallCountIsProxy = true
	if got := articleTaskMetricEligibilityFailure(x, "calls_per_article"); got != "call_count_is_proxy" {
		t.Fatalf("proxy call reason=%s", got)
	}
	x.CallCountIsProxy = false
	x.TokenCoverage = float64ptr(.94)
	if got := articleTaskMetricEligibilityFailure(x, "input_tokens_per_article"); got != "token_coverage_below_95_percent" {
		t.Fatalf("token reason=%s", got)
	}
	if samePricingSignature(map[string]bool{"old": true}, map[string]bool{"new": true}) {
		t.Fatal("changed pricing source signature compared as equal")
	}
}

func TestArticleTaskAlertDedupeIsStable(t *testing.T) {
	a := articleTaskAlertDedupeKey("b", "summary", "cost_per_article_usd", "up", "2026-12-01")
	if a != articleTaskAlertDedupeKey("b", "summary", "cost_per_article_usd", "up", "2026-12-01") {
		t.Fatal("dedupe key is not stable")
	}
	if a == articleTaskAlertDedupeKey("b", "summary", "cost_per_article_usd", "down", "2026-12-01") {
		t.Fatal("direction must scope the alert key")
	}
}

func float64ptr(v float64) *float64 { return &v }
