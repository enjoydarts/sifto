package repository

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// InputCompositionComparison compares the distribution of existing article
// metadata and observed evaluator decisions between two article-created periods.
// Values are categorical aggregates only; no article text or URL is returned.
type InputCompositionComparison struct {
	BeforeSince    string                      `json:"before_since"`
	BeforeUntil    string                      `json:"before_until"`
	AfterSince     string                      `json:"after_since"`
	AfterUntil     string                      `json:"after_until"`
	EvaluationType string                      `json:"evaluation_type"`
	Dimensions     []InputCompositionDimension `json:"dimensions"`
}
type InputCompositionDimension struct {
	Name                      string                    `json:"name"`
	MeasurementStatus         string                    `json:"measurement_status"`
	BeforeCount               int64                     `json:"before_count"`
	AfterCount                int64                     `json:"after_count"`
	BeforeCoverage            *float64                  `json:"before_coverage"`
	AfterCoverage             *float64                  `json:"after_coverage"`
	TVD                       *float64                  `json:"tvd"`
	RawBeforePassRate         *float64                  `json:"raw_before_pass_rate"`
	RawAfterPassRate          *float64                  `json:"raw_after_pass_rate"`
	CommonLayerBeforePassRate *float64                  `json:"common_layer_before_pass_rate"`
	CommonLayerAfterPassRate  *float64                  `json:"common_layer_after_pass_rate"`
	CommonLayerCoverageBefore *float64                  `json:"common_layer_coverage_before"`
	CommonLayerCoverageAfter  *float64                  `json:"common_layer_coverage_after"`
	Comparable                bool                      `json:"comparable"`
	Strata                    []InputCompositionStratum `json:"strata"`
}
type InputCompositionStratum struct {
	Value           string   `json:"value"`
	BeforeCount     int64    `json:"before_count"`
	AfterCount      int64    `json:"after_count"`
	BeforeEvaluated int64    `json:"before_evaluated"`
	AfterEvaluated  int64    `json:"after_evaluated"`
	BeforePassRate  *float64 `json:"before_pass_rate"`
	AfterPassRate   *float64 `json:"after_pass_rate"`
}

type compositionPeriod struct {
	count     int64
	passed    int64
	evaluated int64
}
type compositionRow struct {
	period, kind, dim, value string
	count, passed, evaluated int64
}

func (r *EvaluationLabProductionRepo) CompareInputComposition(ctx context.Context, user string, beforeSince, beforeUntil, afterSince, afterUntil time.Time) (InputCompositionComparison, error) {
	return r.compareInputCompositionAsOf(ctx, user, beforeSince, beforeUntil, afterSince, afterUntil, time.Now())
}

func (r *EvaluationLabProductionRepo) compareInputCompositionAsOf(ctx context.Context, user string, beforeSince, beforeUntil, afterSince, afterUntil, asOf time.Time) (InputCompositionComparison, error) {
	for _, p := range [][2]time.Time{{beforeSince, beforeUntil}, {afterSince, afterUntil}} {
		if err := validateProductionSignalRange(p[0], p[1]); err != nil {
			return InputCompositionComparison{}, err
		}
	}
	if !beforeUntil.Before(afterSince) && !afterUntil.Before(beforeSince) {
		return InputCompositionComparison{}, fmt.Errorf("comparison periods overlap")
	}
	rows, err := r.db.Query(ctx, `
		WITH periods AS (
		 SELECT 'before'::text AS period,$2::date AS since_day,$3::date AS until_day
		 UNION ALL SELECT 'after',$4::date,$5::date
		), summary_models AS (
		 SELECT DISTINCT ON(l.item_id) l.item_id,coalesce(nullif(l.resolved_model,''),nullif(l.model,''),'unknown') AS model
		 FROM llm_usage_logs l JOIN items i ON i.id=l.item_id JOIN sources s ON s.id=i.source_id
		 WHERE s.user_id=$1::uuid AND l.user_id=$1::uuid AND l.execution_scope='production' AND l.purpose='summary' AND l.created_at<=$6::timestamptz
		 ORDER BY l.item_id,l.created_at DESC,l.id DESC
		), cohort AS (
		 SELECT p.period,i.id AS item_id,s.title AS source_title,coalesce(sm.genre,'unknown') AS genre,
		   coalesce(nullif(sm.topics[1],''),nullif(i.user_genre,''),'unknown') AS topic,
		   coalesce(sm2.model,'unknown') AS summary_model,
		   CASE WHEN i.fetched_at IS NULL THEN 'not_fetched' WHEN nullif(btrim(i.content_text),'') IS NULL THEN 'no_content' ELSE 'content_available' END AS acquisition_state,
		   CASE WHEN i.content_text IS NULL THEN 'unknown' WHEN length(i.content_text)<1000 THEN 'short' WHEN length(i.content_text)<5000 THEN 'medium' ELSE 'long' END AS original_length,
		   CASE WHEN sm.summary IS NULL THEN 'unknown' WHEN length(sm.summary)<300 THEN 'short' WHEN length(sm.summary)<1000 THEN 'medium' ELSE 'long' END AS summary_length,
		   'unknown'::text AS language,'unknown'::text AS truncation_state
		 FROM periods p JOIN items i ON (i.created_at AT TIME ZONE 'Asia/Tokyo')::date BETWEEN p.since_day AND p.until_day
		 JOIN sources s ON s.id=i.source_id LEFT JOIN item_summaries sm ON sm.item_id=i.id AND sm.summarized_at<=$6::timestamptz LEFT JOIN summary_models sm2 ON sm2.item_id=i.id WHERE s.user_id=$1::uuid AND i.created_at<=$6::timestamptz
		), latest_eval AS (
		 SELECT DISTINCT ON(q.item_id,q.kind,q.provider,q.model,coalesce(q.comparison_fingerprint,'unknown')) q.item_id,q.kind,q.provider,q.model,
		   coalesce(q.comparison_fingerprint,'unknown') AS comparison_fingerprint,
		   concat_ws('/',q.kind,q.provider,q.model,coalesce(q.comparison_fingerprint,'unknown')) AS evaluation_series,q.decision
		 FROM item_quality_evaluations q JOIN cohort c ON c.item_id=q.item_id
			WHERE q.created_at <= $6::timestamptz
		 ORDER BY q.item_id,q.kind,q.provider,q.model,coalesce(q.comparison_fingerprint,'unknown'),q.created_at DESC,q.id DESC
		), expanded AS (
		 SELECT c.period,k.kind,c.item_id,CASE WHEN k.kind='all' THEN NULL ELSE e.decision END AS decision,
		   v.dim,v.val FROM cohort c LEFT JOIN latest_eval e ON e.item_id=c.item_id
		 CROSS JOIN LATERAL (VALUES ('all'::text),(coalesce(e.evaluation_series,'unknown')::text)) k(kind)
		 CROSS JOIN LATERAL (VALUES
		 ('source',coalesce(nullif(c.source_title,''),'unknown')),
		 ('language',c.language),('topic',c.topic),('genre',c.genre),('summary_model',c.summary_model),
		 ('acquisition_state',c.acquisition_state),('truncation_state',c.truncation_state),
		 ('original_length',c.original_length),('summary_length',c.summary_length)
		 ) v(dim,val)
		)
		SELECT period,kind,dim,val,count(DISTINCT item_id)::bigint,
		 count(DISTINCT item_id) FILTER(WHERE decision='accepted')::bigint,
		 count(DISTINCT item_id) FILTER(WHERE decision IN ('accepted','escalated'))::bigint
		FROM expanded GROUP BY period,kind,dim,val ORDER BY period,kind,dim,val`, user, beforeSince.Format(time.DateOnly), beforeUntil.Format(time.DateOnly), afterSince.Format(time.DateOnly), afterUntil.Format(time.DateOnly), asOf)
	if err != nil {
		return InputCompositionComparison{}, err
	}
	defer rows.Close()
	groups := map[string]map[string]map[string]compositionPeriod{}
	for rows.Next() {
		var x compositionRow
		if err := rows.Scan(&x.period, &x.kind, &x.dim, &x.value, &x.count, &x.passed, &x.evaluated); err != nil {
			return InputCompositionComparison{}, err
		}
		if groups[x.kind] == nil {
			groups[x.kind] = map[string]map[string]compositionPeriod{}
		}
		if groups[x.kind][x.dim] == nil {
			groups[x.kind][x.dim] = map[string]compositionPeriod{}
		}
		groups[x.kind][x.dim][x.period+"\x00"+x.value] = compositionPeriod{x.count, x.passed, x.evaluated}
	}
	if err = rows.Err(); err != nil {
		return InputCompositionComparison{}, err
	}
	out := InputCompositionComparison{BeforeSince: beforeSince.Format(time.DateOnly), BeforeUntil: beforeUntil.Format(time.DateOnly), AfterSince: afterSince.Format(time.DateOnly), AfterUntil: afterUntil.Format(time.DateOnly), EvaluationType: "all"}
	// Return overall input distribution and facts/faithfulness subsets separately
	// so unscored articles and uneven evaluator coverage remain visible.
	for kind, dimensions := range groups {
		for dim, cells := range dimensions {
			beforeN, afterN := sumPeriod(cells, "before"), sumPeriod(cells, "after")
			d := InputCompositionDimension{Name: kind + ":" + dim, BeforeCount: beforeN, AfterCount: afterN, Strata: []InputCompositionStratum{}, MeasurementStatus: "observed"}
			if beforeN > 0 {
				d.BeforeCoverage = ptrFloat(float64(sumEvaluated(cells, "before")) / float64(beforeN))
			}
			if afterN > 0 {
				d.AfterCoverage = ptrFloat(float64(sumEvaluated(cells, "after")) / float64(afterN))
			}
			keys := make([]string, 0)
			for key := range cells {
				if _, v, ok := strings.Cut(key, "\x00"); ok {
					if !containsString(keys, v) {
						keys = append(keys, v)
					}
				}
			}
			sort.Strings(keys)
			weightDenomB, weightDenomA := int64(0), int64(0)
			tv := float64(0)
			for _, v := range keys {
				b, a := cells["before\x00"+v], cells["after\x00"+v]
				br, ar := safeRatio(b.passed, b.evaluated), safeRatio(a.passed, a.evaluated)
				d.Strata = append(d.Strata, InputCompositionStratum{Value: v, BeforeCount: b.count, AfterCount: a.count, BeforeEvaluated: b.evaluated, AfterEvaluated: a.evaluated, BeforePassRate: br, AfterPassRate: ar})
				if br != nil {
					weightDenomB += b.count
				}
				if ar != nil {
					weightDenomA += a.count
				}
				tv += absf(float64(b.count)/float64(max64(beforeN, 1)) - float64(a.count)/float64(max64(afterN, 1)))
			}
			if beforeN > 0 && afterN > 0 {
				d.TVD = ptrFloat(.5 * tv)
				d.Comparable = true
			}
			if weightDenomB > 0 {
				d.RawBeforePassRate = rawRate(cells, "before")
			}
			if weightDenomA > 0 {
				d.RawAfterPassRate = rawRate(cells, "after")
			}
			applyCompositionCommonLayer(&d, kind, beforeN, afterN)
			// No language or truncation metadata is recorded by this data source.
			// A distribution made entirely of placeholders cannot establish that
			// the real input mix was unchanged.
			if dim == "language" || dim == "truncation_state" {
				d.MeasurementStatus = "not_measured"
				d.TVD = nil
				d.Comparable = false
				d.CommonLayerBeforePassRate, d.CommonLayerAfterPassRate = nil, nil
				d.CommonLayerCoverageBefore, d.CommonLayerCoverageAfter = nil, nil
			}
			out.Dimensions = append(out.Dimensions, d)
		}
	}
	sort.Slice(out.Dimensions, func(i, j int) bool { return out.Dimensions[i].Name < out.Dimensions[j].Name })
	return out, nil
}

func applyCompositionCommonLayer(d *InputCompositionDimension, kind string, beforeN, afterN int64) {
	before, after, beforeCoverage, afterCoverage, ok := weightedCommonLayerRates(d.Strata)
	if !ok {
		// Input-only distribution dimensions remain comparable without evaluator
		// samples. Evaluator series require enough common scored strata to compare.
		if kind != "all" {
			d.Comparable = false
		}
		return
	}
	d.CommonLayerBeforePassRate = ptrFloat(before)
	d.CommonLayerAfterPassRate = ptrFloat(after)
	d.CommonLayerCoverageBefore = ptrFloat(beforeCoverage)
	d.CommonLayerCoverageAfter = ptrFloat(afterCoverage)
	if beforeN <= 0 || afterN <= 0 || beforeCoverage < .9 || afterCoverage < .9 {
		d.Comparable = false
	}
}

func sumPeriod(c map[string]compositionPeriod, p string) int64 {
	var n int64
	for k, x := range c {
		if strings.HasPrefix(k, p+"\x00") {
			n += x.count
		}
	}
	return n
}
func sumEvaluated(c map[string]compositionPeriod, p string) int64 {
	var n int64
	for k, x := range c {
		if strings.HasPrefix(k, p+"\x00") {
			n += x.evaluated
		}
	}
	return n
}
func safeRatio(n, d int64) *float64 {
	if d == 0 {
		return nil
	}
	return ptrFloat(float64(n) / float64(d))
}
func rawRate(c map[string]compositionPeriod, p string) *float64 {
	var n, d int64
	for k, x := range c {
		if strings.HasPrefix(k, p+"\x00") {
			n += x.passed
			d += x.evaluated
		}
	}
	return safeRatio(n, d)
}
func absf(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// weightedCommonLayerRates applies the before-period proportions to both
// periods over strata with at least ten articles and evaluations in each.
func weightedCommonLayerRates(strata []InputCompositionStratum) (float64, float64, float64, float64, bool) {
	var baseN, basePass, afterPass, totalBefore, totalAfter, eligibleAfter float64
	for _, s := range strata {
		totalBefore += float64(s.BeforeCount)
		totalAfter += float64(s.AfterCount)
		if s.BeforeCount < 10 || s.AfterCount < 10 || s.BeforeEvaluated < 10 || s.AfterEvaluated < 10 || s.BeforePassRate == nil || s.AfterPassRate == nil {
			continue
		}
		w := float64(s.BeforeCount)
		baseN += w
		basePass += w * *s.BeforePassRate
		afterPass += w * *s.AfterPassRate
		eligibleAfter += float64(s.AfterCount)
	}
	if baseN == 0 || totalBefore == 0 || totalAfter == 0 {
		return 0, 0, 0, 0, false
	}
	return basePass / baseN, afterPass / baseN, baseN / totalBefore, eligibleAfter / totalAfter, true
}
