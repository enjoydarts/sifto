package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type ProductionEvaluatorPairDay struct {
	MetricDefinitionVersion string    `json:"metric_definition_version"`
	PairCoverageDefinition  string    `json:"pair_coverage_definition"`
	MissingEither           *int      `json:"missing_either,omitempty"`
	LegacyComparisonStatus  string    `json:"legacy_comparison_status,omitempty"`
	UnassignedPlannedPairs  int       `json:"unassigned_planned_pairs"`
	UnverifiedConfiguration int       `json:"unverified_configuration"`
	AggregationLevel        string    `json:"aggregation_level"`
	UnknownPlanValidPairs   int       `json:"unknown_plan_valid_pairs"`
	UnplannedValidPairs     int       `json:"unplanned_valid_pairs"`
	MissingBoth             int       `json:"missing_both"`
	LocalDate               string    `json:"local_date"`
	Scope                   string    `json:"scope"`
	EvaluationType          string    `json:"evaluation_type"`
	SeriesKey               string    `json:"series_key"`
	AProvider               string    `json:"a_provider"`
	BProvider               string    `json:"b_provider"`
	AModel                  *string   `json:"a_model"`
	BModel                  *string   `json:"b_model"`
	AFingerprint            *string   `json:"a_fingerprint"`
	BFingerprint            *string   `json:"b_fingerprint"`
	Attempts                int       `json:"attempts"`
	PlannedPairs            int       `json:"planned_pairs"`
	ValidPairs              int       `json:"valid_pairs"`
	BothPass                int       `json:"both_pass"`
	AOnlyPass               int       `json:"a_only_pass"`
	BOnlyPass               int       `json:"b_only_pass"`
	BothReview              int       `json:"both_review"`
	MissingA                int       `json:"missing_a"`
	MissingB                int       `json:"missing_b"`
	UnverifiedMaterial      int       `json:"unverified_material"`
	UnverifiedAttempts      int       `json:"unverified_attempts"`
	PlannedRate             *float64  `json:"planned_rate"`
	PairCoverage            *float64  `json:"pair_coverage"`
	DisagreementRate        *float64  `json:"disagreement_rate"`
	APassRate               *float64  `json:"a_pass_rate"`
	BPassRate               *float64  `json:"b_pass_rate"`
	ComparisonStatus        string    `json:"comparison_status"`
	SelectionBasis          string    `json:"selection_basis"`
	AsOf                    time.Time `json:"as_of"`
	Revision                int       `json:"revision"`
}

func evaluationFraction(n, d int) *float64 {
	if d <= 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

func (d *ProductionEvaluatorPairDay) setRates() {
	d.setCoverageDefinition()
	d.PlannedRate = evaluationFraction(d.PlannedPairs, d.Attempts+d.UnverifiedAttempts)
	d.PairCoverage = evaluationFraction(d.ValidPairs, d.PlannedPairs)
	d.APassRate = evaluationFraction(d.BothPass+d.AOnlyPass, d.ValidPairs)
	d.BPassRate = evaluationFraction(d.BothPass+d.BOnlyPass, d.ValidPairs)
	d.DisagreementRate = evaluationFraction(d.AOnlyPass+d.BOnlyPass, d.ValidPairs)
	switch {
	case d.AggregationLevel == "overall":
		d.ComparisonStatus = "overall"
	case d.AFingerprint == nil || d.BFingerprint == nil:
		d.ComparisonStatus = "unknown_configuration_or_unpaired"
	case d.ValidPairs < 100 || d.PairCoverage == nil || *d.PairCoverage < .90:
		d.ComparisonStatus = "insufficient_data"
	default:
		d.ComparisonStatus = "comparable"
	}
}

// Missing A and B overlap at MissingBoth. Unassigned is an independent
// property of a planned pair and must not be added to the missing-side counts.
func (d *ProductionEvaluatorPairDay) setCoverageDefinition() {
	if d.MetricDefinitionVersion == "v3.1" {
		d.PairCoverageDefinition = "valid_planned_pairs_over_all_planned_pairs"
		if d.MissingBoth <= min(d.MissingA, d.MissingB) {
			missingEither := d.MissingA + d.MissingB - d.MissingBoth
			d.MissingEither = &missingEither
		}
	} else {
		d.PairCoverageDefinition = "legacy_v3_observed_series"
		d.MissingEither = nil
	}
}

type ProductionPairPlan struct {
	User, Item, Kind, Trigger                                                        string
	Attempt                                                                          int
	AModel, BModel, AGateFingerprint, AShadowFingerprint, BFingerprint, MaterialHash string
}

func (r *ItemQualityEvaluationRepo) RecordPairPlan(ctx context.Context, p ProductionPairPlan) error {
	_, err := r.db.Exec(ctx, `INSERT INTO eval_production_pair_plans(user_id,item_id,kind,trigger_id,attempt_index,a_model,b_model,a_gate_fingerprint,a_shadow_fingerprint,b_fingerprint,material_hash)
 SELECT $1,i.id,$3,$4,$5,nullif($6,''),nullif($7,''),nullif($8,''),nullif($9,''),nullif($10,''),nullif($11,'') FROM items i JOIN sources s ON s.id=i.source_id WHERE i.id=$2 AND s.user_id=$1
 ON CONFLICT DO NOTHING`, p.User, p.Item, p.Kind, p.Trigger, p.Attempt, p.AModel, p.BModel, p.AGateFingerprint, p.AShadowFingerprint, p.BFingerprint, p.MaterialHash)
	return err
}
func (r *ItemQualityEvaluationRepo) RecordPairBranch(ctx context.Context, user, item, kind, trigger string, attempt int, branch string) error {
	_, err := r.db.Exec(ctx, `UPDATE eval_production_pair_plans SET d1_branch=$6,branch_decided_at=now()
 WHERE user_id=$1 AND item_id=$2 AND kind=$3 AND trigger_id=$4 AND attempt_index=$5 AND branch_decided_at IS NULL`, user, item, kind, trigger, attempt, branch)
	return err
}

// D1 is always A and Jev always B. Missing calls and mismatched material never become agreement.
func writeProductionPairDays(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) error {
	var revision int
	err := tx.QueryRow(ctx, `INSERT INTO eval_pair_day_snapshots(user_id,local_date,as_of)
 VALUES($1,$2::date,$3) ON CONFLICT DO NOTHING RETURNING revision`, user, day, cutoff).Scan(&revision)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	days, err := computeProductionPairDays(ctx, tx, user, day, cutoff)
	if err != nil {
		return err
	}
	for _, d := range days {
		d.AsOf = time.Time{} // Cutoff is stored separately from metric identity.
		body, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO eval_evaluator_pair_days_v31(user_id,local_date,evaluation_type,series_key,as_of,metrics,metric_definition_version,revision)
 VALUES($1,$2::date,$3,$4,$5,$6,'v3.1',$7)`, user, day, d.EvaluationType, d.SeriesKey, cutoff, body, revision); err != nil {
			return err
		}
	}
	return nil
}

// PreviewProductionPairDays executes the same aggregation SELECT used by the
// publisher under a read-only transaction. It does not write a revision,
// compare against a baseline, or evaluate alerts.
func (r *EvaluationLabProductionRepo) PreviewProductionPairDays(ctx context.Context, user, day string, cutoff time.Time) ([]ProductionEvaluatorPairDay, error) {
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	return computeProductionPairDays(ctx, tx, user, day, cutoff)
}

func computeProductionPairDays(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) ([]ProductionEvaluatorPairDay, error) {
	rows, err := tx.Query(ctx, `
 WITH bounds AS (
   SELECT $2::date::timestamp AT TIME ZONE 'Asia/Tokyo' AS start_at,
          ($2::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo' AS end_at
 ), source_rows AS (
 SELECT s.user_id,q.item_id,q.kind,q.eval_logical_trigger,q.attempt_index,q.provider,q.model,q.comparison_fingerprint,q.eval_material_hash,q.decision,q.eval_pair_planned,q.created_at,q.updated_at,q.id,0::bigint AS seq
 FROM item_quality_evaluations q JOIN items i ON i.id=q.item_id JOIN sources s ON s.id=i.source_id
 WHERE s.user_id=$1 AND q.provider IN ('d1','jev') AND q.updated_at<=$3
 AND NOT EXISTS (SELECT 1 FROM eval_pair_outcomes h WHERE h.row_id=q.id AND h.trigger_id=q.eval_logical_trigger AND h.observed_at<=$3)
 UNION ALL SELECT user_id,item_id,kind,trigger_id,attempt_index,provider,model,fingerprint,material_hash,decision,planned,cohort_at,observed_at,row_id,seq
 FROM eval_pair_outcomes WHERE user_id=$1 AND observed_at<=$3
 ), evidence AS (
   SELECT q.item_id,q.kind,q.eval_logical_trigger AS trigger_id,q.attempt_index,q.provider,
      nullif(q.model,'') AS model,nullif(q.comparison_fingerprint,'') AS config,
      nullif(q.eval_material_hash,'') AS material,q.decision,q.eval_pair_planned AS planned,
      coalesce(p.planned_at,r.decided_at,q.created_at) AS observed_at,q.updated_at,q.id,q.seq
   FROM source_rows q
   LEFT JOIN eval_production_pair_plans p ON p.user_id=q.user_id AND p.item_id=q.item_id AND p.kind=q.kind
     AND p.trigger_id=q.eval_logical_trigger AND p.attempt_index=q.attempt_index AND p.planned_at<=$3
   LEFT JOIN production_evaluation_routes r ON r.user_id=q.user_id AND r.item_id=q.item_id AND r.evaluation_type=q.kind
     AND r.trigger_id=q.eval_logical_trigger AND r.attempt_index=q.attempt_index AND r.decided_at<=$3

 ), chosen AS (
   SELECT DISTINCT ON(item_id,kind,trigger_id,attempt_index,provider) *
   FROM evidence,bounds WHERE observed_at>=start_at AND observed_at<end_at
   ORDER BY item_id,kind,trigger_id,attempt_index,provider,updated_at DESC,seq DESC,id DESC
 ), attempts AS (
   SELECT item_id,kind,trigger_id,attempt_index,bool_or(planned) AS planned
   FROM (SELECT item_id,kind,trigger_id,attempt_index,planned FROM chosen UNION ALL
     SELECT item_id,kind,trigger_id,attempt_index,true FROM eval_production_pair_plans,bounds
     WHERE user_id=$1 AND planned_at>=start_at AND planned_at<end_at AND planned_at<=$3) all_attempts
   GROUP BY 1,2,3,4
 ), observations AS (
   SELECT t.*,coalesce(a.model,plan.a_model) AS am,coalesce(b.model,plan.b_model) AS bm,
     coalesce(a.config,branch.config) AS ac,coalesce(b.config,plan.b_fingerprint) AS bc,
     ((a.model IS NULL OR plan.a_model IS NULL OR a.model=plan.a_model)
      AND (b.model IS NULL OR plan.b_model IS NULL OR b.model=plan.b_model)
      AND (a.config IS NULL OR branch.config IS NULL OR a.config=branch.config)
      AND (b.config IS NULL OR plan.b_fingerprint IS NULL OR b.config=plan.b_fingerprint)
      AND (plan.a_gate_fingerprint IS NULL OR plan.a_shadow_fingerprint IS NULL OR a.config IS NULL OR a.config IN (plan.a_gate_fingerprint,plan.a_shadow_fingerprint))) AS consistent,
     a.decision AS ad,b.decision AS bd,
     (a.model IS NOT NULL AND b.model IS NOT NULL AND a.config IS NOT NULL AND b.config IS NOT NULL) AS observed_configuration,
     coalesce(a.decision IN ('accepted','escalated'),false) AS has_a,
     coalesce(b.decision IN ('accepted','escalated'),false) AS has_b,
     coalesce(a.material=b.material AND (plan.material_hash IS NULL OR a.material=plan.material_hash),false) AS same_material
   FROM attempts t LEFT JOIN chosen a ON a.item_id=t.item_id AND a.kind=t.kind AND a.attempt_index=t.attempt_index
     AND a.trigger_id IS NOT DISTINCT FROM t.trigger_id AND a.provider='d1'
   LEFT JOIN chosen b ON b.item_id=t.item_id AND b.kind=t.kind AND b.attempt_index=t.attempt_index
     AND b.trigger_id IS NOT DISTINCT FROM t.trigger_id AND b.provider='jev'
   LEFT JOIN eval_production_pair_plans plan ON plan.user_id=$1 AND plan.item_id=t.item_id AND plan.kind=t.kind
     AND plan.trigger_id=t.trigger_id AND plan.attempt_index=t.attempt_index AND plan.planned_at<=$3
   CROSS JOIN LATERAL (SELECT CASE WHEN plan.branch_decided_at<=$3 THEN CASE plan.d1_branch
     WHEN 'gate' THEN plan.a_gate_fingerprint WHEN 'shadow' THEN plan.a_shadow_fingerprint END END AS config) branch
 ), pairs AS (
   SELECT *,consistent AND am IS NOT NULL AND bm IS NOT NULL AND ac IS NOT NULL AND bc IS NOT NULL AND trigger_id IS NOT NULL AS assigned FROM observations
 ), groups AS (
   SELECT p.*,level,
     CASE WHEN level='series' THEN md5(jsonb_build_array(am,bm,ac,bc)::text) ELSE level END AS series,
     trigger_id IS NOT NULL AND planned IS TRUE AS intended,
     trigger_id IS NOT NULL AND has_a AND has_b AND same_material AND assigned AND observed_configuration AS matched
   FROM pairs p CROSS JOIN LATERAL (VALUES ('overall'),(CASE WHEN assigned THEN 'series' ELSE 'unassigned' END)) levels(level)
 )
 SELECT kind,level,series,CASE WHEN level='series' THEN am END,CASE WHEN level='series' THEN bm END,
     CASE WHEN level='series' THEN ac END,CASE WHEN level='series' THEN bc END,
     count(*) FILTER(WHERE trigger_id IS NOT NULL),count(*) FILTER(WHERE trigger_id IS NULL),
     count(*) FILTER(WHERE intended),count(*) FILTER(WHERE intended AND NOT assigned),count(*) FILTER(WHERE intended AND has_a AND has_b AND same_material AND NOT (assigned AND observed_configuration)),count(*) FILTER(WHERE intended AND NOT has_a),count(*) FILTER(WHERE intended AND NOT has_b),
     count(*) FILTER(WHERE intended AND NOT has_a AND NOT has_b),count(*) FILTER(WHERE intended AND has_a AND has_b AND NOT same_material),
     count(*) FILTER(WHERE matched AND planned IS FALSE),count(*) FILTER(WHERE matched AND planned IS NULL),count(*) FILTER(WHERE matched AND intended),
     count(*) FILTER(WHERE matched AND intended AND ad='accepted' AND bd='accepted'),
     count(*) FILTER(WHERE matched AND intended AND ad='accepted' AND bd='escalated'),
     count(*) FILTER(WHERE matched AND intended AND ad='escalated' AND bd='accepted'),
     count(*) FILTER(WHERE matched AND intended AND ad='escalated' AND bd='escalated')
 FROM groups GROUP BY 1,2,3,4,5,6,7 ORDER BY 1,2,3`, user, day, cutoff)
	if err != nil {
		return nil, err
	}
	days, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProductionEvaluatorPairDay, error) {
		d := ProductionEvaluatorPairDay{
			MetricDefinitionVersion: "v3.1", Scope: "production", LocalDate: day, AProvider: "d1", BProvider: "jev", AsOf: cutoff,
			SelectionBasis: "persisted evaluator observations; single-provider paths and unverifiable historical attempts are tracked separately",
		}
		err := row.Scan(&d.EvaluationType, &d.AggregationLevel, &d.SeriesKey, &d.AModel, &d.BModel, &d.AFingerprint, &d.BFingerprint,
			&d.Attempts, &d.UnverifiedAttempts, &d.PlannedPairs, &d.UnassignedPlannedPairs, &d.UnverifiedConfiguration, &d.MissingA, &d.MissingB, &d.MissingBoth, &d.UnverifiedMaterial, &d.UnplannedValidPairs, &d.UnknownPlanValidPairs,
			&d.ValidPairs, &d.BothPass, &d.AOnlyPass, &d.BOnlyPass, &d.BothReview)
		d.setRates()
		return d, err
	})
	if err != nil {
		return nil, err
	}
	return days, nil
}

func (r *EvaluationLabProductionRepo) ListProductionPairs(ctx context.Context, user string, since, until time.Time) ([]ProductionEvaluatorPairDay, error) {
	return r.ListProductionPairsAsOf(ctx, user, since, until, "v3.1", nil)
}

// ListProductionPairsAsOf returns one immutable publication per day, including
// empty publications, so withdrawn series cannot reappear at a later cutoff.
func (r *EvaluationLabProductionRepo) ListProductionPairsAsOf(ctx context.Context, user string, since, until time.Time, version string, cutoff *time.Time) ([]ProductionEvaluatorPairDay, error) {
	result, _, err := r.ListProductionPairsAsOfWithTruncation(ctx, user, since, until, version, cutoff)
	return result, err
}

// ListProductionPairsAsOfWithTruncation exposes the query limit without changing the HTTP contract.
func (r *EvaluationLabProductionRepo) ListProductionPairsAsOfWithTruncation(ctx context.Context, user string, since, until time.Time, version string, cutoff *time.Time) ([]ProductionEvaluatorPairDay, bool, error) {
	const limit = 5000
	if version != "v3" && version != "v3.1" && version != "latest" {
		return nil, false, fmt.Errorf("unsupported pair metric definition %q", version)
	}
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, false, err
	}
	rows, err := r.db.Query(ctx, `SELECT d.metrics,d.as_of,d.revision,d.metric_definition_version FROM eval_pair_day_history d
 LEFT JOIN LATERAL (SELECT max(s.as_of) AS latest FROM eval_pair_day_snapshots s WHERE s.user_id=d.user_id AND s.local_date=d.local_date AND ($5::timestamptz IS NULL OR s.as_of<=$5)) snapshot ON true
 WHERE d.user_id=$1 AND d.local_date BETWEEN $2::date AND $3::date
 AND ($5::timestamptz IS NULL OR d.as_of<=$5)
 AND ((d.metric_definition_version='v3.1' AND $4 IN ('v3.1','latest') AND d.as_of=snapshot.latest)
   OR (d.metric_definition_version='v3' AND ($4='v3' OR ($4='latest' AND snapshot.latest IS NULL))))
 ORDER BY local_date,evaluation_type,series_key LIMIT $6`, user, since.Format(time.DateOnly), until.Format(time.DateOnly), version, cutoff, limit+1)
	if err != nil {
		return nil, false, err
	}
	result, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProductionEvaluatorPairDay, error) {
		var result ProductionEvaluatorPairDay
		var asOf time.Time
		var revision int
		if err := row.Scan(&result, &asOf, &revision, &result.MetricDefinitionVersion); err != nil {
			return result, err
		}
		result.AsOf, result.Revision = asOf, revision
		if result.MetricDefinitionVersion == "v3" {
			result.AggregationLevel = "legacy"
			result.LegacyComparisonStatus = result.ComparisonStatus
			result.ComparisonStatus = "legacy_definition"
		}
		result.setCoverageDefinition()
		return result, nil
	})
	if err != nil {
		return nil, false, err
	}
	truncated := len(result) > limit
	if truncated {
		result = result[:limit]
	}
	return result, truncated, nil

}

type productionPairDetection struct {
	Kind, Series, ABaseline, BBaseline string
	Current, Prior, Baseline           float64
	Count                              int
	PairBaseline                       *string
}

type ProductionPairBaseline struct {
	ID                string     `json:"id"`
	EvaluationType    string     `json:"evaluation_type"`
	SeriesKey         string     `json:"series_key"`
	ABaselineID       string     `json:"a_baseline_id"`
	BBaselineID       string     `json:"b_baseline_id"`
	PeriodStart       time.Time  `json:"period_start"`
	PeriodEnd         time.Time  `json:"period_end"`
	DayCount          int        `json:"day_count"`
	SampleCount       int        `json:"sample_count"`
	DisagreementCount int        `json:"disagreement_count"`
	DisagreementRate  float64    `json:"disagreement_rate"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	ReviewedAt        *time.Time `json:"reviewed_at"`
	ReviewReason      *string    `json:"review_reason"`
	RetiredAt         *time.Time `json:"retired_at,omitempty"`
	RetirementReason  *string    `json:"retirement_reason,omitempty"`
}

var ErrProductionPairBaselineConflict = errors.New("pair baseline fixed references are no longer active")

func (r *EvaluationLabProductionRepo) ListProductionPairBaselines(ctx context.Context, user string) ([]ProductionPairBaseline, error) {
	rows, err := r.db.Query(ctx, `SELECT id::text,evaluation_type,series_key,a_baseline_id::text,b_baseline_id::text,
		period_start,period_end,day_count,sample_count,disagreement_count,disagreement_rate,status,created_at,reviewed_at,review_reason,retired_at,retirement_reason
		FROM eval_production_pair_baselines WHERE user_id=$1::uuid ORDER BY created_at DESC LIMIT 250`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]ProductionPairBaseline, 0)
	for rows.Next() {
		var b ProductionPairBaseline
		if err := rows.Scan(&b.ID, &b.EvaluationType, &b.SeriesKey, &b.ABaselineID, &b.BBaselineID,
			&b.PeriodStart, &b.PeriodEnd, &b.DayCount, &b.SampleCount, &b.DisagreementCount, &b.DisagreementRate,
			&b.Status, &b.CreatedAt, &b.ReviewedAt, &b.ReviewReason, &b.RetiredAt, &b.RetirementReason); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}

func (r *EvaluationLabProductionRepo) ReviewProductionPairBaseline(ctx context.Context, user, id string, actor *string, approve bool, reason string) error {
	reason = strings.TrimSpace(reason)
	if actor == nil || *actor == "" || reason == "" || len(reason) > 2000 {
		return fmt.Errorf("an administrator and a reason are required to review a pair baseline")
	}
	status, action := "rejected", "production_pair_baseline_rejected"
	if approve {
		status, action = "active", "production_pair_baseline_approved"
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sifto-production-eval:' || $1::text,0))`, user); err != nil {
		return err
	}
	var evaluationType, series string
	if err := tx.QueryRow(ctx, `SELECT evaluation_type,series_key FROM eval_production_pair_baselines
		WHERE id=$1::uuid AND user_id=$2::uuid AND status='pending_review' FOR UPDATE`, id, user).Scan(&evaluationType, &series); err != nil {
		return err
	}
	if approve {
		var matching int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM eval_production_pair_baselines p
			JOIN eval_production_baselines a ON a.id=p.a_baseline_id AND a.user_id=p.user_id AND a.status='active' AND a.approved_by IS NOT NULL
			JOIN eval_production_baselines b ON b.id=p.b_baseline_id AND b.user_id=p.user_id AND b.status='active' AND b.approved_by IS NOT NULL
			WHERE p.id=$1::uuid AND p.user_id=$2::uuid AND p.status='pending_review'
			AND a.provider='d1' AND b.provider='jev' AND a.evaluation_type=p.evaluation_type AND b.evaluation_type=p.evaluation_type`, id, user).Scan(&matching); err != nil {
			return err
		}
		if matching != 1 {
			return ErrProductionPairBaselineConflict
		}
		if _, err := tx.Exec(ctx, `UPDATE eval_production_pair_baselines SET status='retired',retired_at=now(),
			retirement_reason='superseded by an approved pair baseline'
			WHERE user_id=$1::uuid AND evaluation_type=$2 AND series_key=$3 AND status='active'`, user, evaluationType, series); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE eval_production_pair_baselines SET status=$3,reviewed_at=now(),reviewed_by=$4::uuid,review_reason=$5
		WHERE id=$1::uuid AND user_id=$2::uuid AND status='pending_review'`, id, user, status, *actor, reason); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1::uuid,$2,
		jsonb_build_object('pair_baseline_id',$3::uuid,'reason',$4::text,'actor_id',$5::uuid))`, user, action, id, reason, *actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// createPairBaselineCandidates learns a separate paired reference from
// comparable days in the exact active evaluator series. It never updates the
// fixed evaluator baselines or activates the pair candidate.
func createPairBaselineCandidates(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) error {
	// A pair candidate is tied to both exact fixed-baseline IDs. Retire its
	// review/active state when either reference rotates, but keep its immutable
	// learning window and review history for audit.
	if _, err := tx.Exec(ctx, `WITH retired AS (
		UPDATE eval_production_pair_baselines p SET status='retired',retired_at=now(),
			retirement_reason='fixed evaluator baseline reference is no longer active'
		WHERE p.user_id=$1 AND p.status IN ('pending_review','active')
		AND NOT EXISTS (SELECT 1 FROM eval_production_baselines a WHERE a.id=p.a_baseline_id AND a.user_id=p.user_id
			AND a.status='active' AND a.approved_by IS NOT NULL AND a.provider='d1' AND a.evaluation_type=p.evaluation_type
			AND a.metric_key='pass_rate' AND a.baseline_kind='fixed_condition' AND NOT a.config_unknown)
		OR (p.user_id=$1 AND p.status IN ('pending_review','active') AND NOT EXISTS (
			SELECT 1 FROM eval_production_baselines b WHERE b.id=p.b_baseline_id AND b.user_id=p.user_id
			AND b.status='active' AND b.approved_by IS NOT NULL AND b.provider='jev' AND b.evaluation_type=p.evaluation_type
			AND b.metric_key='pass_rate' AND b.baseline_kind='fixed_condition' AND NOT b.config_unknown))
		RETURNING user_id,id
	)
	INSERT INTO eval_audit(user_id,action,details)
	SELECT user_id,'production_pair_baseline_retired',jsonb_build_object('pair_baseline_id',id,'reason','fixed evaluator baseline reference is no longer active')
	FROM retired`, user); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		WITH latest AS (
		 SELECT local_date,max(as_of) AS as_of FROM eval_pair_day_snapshots WHERE user_id=$1
		 AND local_date<=$2::date AND as_of<=$3 GROUP BY local_date
		), active AS (
		 SELECT a.id AS aid,b.id AS bid,a.evaluation_type,a.model_id AS am,b.model_id AS bm,
			a.comparison_fingerprint AS ac,b.comparison_fingerprint AS bc,
			a.period_start AS a_day,b.period_start AS b_day,a.period_end AS a_end,b.period_end AS b_end
		 FROM eval_production_baselines a JOIN eval_production_baselines b
		 ON b.user_id=a.user_id AND b.evaluation_type=a.evaluation_type AND b.status='active' AND b.activated_at<=$3 AND b.approved_by IS NOT NULL
		 AND b.provider='jev' AND b.metric_key='pass_rate' AND b.baseline_kind='fixed_condition' AND NOT b.config_unknown
		 WHERE a.user_id=$1 AND a.status='active' AND a.activated_at<=$3 AND a.approved_by IS NOT NULL
		 AND a.provider='d1' AND a.metric_key='pass_rate'
		 AND a.baseline_kind='fixed_condition' AND NOT a.config_unknown
		), eligible AS (
		 SELECT x.*,p.local_date,p.metrics,
			md5(jsonb_build_array(x.am,x.bm,x.ac,x.bc)::text) AS pair_series
		 FROM active x JOIN latest l ON true JOIN eval_evaluator_pair_days_v31 p
		 ON p.user_id=$1 AND p.local_date=l.local_date AND p.as_of=l.as_of
		 AND p.evaluation_type=x.evaluation_type AND p.series_key=md5(jsonb_build_array(x.am,x.bm,x.ac,x.bc)::text)
		 WHERE p.local_date>=greatest(x.a_day,x.b_day) AND p.metrics->>'comparison_status'='comparable'
	 ), grouped AS (
		 SELECT aid,bid,evaluation_type,pair_series,min(local_date) AS first_day,max(local_date) AS last_day,
			count(*) AS days,sum((metrics->>'valid_pairs')::int) AS samples,
			sum((metrics->>'a_only_pass')::int+(metrics->>'b_only_pass')::int) AS disagreements
		 FROM eligible GROUP BY aid,bid,evaluation_type,pair_series HAVING count(*)>=7 AND sum((metrics->>'valid_pairs')::int)>=700
	 )
	 INSERT INTO eval_production_pair_baselines(user_id,evaluation_type,series_key,a_baseline_id,b_baseline_id,
		period_start,period_end,day_count,sample_count,disagreement_count,disagreement_rate)
	 SELECT $1,g.evaluation_type,g.pair_series,g.aid,g.bid,g.first_day,g.last_day,g.days,g.samples,g.disagreements,
		g.disagreements::float8/nullif(g.samples,0) FROM grouped g
	 WHERE NOT EXISTS (SELECT 1 FROM eval_production_pair_baselines old WHERE old.user_id=$1
		AND old.evaluation_type=g.evaluation_type AND old.series_key=g.pair_series
		AND old.a_baseline_id=g.aid AND old.b_baseline_id=g.bid AND old.status IN ('pending_review','active'))
	 AND NOT EXISTS (SELECT 1 FROM eval_production_pair_baselines rejected WHERE rejected.user_id=$1
		AND rejected.evaluation_type=g.evaluation_type AND rejected.series_key=g.pair_series
		AND rejected.a_baseline_id=g.aid AND rejected.b_baseline_id=g.bid
		AND rejected.period_start=g.first_day AND rejected.period_end=g.last_day AND rejected.status='rejected')
	 AND NOT EXISTS (SELECT 1 FROM eligible old WHERE old.aid=g.aid AND old.bid=g.bid AND old.evaluation_type=g.evaluation_type
		AND old.pair_series=g.pair_series AND old.local_date BETWEEN greatest(old.a_day,old.b_day) AND least(old.a_end,old.b_end)
		GROUP BY old.aid,old.bid,old.evaluation_type,old.pair_series HAVING count(*)>=7)
	 ON CONFLICT DO NOTHING`, user, day, cutoff)
	return err
}

// Preserve the original approved-overlap reference when it has enough paired
// days. A separate pair candidate supplies the reference only after approval.
func detectProductionPairChanges(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) error {
	if err := createPairBaselineCandidates(ctx, tx, user, day, cutoff); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
        WITH latest AS (SELECT local_date,max(as_of) AS as_of FROM eval_pair_day_snapshots WHERE user_id=$1 AND local_date<=$2::date AND as_of<=$3 GROUP BY local_date),
        pair_days AS (SELECT p.* FROM eval_evaluator_pair_days_v31 p JOIN latest USING(local_date,as_of) WHERE p.user_id=$1)
		SELECT d.evaluation_type,d.series_key,a.id::text,b.id::text,
			(d.metrics->>'disagreement_rate')::float8,(y.metrics->>'disagreement_rate')::float8,
			CASE WHEN ref.days>=7 THEN ref.rate ELSE pb.disagreement_rate END,
			(d.metrics->>'valid_pairs')::int,pb.id::text
		FROM pair_days d
		JOIN pair_days y ON y.user_id=d.user_id AND y.evaluation_type=d.evaluation_type
			AND y.series_key=d.series_key AND y.local_date=d.local_date-1
		JOIN eval_production_baselines a ON a.user_id=d.user_id AND a.status='active' AND a.activated_at<=$3 AND a.approved_by IS NOT NULL AND a.baseline_kind='fixed_condition' AND a.metric_key='pass_rate' AND NOT a.config_unknown
			AND a.evaluation_type=d.evaluation_type AND a.provider='d1' AND a.model_id=d.metrics->>'a_model'
			AND a.comparison_fingerprint=d.metrics->>'a_fingerprint'
		JOIN eval_production_baselines b ON b.user_id=d.user_id AND b.status='active' AND b.activated_at<=$3 AND b.approved_by IS NOT NULL AND b.baseline_kind='fixed_condition' AND b.metric_key='pass_rate' AND NOT b.config_unknown
			AND b.evaluation_type=d.evaluation_type AND b.provider='jev' AND b.model_id=d.metrics->>'b_model'
			AND b.comparison_fingerprint=d.metrics->>'b_fingerprint'
		LEFT JOIN eval_production_pair_baselines pb ON pb.user_id=d.user_id AND pb.evaluation_type=d.evaluation_type
			AND pb.series_key=d.series_key AND pb.a_baseline_id=a.id AND pb.b_baseline_id=b.id
			AND pb.status='active' AND pb.reviewed_at<=$3
		CROSS JOIN LATERAL (
			SELECT count(*) AS days, sum((p.metrics->>'a_only_pass')::int+(p.metrics->>'b_only_pass')::int)::float8 /
				nullif(sum((p.metrics->>'valid_pairs')::int),0) AS rate
			FROM pair_days p
			WHERE p.user_id=d.user_id AND p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key
			  AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND least(a.period_end,b.period_end)
			  AND p.metrics->>'comparison_status'='comparable'
		) ref
		WHERE d.user_id=$1 AND d.local_date=$2::date
		  AND ((ref.days>=7 AND d.local_date-1>greatest(a.period_end,b.period_end))
		    OR (pb.id IS NOT NULL AND d.local_date-1>pb.period_end))
		  AND d.metrics->>'comparison_status'='comparable' AND y.metrics->>'comparison_status'='comparable'`, user, day, cutoff)
	if err != nil {
		return err
	}
	points, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (productionPairDetection, error) {
		var p productionPairDetection
		err := row.Scan(&p.Kind, &p.Series, &p.ABaseline, &p.BBaseline, &p.Current, &p.Prior, &p.Baseline, &p.Count, &p.PairBaseline)
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range points {
		delta, prior := p.Current-p.Baseline, p.Prior-p.Baseline
		series := "production-pair:v3.1:" + p.Kind + ":" + p.Series + ":" + p.ABaseline + ":" + p.BBaseline
		if !sameProductionDirection(delta, prior, .10) {
			if err := upsertEvalDetectorCheckReceipt(ctx, tx, user, day, "production_pair", series, nil, 0, p.PairBaseline, "paired-v3.1", "success", "threshold_not_reached", false, cutoff); err != nil {
				return err
			}
			if delta > -.10 && delta < .10 && prior > -.10 && prior < .10 {
				if _, err := tx.Exec(ctx, `UPDATE eval_change_points SET state='resolved',state_updated_at=now(),
					state_reason='two comparable pair days within ten percentage points',
					evidence_snapshot=evidence_snapshot||jsonb_build_object('recovery_local_date',$3::text)
					WHERE user_id=$1 AND series_key=$2 AND state<>'resolved'`, user, series, day); err != nil {
					return err
				}
			}
			continue
		}
		direction := "up"
		if delta < 0 {
			direction = "down"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO eval_change_points(user_id,signal_source,series_key,metric_key,baseline_id,
			detector_version,algorithm,direction,suspected_start_day,pre_rate,post_rate,delta_pp,sample_count,evidence_snapshot,confidence_status,dedupe_key)
			SELECT $1,'production',$2,'evaluator_disagreement_shift',$3,'paired-v3.1','step',$4,$5::date-1,$6,$7,$8,$9,
				jsonb_build_object('severity','warning','a_baseline_id',$3::uuid,'b_baseline_id',$10::uuid,'observed_local_date',$5::text),
				'suspected',$2||':'||$4||':'||$5::text
			WHERE NOT EXISTS (SELECT 1 FROM eval_change_points WHERE user_id=$1 AND series_key=$2 AND direction=$4 AND state<>'resolved')
			ON CONFLICT(dedupe_key) DO NOTHING`, user, series, p.ABaseline, direction, day, p.Baseline, p.Current, delta*100, p.Count, p.BBaseline); err != nil {
			return err
		}
		if err := upsertEvalDetectorCheckReceipt(ctx, tx, user, day, "production_pair", series, nil, 0, p.PairBaseline, "paired-v3.1", "success", "threshold_reached", true, cutoff); err != nil {
			return err
		}
	}
	// Record explicit no-op checks while the separate pair window is collecting,
	// awaiting review, or has not yet reached its follow-up period. Missing rows
	// otherwise leave the detector state unknown to the daily audit.
	skippedRows, err := tx.Query(ctx, `
		WITH latest AS (SELECT local_date,max(as_of) AS as_of FROM eval_pair_day_snapshots
		 WHERE user_id=$1 AND local_date<=$2::date AND as_of<=$3 GROUP BY local_date),
		pair_days AS (SELECT p.* FROM eval_evaluator_pair_days_v31 p JOIN latest USING(local_date,as_of) WHERE p.user_id=$1),
		checks AS (
		 SELECT d.evaluation_type,d.series_key,a.id::text AS aid,b.id::text AS bid,pb.id::text AS pair_id,
			CASE WHEN pb.status='pending_review' THEN 'pair_baseline_pending_review'
			 WHEN pb.status='active' THEN 'pair_baseline_followup_not_started'
			 ELSE 'pair_learning_window_collecting' END AS reason
		 FROM pair_days d JOIN pair_days y ON y.user_id=d.user_id AND y.evaluation_type=d.evaluation_type
			AND y.series_key=d.series_key AND y.local_date=d.local_date-1
		 JOIN eval_production_baselines a ON a.user_id=d.user_id AND a.status='active' AND a.activated_at<=$3 AND a.approved_by IS NOT NULL
			AND a.baseline_kind='fixed_condition' AND a.metric_key='pass_rate' AND NOT a.config_unknown
			AND a.evaluation_type=d.evaluation_type AND a.provider='d1' AND a.model_id=d.metrics->>'a_model' AND a.comparison_fingerprint=d.metrics->>'a_fingerprint'
		 JOIN eval_production_baselines b ON b.user_id=d.user_id AND b.status='active' AND b.activated_at<=$3 AND b.approved_by IS NOT NULL
			AND b.baseline_kind='fixed_condition' AND b.metric_key='pass_rate' AND NOT b.config_unknown
			AND b.evaluation_type=d.evaluation_type AND b.provider='jev' AND b.model_id=d.metrics->>'b_model' AND b.comparison_fingerprint=d.metrics->>'b_fingerprint'
		 LEFT JOIN eval_production_pair_baselines pb ON pb.user_id=d.user_id AND pb.evaluation_type=d.evaluation_type
			AND pb.series_key=d.series_key AND pb.a_baseline_id=a.id AND pb.b_baseline_id=b.id AND pb.status IN ('pending_review','active')
		 WHERE d.user_id=$1 AND d.local_date=$2::date AND d.metrics->>'comparison_status'='comparable'
			AND y.metrics->>'comparison_status'='comparable'
			AND (pb.status IS DISTINCT FROM 'active' OR d.local_date-1<=pb.period_end)
			AND NOT EXISTS (SELECT 1 FROM pair_days ref WHERE ref.user_id=d.user_id AND ref.evaluation_type=d.evaluation_type
				AND ref.series_key=d.series_key AND ref.local_date BETWEEN greatest(a.period_start,b.period_start) AND least(a.period_end,b.period_end)
				AND ref.metrics->>'comparison_status'='comparable' GROUP BY ref.user_id,ref.evaluation_type,ref.series_key HAVING count(*)>=7)
	 ) SELECT evaluation_type,series_key,aid,bid,pair_id,reason FROM checks`, user, day, cutoff)
	if err != nil {
		return err
	}
	type skippedPairCheck struct {
		kind, series, aBaseline, bBaseline string
		pairBaseline                       *string
		reason                             string
	}
	skipped, err := pgx.CollectRows(skippedRows, func(row pgx.CollectableRow) (skippedPairCheck, error) {
		var p skippedPairCheck
		err := row.Scan(&p.kind, &p.series, &p.aBaseline, &p.bBaseline, &p.pairBaseline, &p.reason)
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range skipped {
		series := "production-pair:v3.1:" + p.kind + ":" + p.series + ":" + p.aBaseline + ":" + p.bBaseline
		if err := upsertEvalDetectorCheckReceipt(ctx, tx, user, day, "production_pair", series, nil, 0, p.pairBaseline, "paired-v3.1", "skipped", p.reason, false, cutoff); err != nil {
			return err
		}
	}
	return nil
}
