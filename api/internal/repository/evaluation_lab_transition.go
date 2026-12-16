package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type EvaluationBaselineTransition struct {
	Scope           string   `json:"scope"`
	EvaluationType  string   `json:"evaluation_type"`
	Provider        string   `json:"provider"`
	ModelID         string   `json:"model_id"`
	Fingerprint     string   `json:"comparison_fingerprint"`
	State           string   `json:"state"`
	BaselineID      *string  `json:"baseline_id"`
	PendingID       *string  `json:"pending_baseline_id"`
	PredecessorID   *string  `json:"predecessor_baseline_id"`
	LatestDay       string   `json:"latest_day"`
	EligibleDays    int      `json:"eligible_days"`
	LatestSamples   int      `json:"latest_samples"`
	DegradedReasons []string `json:"degraded_reasons"`
}

func (r *EvaluationLabProductionRepo) ListProductionTransitions(ctx context.Context, user string, since, until time.Time) ([]EvaluationBaselineTransition, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		WITH series AS (
			SELECT DISTINCT ON (evaluation_type,provider,model_id,comparison_fingerprint)
				evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,local_date,
				CASE WHEN provider='routing' THEN review_requested_count+direct_continue_count ELSE valid_count END AS n,
				CASE WHEN provider='routing' THEN (review_requested_count+direct_continue_count)::float8/nullif(unique_routing_attempts,0) END AS route_coverage
			FROM eval_daily_signals WHERE user_id=$1 AND local_date BETWEEN $2::date AND $3::date
			ORDER BY evaluation_type,provider,model_id,comparison_fingerprint,local_date DESC
		)
		SELECT s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint,s.local_date::text,s.n,
			active.id::text,active.predecessor_id::text,pending.id::text,eligible.n::int,s.config_unknown,s.route_coverage
		FROM series s
		LEFT JOIN LATERAL (
			SELECT b.id,b.predecessor_id,b.period_end FROM eval_production_baselines b
			WHERE b.user_id=$1 AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=
				(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint) AND b.status='active' LIMIT 1
		) active ON true
		LEFT JOIN LATERAL (
			SELECT id FROM eval_production_baselines b
			WHERE b.user_id=$1 AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=
				(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint) AND b.status='pending'
			ORDER BY created_at DESC LIMIT 1
		) pending ON true
		CROSS JOIN LATERAL (
			SELECT count(DISTINCT d.local_date) AS n FROM eval_daily_signals d
			WHERE d.user_id=$1 AND (d.evaluation_type,d.provider,d.model_id,d.comparison_fingerprint)=
				(s.evaluation_type,s.provider,s.model_id,s.comparison_fingerprint)
			AND d.local_date BETWEEN $2::date AND $3::date AND d.aggregation_complete
			AND ((d.provider<>'routing' AND d.valid_count>=100)
			 OR (d.provider='routing' AND d.review_requested_count+d.direct_continue_count>=100
			 AND (d.review_requested_count+d.direct_continue_count)::float8/nullif(d.unique_routing_attempts,0)>=.9))
		) eligible
		ORDER BY s.local_date DESC,s.evaluation_type,s.provider,s.model_id LIMIT 250`, user, since.Format(time.DateOnly), until.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (EvaluationBaselineTransition, error) {
		out := EvaluationBaselineTransition{Scope: "production", DegradedReasons: []string{}}
		var unknown bool
		var routeCoverage *float64
		err := row.Scan(&out.EvaluationType, &out.Provider, &out.ModelID, &out.Fingerprint, &out.LatestDay, &out.LatestSamples,
			&out.BaselineID, &out.PredecessorID, &out.PendingID, &out.EligibleDays, &unknown, &routeCoverage)
		switch {
		case out.BaselineID != nil:
			out.State = "active"
		case out.PendingID != nil || out.EligibleDays >= 7:
			out.State = "pending_review"
		default:
			out.State = "collecting"
		}
		if unknown {
			out.DegradedReasons = append(out.DegradedReasons, "configuration_unknown")
		}
		if out.LatestSamples < 100 {
			out.DegradedReasons = append(out.DegradedReasons, "insufficient_latest_samples")
		}
		if out.Provider == "routing" && (routeCoverage == nil || *routeCoverage < .90) {
			out.DegradedReasons = append(out.DegradedReasons, "routing_coverage_low")
		}
		if out.LatestDay != until.Format(time.DateOnly) {
			out.DegradedReasons = append(out.DegradedReasons, "latest_day_missing")
		}
		if out.BaselineID == nil {
			out.DegradedReasons = append(out.DegradedReasons, "approved_baseline_missing")
		}
		return out, err
	})
}

func (r *EvaluationLabProductionRepo) ApproveBaseline(ctx context.Context, user, baselineID string, actor *string, reason string) error {
	return r.activateProductionBaseline(ctx, user, baselineID, actor, reason, false)
}

func (r *EvaluationLabProductionRepo) RestoreProductionBaseline(ctx context.Context, user, baselineID string, actor *string, reason string) error {
	return r.activateProductionBaseline(ctx, user, baselineID, actor, reason, true)
}

func (r *EvaluationLabProductionRepo) activateProductionBaseline(ctx context.Context, user, baselineID string, actor *string, reason string, restore bool) error {
	reason = strings.TrimSpace(reason)
	if actor == nil || *actor == "" || reason == "" || len(reason) > 2000 {
		return fmt.Errorf("an administrator and a reason are required to adopt a production baseline")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sifto-production-eval:' || $1::text,0))`, user); err != nil {
		return err
	}
	status, action := "pending", "production_baseline_approved"
	if restore {
		status, action = "retired", "production_baseline_restored"
	}
	var kind, provider, model, fingerprint string
	if err := tx.QueryRow(ctx, `SELECT evaluation_type,provider,model_id,comparison_fingerprint
		FROM eval_production_baselines WHERE id=$1 AND user_id=$2 AND status=$3 FOR UPDATE`,
		baselineID, user, status).Scan(&kind, &provider, &model, &fingerprint); err != nil {
		return err
	}
	var previous *string
	if err := tx.QueryRow(ctx, `SELECT (
		SELECT id::text FROM eval_production_baselines
		WHERE user_id=$1 AND evaluation_type=$2 AND provider=$3 AND model_id=$4 AND comparison_fingerprint=$5 AND status='active'
	)`, user, kind, provider, model, fingerprint).Scan(&previous); err != nil {
		return err
	}
	if restore {
		matching := model == reviewWorkloadVersion && fingerprint == reviewWorkloadVersion
		if provider != reviewWorkloadProvider {
			if err := tx.QueryRow(ctx, `SELECT coalesce((
				SELECT comparison_fingerprint=$5 AND NOT config_unknown FROM eval_daily_signals
				WHERE user_id=$1 AND evaluation_type=$2 AND provider=$3 AND model_id=$4 ORDER BY local_date DESC,aggregated_at DESC LIMIT 1
			),false)`, user, kind, provider, model, fingerprint).Scan(&matching); err != nil {
				return err
			}
		}
		if previous == nil || !matching {
			return fmt.Errorf("only a retired baseline matching the current observed comparison series can be restored")
		}
	}
	if previous != nil {
		if _, err := tx.Exec(ctx, `UPDATE eval_production_baselines SET status='retired',retired_at=now() WHERE id=$1 AND user_id=$2`, *previous, user); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE eval_production_baselines SET status='active',approved_by=$3::uuid,reason=$4,activated_at=now(),
		retired_at=NULL,predecessor_id=CASE WHEN $6 THEN predecessor_id ELSE $5::uuid END WHERE id=$1 AND user_id=$2`,
		baselineID, user, *actor, reason, previous, restore); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details)
		VALUES($1,$2,jsonb_build_object('baseline_id',$3::uuid,'previous_active_id',$4::uuid,'reason',$5::text,'actor_id',$6::uuid))`,
		user, action, baselineID, previous, reason, *actor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
