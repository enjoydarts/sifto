package evaluationlab

import (
	"context"
	"time"

	"github.com/enjoydarts/sifto/api/internal/rollingbaseline"
	"github.com/jackc/pgx/v5"
)

// Golden observations are comparable only if the same valid case keys and
// request hashes are present. The exact series is identified by their digest.
func recordGoldenRollingShadow(ctx context.Context, tx pgx.Tx, run string) error {
	var user, dataset, fingerprint, caseSet, day, mode, status string
	var finished time.Time
	var full, rolling bool
	var planned, validCount, passes int
	var coverage float64
	var baselineID, fixedStatus string
	if err := tx.QueryRow(ctx, `SELECT user_id::text,dataset_version_id::text,coalesce(plan->'manifest'->>'comparison_fingerprint',''),coalesce(plan->>'case_set_hash',''),scheduled_for::text,run_mode,status,finished_at,coalesce((plan->>'full')::boolean,false),rolling_version_id IS NOT NULL,planned_count,valid_count,pass_count,coalesce(coverage,0),coalesce(baseline_id::text,''),coalesce(aggregate_metrics->'baseline_comparison'->>'status','baseline_missing') FROM eval_runs WHERE id=$1`, run).Scan(&user, &dataset, &fingerprint, &caseSet, &day, &mode, &status, &finished, &full, &rolling, &planned, &validCount, &passes, &coverage, &baselineID, &fixedStatus); err != nil {
		return err
	}
	if mode != "pinned_daily" || rolling || !full {
		return nil
	}
	local := time.FixedZone("JST", 9*3600)
	date, err := time.ParseInLocation(time.DateOnly, day, local)
	if err != nil {
		return err
	}
	var signature string
	var completeHashes bool
	if err := tx.QueryRow(ctx, `SELECT md5(coalesce(jsonb_agg(jsonb_build_array(case_key,manifest->>'request_hash') ORDER BY case_key)::text,'')),coalesce(bool_and(coalesce(manifest->>'request_hash','')<>''),false) FROM eval_run_results WHERE run_id=$1 AND status IN ('pass','review')`, run).Scan(&signature, &completeHashes); err != nil {
		return err
	}
	series := dataset + "/" + fingerprint + "/" + caseSet + "/" + signature
	current := rollingbaseline.Observation{Day: date, Cutoff: finished, Revision: 1, Series: series, Eligible: status == "completed" && frozenGoldenReady(planned, validCount, coverage) && completeHashes && fingerprint != "" && caseSet != "", ValidCount: validCount, Reason: "golden_case_coverage_or_configuration"}
	if validCount > 0 {
		current.Value = float64(passes) / float64(validCount)
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (r.scheduled_for) r.scheduled_for::text,r.finished_at,r.valid_count,r.pass_count,coalesce(r.coverage,0),r.planned_count,r.status,x.signature,x.complete
	 FROM eval_runs r CROSS JOIN LATERAL (SELECT md5(coalesce(jsonb_agg(jsonb_build_array(case_key,manifest->>'request_hash') ORDER BY case_key)::text,'')) signature,coalesce(bool_and(coalesce(manifest->>'request_hash','')<>''),false) complete FROM eval_run_results WHERE run_id=r.id AND status IN ('pass','review')) x
	 WHERE r.user_id=$1 AND r.dataset_version_id=$2 AND r.plan->'manifest'->>'comparison_fingerprint'=$3 AND r.plan->>'case_set_hash'=$4 AND r.run_mode='pinned_daily' AND r.rolling_version_id IS NULL AND coalesce((r.plan->>'full')::boolean,false) AND r.scheduled_for<$5::date AND r.finished_at<=$6 AND r.status IN ('completed','partial','failed') ORDER BY r.scheduled_for,r.finished_at DESC,r.id DESC`, user, dataset, fingerprint, caseSet, day, finished)
	if err != nil {
		return err
	}
	history, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rollingbaseline.Observation, error) {
		var o rollingbaseline.Observation
		var raw, st, sig string
		var p, pl int
		var cov float64
		var hashes bool
		err := r.Scan(&raw, &o.Cutoff, &o.ValidCount, &p, &cov, &pl, &st, &sig, &hashes)
		if err != nil {
			return o, err
		}
		o.Day, err = time.ParseInLocation(time.DateOnly, raw, local)
		o.Series = dataset + "/" + fingerprint + "/" + caseSet + "/" + sig
		o.Revision = 1
		o.Eligible = st == "completed" && frozenGoldenReady(pl, o.ValidCount, cov) && hashes && sig == signature
		if o.ValidCount > 0 {
			o.Value = float64(p) / float64(o.ValidCount)
		}
		return o, err
	})
	if err != nil {
		return err
	}
	var exact []rollingbaseline.Observation
	for _, prior := range history {
		if prior.Series == current.Series {
			exact = append(exact, prior)
		}
	}
	e := rollingbaseline.EvaluateSeries(append(exact, current), rollingbaseline.DefaultConfig())
	hybrid := "not_ready"
	if fixedStatus == "comparable" && (e.Status == "candidate" || e.Status == "in_band") {
		hybrid = "ready"
	}
	_, err = tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object('rolling_baseline',$2::jsonb,'fixed_status',$3::text,'hybrid_status',$4::text) WHERE id=$1`, run, e, fixedStatus, hybrid)
	return err
}
