package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

type ProductionEvaluatorPairDay struct {
	LocalDate          string    `json:"local_date"`
	Scope              string    `json:"scope"`
	EvaluationType     string    `json:"evaluation_type"`
	SeriesKey          string    `json:"series_key"`
	AProvider          string    `json:"a_provider"`
	BProvider          string    `json:"b_provider"`
	AModel             *string   `json:"a_model"`
	BModel             *string   `json:"b_model"`
	AFingerprint       *string   `json:"a_fingerprint"`
	BFingerprint       *string   `json:"b_fingerprint"`
	Attempts           int       `json:"attempts"`
	PlannedPairs       int       `json:"planned_pairs"`
	ValidPairs         int       `json:"valid_pairs"`
	BothPass           int       `json:"both_pass"`
	AOnlyPass          int       `json:"a_only_pass"`
	BOnlyPass          int       `json:"b_only_pass"`
	BothReview         int       `json:"both_review"`
	MissingA           int       `json:"missing_a"`
	MissingB           int       `json:"missing_b"`
	UnverifiedMaterial int       `json:"unverified_material"`
	UnverifiedAttempts int       `json:"unverified_attempts"`
	PlannedRate        *float64  `json:"planned_rate"`
	PairCoverage       *float64  `json:"pair_coverage"`
	DisagreementRate   *float64  `json:"disagreement_rate"`
	APassRate          *float64  `json:"a_pass_rate"`
	BPassRate          *float64  `json:"b_pass_rate"`
	ComparisonStatus   string    `json:"comparison_status"`
	SelectionBasis     string    `json:"selection_basis"`
	AsOf               time.Time `json:"as_of"`
	Revision           int       `json:"revision"`
}

func evaluationFraction(n, d int) *float64 {
	if d <= 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

func (d *ProductionEvaluatorPairDay) setRates() {
	d.PlannedRate = evaluationFraction(d.PlannedPairs, d.Attempts+d.UnverifiedAttempts)
	d.PairCoverage = evaluationFraction(d.ValidPairs, d.PlannedPairs)
	d.APassRate = evaluationFraction(d.BothPass+d.AOnlyPass, d.ValidPairs)
	d.BPassRate = evaluationFraction(d.BothPass+d.BOnlyPass, d.ValidPairs)
	d.DisagreementRate = evaluationFraction(d.AOnlyPass+d.BOnlyPass, d.ValidPairs)
	switch {
	case d.AFingerprint == nil || d.BFingerprint == nil:
		d.ComparisonStatus = "unknown_configuration_or_unpaired"
	case d.ValidPairs < 100 || d.PairCoverage == nil || *d.PairCoverage < .90:
		d.ComparisonStatus = "insufficient_data"
	default:
		d.ComparisonStatus = "comparable"
	}
}

// D1 is always A and Jev always B. Missing calls and mismatched material never become agreement.
func writeProductionPairDays(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) error {
	rows, err := tx.Query(ctx, `
		WITH evidence AS (
			SELECT q.* FROM item_quality_evaluations q
			JOIN items i ON i.id=q.item_id JOIN sources s ON s.id=i.source_id
			LEFT JOIN production_evaluation_routes r
				ON r.user_id=s.user_id AND r.item_id=q.item_id AND r.evaluation_type=q.kind
				AND r.attempt_index=q.attempt_index AND r.trigger_id=q.eval_logical_trigger AND r.decided_at<=$3::timestamptz
			WHERE s.user_id=$1::uuid AND q.provider IN ('d1','jev')
			  AND coalesce(r.decided_at,q.created_at)>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
			  AND coalesce(r.decided_at,q.created_at)<(($2::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
			  AND q.updated_at<=$3::timestamptz
		), attempts AS (
			SELECT kind,eval_logical_trigger,item_id,attempt_index,
				bool_or(coalesce(eval_pair_planned,false)) AS is_planned,
				max(model) FILTER (WHERE provider='d1') AS a_model,
				max(model) FILTER (WHERE provider='jev') AS b_model,
				max(comparison_fingerprint) FILTER (WHERE provider='d1') AS a_config,
				max(comparison_fingerprint) FILTER (WHERE provider='jev') AS b_config,
				max(eval_material_hash) FILTER (WHERE provider='d1') AS a_input,
				max(eval_material_hash) FILTER (WHERE provider='jev') AS b_input,
				max(decision) FILTER (WHERE provider='d1' AND decision IN ('accepted','escalated')) AS a_decision,
				max(decision) FILTER (WHERE provider='jev' AND decision IN ('accepted','escalated')) AS b_decision
			FROM evidence GROUP BY 1,2,3,4
		), paired AS (
			SELECT *,
				(eval_logical_trigger IS NOT NULL AND a_input IS NOT NULL AND a_input=b_input
				 AND a_decision IS NOT NULL AND b_decision IS NOT NULL) AS comparable
			FROM attempts
		), counts AS (
			SELECT kind,count(*) FILTER (WHERE eval_logical_trigger IS NOT NULL)::int AS attempts,
				count(*) FILTER (WHERE eval_logical_trigger IS NULL)::int AS unknown,
				count(*) FILTER (WHERE eval_logical_trigger IS NOT NULL AND is_planned)::int AS planned,
				count(*) FILTER (WHERE eval_logical_trigger IS NOT NULL AND is_planned AND a_decision IS NULL)::int AS missing_a,
				count(*) FILTER (WHERE eval_logical_trigger IS NOT NULL AND is_planned AND b_decision IS NULL)::int AS missing_b,
				count(*) FILTER (WHERE eval_logical_trigger IS NOT NULL AND a_decision IS NOT NULL AND b_decision IS NOT NULL
					AND NOT coalesce(comparable,false))::int AS material_unknown
			FROM paired GROUP BY kind
		), cells AS (
			SELECT kind,a_model,b_model,a_config,b_config,count(*)::int AS n,
				count(*) FILTER(WHERE a_decision='accepted' AND b_decision='accepted')::int AS pp,
				count(*) FILTER(WHERE a_decision='accepted' AND b_decision='escalated')::int AS pr,
				count(*) FILTER(WHERE a_decision='escalated' AND b_decision='accepted')::int AS rp,
				count(*) FILTER(WHERE a_decision='escalated' AND b_decision='escalated')::int AS rr
			FROM paired WHERE comparable GROUP BY 1,2,3,4,5
		)
		SELECT c.kind,coalesce(md5(jsonb_build_array(s.a_model,s.b_model,s.a_config,s.b_config)::text),'unpaired'),
			s.a_model,s.b_model,s.a_config,s.b_config,c.attempts,c.unknown,c.planned,c.missing_a,c.missing_b,c.material_unknown,
			coalesce(s.n,0),coalesce(s.pp,0),coalesce(s.pr,0),coalesce(s.rp,0),coalesce(s.rr,0)
		FROM counts c LEFT JOIN cells s USING(kind)
		ORDER BY c.kind,2`, user, day, cutoff)
	if err != nil {
		return err
	}
	days, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProductionEvaluatorPairDay, error) {
		d := ProductionEvaluatorPairDay{
			Scope: "production", LocalDate: day, AProvider: "d1", BProvider: "jev", AsOf: cutoff,
			SelectionBasis: "persisted evaluator observations; single-provider paths and unverifiable historical attempts are tracked separately",
		}
		err := row.Scan(&d.EvaluationType, &d.SeriesKey, &d.AModel, &d.BModel, &d.AFingerprint, &d.BFingerprint,
			&d.Attempts, &d.UnverifiedAttempts, &d.PlannedPairs, &d.MissingA, &d.MissingB, &d.UnverifiedMaterial,
			&d.ValidPairs, &d.BothPass, &d.AOnlyPass, &d.BOnlyPass, &d.BothReview)
		d.setRates()
		return d, err
	})
	if err != nil {
		return err
	}
	for _, d := range days {
		d.AsOf = time.Time{} // Cutoff is stored separately from metric identity.
		body, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO eval_evaluator_pair_days(user_id,local_date,evaluation_type,series_key,as_of,metrics)
			VALUES($1,$2::date,$3,$4,$5,$6)
			ON CONFLICT(user_id,local_date,evaluation_type,series_key) DO UPDATE
			SET as_of=excluded.as_of,revision=eval_evaluator_pair_days.revision+1,metrics=excluded.metrics
			WHERE eval_evaluator_pair_days.metrics IS DISTINCT FROM excluded.metrics AND eval_evaluator_pair_days.as_of<=excluded.as_of`,
			user, day, d.EvaluationType, d.SeriesKey, cutoff, body); err != nil {
			return err
		}
	}
	return nil
}

func (r *EvaluationLabProductionRepo) ListProductionPairs(ctx context.Context, user string, since, until time.Time) ([]ProductionEvaluatorPairDay, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT metrics,as_of,revision FROM eval_evaluator_pair_days
		WHERE user_id=$1 AND local_date BETWEEN $2::date AND $3::date
		ORDER BY local_date,evaluation_type,series_key LIMIT 5000`, user, since.Format(time.DateOnly), until.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProductionEvaluatorPairDay, error) {
		var result ProductionEvaluatorPairDay
		var asOf time.Time
		var revision int
		if err := row.Scan(&result, &asOf, &revision); err != nil {
			return result, err
		}
		result.AsOf, result.Revision = asOf, revision
		return result, nil
	})
}

type productionPairDetection struct {
	Kind, Series, ABaseline, BBaseline string
	Current, Prior, Baseline           float64
	Count                              int
}

// Only overlapping, explicitly adopted evaluator baseline periods may supply
// the paired disagreement reference. No active baseline is manufactured from
// recent telemetry.
func detectProductionPairChanges(ctx context.Context, tx pgx.Tx, user, day string) error {
	rows, err := tx.Query(ctx, `
		SELECT d.evaluation_type,d.series_key,a.id::text,b.id::text,
			(d.metrics->>'disagreement_rate')::float8,(y.metrics->>'disagreement_rate')::float8,ref.rate,
			(d.metrics->>'valid_pairs')::int
		FROM eval_evaluator_pair_days d
		JOIN eval_evaluator_pair_days y ON y.user_id=d.user_id AND y.evaluation_type=d.evaluation_type
			AND y.series_key=d.series_key AND y.local_date=d.local_date-1
		JOIN eval_production_baselines a ON a.user_id=d.user_id AND a.status='active' AND NOT a.config_unknown
			AND a.evaluation_type=d.evaluation_type AND a.provider='d1' AND a.model_id=d.metrics->>'a_model'
			AND a.comparison_fingerprint=d.metrics->>'a_fingerprint'
		JOIN eval_production_baselines b ON b.user_id=d.user_id AND b.status='active' AND NOT b.config_unknown
			AND b.evaluation_type=d.evaluation_type AND b.provider='jev' AND b.model_id=d.metrics->>'b_model'
			AND b.comparison_fingerprint=d.metrics->>'b_fingerprint'
		CROSS JOIN LATERAL (
			SELECT count(*) AS days, sum((p.metrics->>'a_only_pass')::int+(p.metrics->>'b_only_pass')::int)::float8 /
				nullif(sum((p.metrics->>'valid_pairs')::int),0) AS rate
			FROM eval_evaluator_pair_days p
			WHERE p.user_id=d.user_id AND p.evaluation_type=d.evaluation_type AND p.series_key=d.series_key
			  AND p.local_date BETWEEN greatest(a.period_start,b.period_start) AND least(a.period_end,b.period_end)
			  AND p.metrics->>'comparison_status'='comparable'
		) ref
		WHERE d.user_id=$1 AND d.local_date=$2::date AND d.local_date-1>greatest(a.period_end,b.period_end) AND ref.days>=7
		  AND d.metrics->>'comparison_status'='comparable' AND y.metrics->>'comparison_status'='comparable'`, user, day)
	if err != nil {
		return err
	}
	points, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (productionPairDetection, error) {
		var p productionPairDetection
		err := row.Scan(&p.Kind, &p.Series, &p.ABaseline, &p.BBaseline, &p.Current, &p.Prior, &p.Baseline, &p.Count)
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range points {
		delta, prior := p.Current-p.Baseline, p.Prior-p.Baseline
		series := "production-pair:" + p.Kind + ":" + p.Series + ":" + p.ABaseline + ":" + p.BBaseline
		if !sameProductionDirection(delta, prior, .10) {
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
			SELECT $1,'production',$2,'evaluator_disagreement_shift',$3,'paired-v1','step',$4,$5::date-1,$6,$7,$8,$9,
				jsonb_build_object('severity','warning','a_baseline_id',$3::uuid,'b_baseline_id',$10::uuid,'observed_local_date',$5::text),
				'suspected',$2||':'||$4||':'||$5::text
			WHERE NOT EXISTS (SELECT 1 FROM eval_change_points WHERE user_id=$1 AND series_key=$2 AND direction=$4 AND state<>'resolved')
			ON CONFLICT(dedupe_key) DO NOTHING`, user, series, p.ABaseline, direction, day, p.Baseline, p.Current, delta*100, p.Count, p.BBaseline); err != nil {
			return err
		}
	}
	return nil
}
