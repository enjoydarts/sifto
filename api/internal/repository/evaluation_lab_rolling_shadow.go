package repository

import (
	"context"
	"time"

	"github.com/enjoydarts/sifto/api/internal/rollingbaseline"
	"github.com/jackc/pgx/v5"
)

// Persist the shadow result separately so detector evidence never changes the
// daily signal revision, existing alert state or delivery behavior.
func recordProductionRollingShadow(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) error {
	checkStarted := time.Now().UTC()
	type point struct {
		id, kind, provider, model, fingerprint string
		baselineID                             *string
		cutoff                                 time.Time
		revision, count, minimum               int
		rate                                   *float64
		unknown, complete, fixedReady          bool
	}
	rows, err := tx.Query(ctx, `SELECT s.id::text,s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint,s.aggregated_at,s.revision,s.valid_count,s.pass_rate,s.config_unknown,s.aggregation_complete,coalesce(b.minimum_daily_count,100),coalesce(b.status='active' AND NOT b.config_unknown AND b.period_end<s.local_date,false),b.id::text
	 FROM eval_daily_signals s LEFT JOIN eval_production_baselines b ON b.id=s.baseline_id AND b.user_id=s.user_id WHERE s.user_id=$1 AND s.local_date=$2::date AND s.signal_source='production' AND s.provider<>'routing' AND s.aggregated_at<=$3`, user, day, cutoff)
	if err != nil {
		return err
	}
	points, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (point, error) {
		var p point
		err := row.Scan(&p.id, &p.kind, &p.provider, &p.model, &p.fingerprint, &p.cutoff, &p.revision, &p.count, &p.rate, &p.unknown, &p.complete, &p.minimum, &p.fixedReady, &p.baselineID)
		return p, err
	})
	if err != nil {
		return err
	}
	for _, p := range points {
		series := p.kind + "/" + p.provider + "/" + p.model + "/" + p.fingerprint + "/pass_rate/ratio"
		rows, err := tx.Query(ctx, `SELECT s.local_date::text,v.snapshot FROM eval_daily_signals s CROSS JOIN LATERAL (
		 SELECT snapshot FROM (SELECT s.aggregated_at AS cutoff,s.revision,to_jsonb(s) AS snapshot UNION ALL SELECT r.aggregation_cutoff,r.revision,r.snapshot FROM eval_daily_signal_revisions r WHERE r.signal_day_id=s.id) revisions WHERE revisions.cutoff <= $7 ORDER BY revisions.cutoff DESC,revisions.revision DESC LIMIT 1) v
		 WHERE s.user_id=$1 AND s.signal_source='production' AND s.evaluation_type=$2 AND s.provider=$3 AND s.model_id=$4 AND s.comparison_fingerprint=$5 AND s.local_date<=$6::date ORDER BY s.local_date`, user, p.kind, p.provider, p.model, p.fingerprint, day, p.cutoff)
		if err != nil {
			return err
		}
		type snapshot struct {
			Cutoff   time.Time `json:"aggregated_at"`
			Revision int       `json:"revision"`
			Rate     *float64  `json:"pass_rate"`
			Count    int       `json:"valid_count"`
			Unknown  bool      `json:"config_unknown"`
			Complete bool      `json:"aggregation_complete"`
		}
		observations, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (rollingbaseline.Observation, error) {
			var raw string
			var s snapshot
			var o rollingbaseline.Observation
			err := row.Scan(&raw, &s)
			if err != nil {
				return o, err
			}
			o.Day, err = time.ParseInLocation(time.DateOnly, raw, evaluationReportingZone)
			o.Series = series
			o.Cutoff = s.Cutoff
			o.Revision = s.Revision
			o.ValidCount = s.Count
			o.Eligible = !s.Unknown && s.Complete && s.Rate != nil && s.Count >= p.minimum && p.fingerprint != ""
			o.Reason = "configuration_or_minimum_count"
			if s.Rate != nil {
				o.Value = *s.Rate
			}
			return o, err
		})
		if err != nil {
			return err
		}
		if len(observations) == 0 {
			continue
		}
		e := rollingbaseline.EvaluateSeries(observations, rollingbaseline.DefaultConfig())
		fixedStatus := "baseline_missing"
		if p.fixedReady {
			fixedStatus = "comparable"
		}
		if !p.complete || p.rate == nil || p.count < p.minimum {
			fixedStatus = "insufficient_data"
		}
		if p.unknown {
			fixedStatus = "configuration_unknown"
		}
		hybridStatus := "not_ready"
		if fixedStatus == "comparable" && (e.Status == "in_band" || e.Status == "candidate") {
			hybridStatus = "ready"
		}
		_, err = tx.Exec(ctx, `INSERT INTO eval_production_rolling_shadow(signal_day_id,revision,aggregation_cutoff,evidence) VALUES($1,$2,$3,jsonb_build_object('rolling_baseline',$4::jsonb,'fixed_status',$5::text,'hybrid_status',$6::text)) ON CONFLICT(signal_day_id,revision) DO NOTHING`, p.id, p.revision, p.cutoff, e, fixedStatus, hybridStatus)
		if err != nil {
			return err
		}
		rollingStatus, rollingReason, rollingAlert := "skipped", e.Status, false
		if e.Status == "in_band" || e.Status == "candidate" {
			rollingStatus, rollingReason, rollingAlert = "success", "", e.Status == "candidate"
		}
		if err := upsertEvalDetectorCheckReceipt(ctx, tx, user, day, "production_rolling", series, &p.id, p.revision, p.baselineID, rollingbaseline.AlgorithmVersion, rollingStatus, rollingReason, rollingAlert, checkStarted); err != nil {
			return err
		}
		hybridStatus, hybridReason, hybridAlert := "skipped", fixedStatus, false
		if fixedStatus == "comparable" {
			hybridReason = e.Status
			if e.Status == "in_band" || e.Status == "candidate" {
				hybridStatus, hybridReason = "success", ""
				hybridAlert = e.Status == "candidate"
			}
		}
		if err := upsertEvalDetectorCheckReceipt(ctx, tx, user, day, "production_hybrid", series, &p.id, p.revision, p.baselineID, rollingbaseline.AlgorithmVersion, hybridStatus, hybridReason, hybridAlert, checkStarted); err != nil {
			return err
		}
	}
	return nil
}

// The shadow readiness report is intentionally independent of operational
// health and does not count warm-up as a production incident.
func rollingShadowReadiness(ctx context.Context, tx pgx.Tx, user string, w EvalLabAuditWindow) (map[string]any, error) {
	var result map[string]any
	err := tx.QueryRow(ctx, `WITH golden AS (
	 SELECT DISTINCT ON (plan->'manifest'->>'comparison_fingerprint') aggregate_metrics->'rolling_baseline'->>'status' status, aggregate_metrics->>'fixed_status' fixed_status,aggregate_metrics->>'hybrid_status' hybrid_status
	 FROM eval_runs WHERE user_id=$1 AND run_mode='pinned_daily' AND rolling_version_id IS NULL AND finished_at<=$2 AND scheduled_for BETWEEN $3::date AND $4::date ORDER BY plan->'manifest'->>'comparison_fingerprint',scheduled_for DESC,finished_at DESC),
	 production AS (SELECT DISTINCT ON (s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint) sh.evidence->'rolling_baseline'->>'status' status,sh.evidence->>'fixed_status' fixed_status,sh.evidence->>'hybrid_status' hybrid_status
	 FROM eval_daily_signals s LEFT JOIN eval_production_rolling_shadow sh ON sh.signal_day_id=s.id AND sh.revision=s.revision AND sh.aggregation_cutoff<=$2 WHERE s.user_id=$1 AND s.local_date BETWEEN $3::date AND $4::date AND s.aggregated_at<=$2 AND s.provider<>'routing' ORDER BY s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint,s.local_date DESC),
	 rows AS (SELECT 'golden' scope,* FROM golden UNION ALL SELECT 'production',* FROM production), counts AS (SELECT scope,coalesce(status,'not_evaluated') status,coalesce(fixed_status,'not_evaluated') fixed_status,coalesce(hybrid_status,'not_ready') hybrid_status,count(*) count FROM rows GROUP BY scope,status,fixed_status,hybrid_status)
	 SELECT jsonb_build_object('shadow',true,'readiness',coalesce(jsonb_agg(to_jsonb(counts) ORDER BY scope,status,fixed_status,hybrid_status),'[]'::jsonb)) FROM counts`, user, w.AsOf, w.From.Format(time.DateOnly), w.Until.Format(time.DateOnly)).Scan(&result)
	return result, err
}

func loadGoldenReplayDay(ctx context.Context, tx pgx.Tx, user, day string, cutoff time.Time) ([]evaluationReplayDatum, error) {
	rows, err := tx.Query(ctx, `WITH latest_runs AS (
	 SELECT DISTINCT ON (r.dataset_version_id,r.plan->'manifest'->>'comparison_fingerprint',r.plan->>'case_set_hash') r.*
	 FROM eval_runs r WHERE r.user_id=$1 AND r.scheduled_for=$2::date AND r.finished_at<=$3
	 AND r.run_mode='pinned_daily' AND r.rolling_version_id IS NULL AND coalesce((r.plan->>'full')::boolean,false)
	 ORDER BY r.dataset_version_id,r.plan->'manifest'->>'comparison_fingerprint',r.plan->>'case_set_hash',r.finished_at DESC,r.id DESC
	 ) SELECT fingerprint,provider,model,kind,pass_count,valid_count,coverage FROM (
	 SELECT (r.plan->'manifest'->>'comparison_fingerprint')||'/'||r.dataset_version_id::text||'/'||coalesce(r.plan->>'case_set_hash','')||'/'||x.signature fingerprint,
	 r.plan->'manifest'->>'provider' provider,r.plan->'manifest'->>'requested_model' model,d.evaluation_type kind,r.pass_count,r.valid_count,r.coverage,r.finished_at,r.id
	 FROM latest_runs r JOIN eval_dataset_versions dv ON dv.id=r.dataset_version_id JOIN eval_datasets d ON d.id=dv.dataset_id AND d.user_id=r.user_id CROSS JOIN LATERAL (SELECT md5(jsonb_agg(jsonb_build_array(case_key,manifest->>'request_hash') ORDER BY case_key)::text) signature,bool_and(coalesce(manifest->>'request_hash','')<>'') complete FROM eval_run_results WHERE run_id=r.id AND status IN ('pass','review')) x
	 WHERE r.status='completed' AND r.planned_count=50 AND r.valid_count>=45 AND r.coverage>=.9 AND x.complete AND coalesce(r.plan->'manifest'->>'comparison_fingerprint','')<>'' AND coalesce(r.plan->>'case_set_hash','')<>''
	 ) runs WHERE provider IS NOT NULL AND model IS NOT NULL AND kind IS NOT NULL ORDER BY fingerprint,finished_at DESC,id DESC`, user, day, cutoff)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (evaluationReplayDatum, error) {
		d := evaluationReplayDatum{Scope: "golden", Metric: "pass_rate", Revision: 1}
		err := row.Scan(&d.Fingerprint, &d.Provider, &d.Model, &d.Kind, &d.Numerator, &d.Denominator, &d.Coverage)
		return d, err
	})
}
