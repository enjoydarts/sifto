package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type EvaluationBaselineTransition struct {
	EvalLabAuditDateEvidence
	CurrentSeries     bool     `json:"current_series"`
	ApprovedBaseline  bool     `json:"approved_baseline"`
	BaselineStatus    string   `json:"baseline_status"`
	ComparisonStatus  string   `json:"comparison_status"`
	DegradationKind   string   `json:"degradation_kind,omitempty"`
	Scope             string   `json:"scope"`
	EvaluationType    string   `json:"evaluation_type"`
	Provider          string   `json:"provider"`
	ModelID           string   `json:"model_id"`
	Fingerprint       string   `json:"comparison_fingerprint"`
	State             string   `json:"state"`
	BaselineID        *string  `json:"baseline_id"`
	RetiredBaselineID *string  `json:"retired_baseline_id"`
	PendingID         *string  `json:"pending_baseline_id"`
	PredecessorID     *string  `json:"predecessor_baseline_id"`
	LatestDay         string   `json:"latest_day"`
	EligibleDays      int      `json:"eligible_days"`
	LatestSamples     int      `json:"latest_samples"`
	DegradedReasons   []string `json:"degraded_reasons"`
}

func (r *EvaluationLabProductionRepo) ListProductionTransitions(ctx context.Context, user string, since, until time.Time) ([]EvaluationBaselineTransition, error) {
	return r.listProductionTransitionsAt(ctx, user, since, until, time.Now())
}

func (r *EvaluationLabProductionRepo) listProductionTransitionsAt(ctx context.Context, user string, since, until, asOf time.Time) ([]EvaluationBaselineTransition, error) {
	rows, _, err := r.listProductionTransitionsWithTruncationAt(ctx, user, since, until, asOf, 250)
	return rows, err
}

// ListProductionTransitionsWithTruncation is intended for audit surfaces that
// must disclose when the bounded transition list omitted additional series.
func (r *EvaluationLabProductionRepo) ListProductionTransitionsWithTruncation(ctx context.Context, user string, since, until time.Time) ([]EvaluationBaselineTransition, bool, error) {
	return r.listProductionTransitionsWithTruncationAt(ctx, user, since, until, time.Now(), 250)
}

func (r *EvaluationLabProductionRepo) listProductionTransitionsWithTruncationAt(ctx context.Context, user string, since, until, asOf time.Time, limit int) ([]EvaluationBaselineTransition, bool, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, false, err
	}
	due := auditLatestSignalDue(asOf)
	expectedDay := due
	if until.Before(expectedDay) {
		expectedDay = until
	}
	w := EvalLabAuditWindow{From: since, Until: until.AddDate(0, 0, 1), AsOf: asOf}
	date := auditDateEvidence(w, due, auditNextDailySlot(asOf))
	rows, err := r.db.Query(ctx, `
		WITH observations AS (
			SELECT DISTINCT ON (evaluation_type,provider,model_id,comparison_fingerprint) *
			FROM eval_daily_signals WHERE user_id=$1 AND signal_source='production' AND local_date BETWEEN $2::date AND $3::date
				AND aggregation_complete AND aggregated_at<=$4
			ORDER BY evaluation_type,provider,model_id,comparison_fingerprint,local_date DESC,aggregated_at DESC
		), series AS (
			SELECT evaluation_type,provider,model_id,comparison_fingerprint FROM observations
			UNION
			SELECT evaluation_type,provider,model_id,comparison_fingerprint
			FROM eval_production_baselines WHERE user_id=$1 AND created_at<=$4
				AND metric_key=CASE WHEN provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
		)
		SELECT k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint,coalesce(s.local_date::text,''),
			coalesce(CASE WHEN k.provider='routing' THEN s.review_requested_count+s.direct_continue_count ELSE s.valid_count END,0),
			CASE WHEN b.status='active' THEN b.id::text END,b.predecessor_id::text,pending.id::text,eligible.n::int,eligible.samples>=700,
			CASE WHEN b.status='retired' THEN b.id::text END,
			coalesce(s.config_unknown,b.config_unknown,pending.config_unknown,false),
			CASE WHEN k.provider='routing' THEN (s.review_requested_count+s.direct_continue_count)::float8/nullif(s.unique_routing_attempts,0) END,
			coalesce(b.status,pending.status,'unavailable'),
			coalesce(b.status='active' AND b.baseline_kind='fixed_condition' AND NOT b.config_unknown,false),
			coalesce(s.id IS NOT NULL AND NOT s.config_unknown AND EXISTS (
                SELECT 1 FROM eval_daily_signals observed WHERE observed.user_id=$1 AND observed.signal_source='production'
                    AND (observed.evaluation_type,observed.provider,observed.model_id,observed.comparison_fingerprint)=(k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint)
                    AND observed.aggregation_complete AND NOT observed.config_unknown AND observed.aggregated_at<=$4
                    AND observed.local_date=(SELECT max(latest.local_date) FROM eval_daily_signals latest WHERE latest.user_id=$1 AND latest.signal_source='production'
                        AND (latest.evaluation_type,latest.provider)=(k.evaluation_type,k.provider) AND latest.aggregation_complete AND NOT latest.config_unknown AND latest.aggregated_at<=$4)),false),
			coalesce(h.id IS NOT NULL AND h.baseline_kind='fixed_condition' AND NOT h.config_unknown AND NOT s.config_unknown
				AND s.local_date>h.period_end AND (`+evalLabAuditProductionHistoricalSampleGateSQL+`),false),
			coalesce(b.minimum_daily_count,100),
			(SELECT enabled FROM eval_lab_production_settings WHERE user_id=$1),
			CASE WHEN k.provider='routing' THEN EXISTS (
				SELECT 1 FROM production_evaluation_routes pr WHERE pr.user_id=$1 AND pr.evaluation_type=k.evaluation_type
					AND pr.routing_config_hash=k.comparison_fingerprint
					AND pr.decided_at>=($5::date::timestamp AT TIME ZONE 'Asia/Tokyo')
					AND pr.decided_at<(($5::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo'))
			ELSE EXISTS (
				SELECT 1 FROM item_quality_evaluations q JOIN items i ON i.id=q.item_id JOIN sources src ON src.id=i.source_id
				WHERE src.user_id=$1 AND q.kind=k.evaluation_type AND q.provider=k.provider AND q.model=k.model_id
					AND q.comparison_fingerprint=k.comparison_fingerprint
					AND q.created_at>=($5::date::timestamp AT TIME ZONE 'Asia/Tokyo')
					AND q.created_at<(($5::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
					AND q.updated_at<=least((($5::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')+interval '3 hours',$4))
			END
		FROM series k
		LEFT JOIN observations s USING(evaluation_type,provider,model_id,comparison_fingerprint)
		LEFT JOIN LATERAL (
			SELECT b.* FROM eval_production_baselines b
			WHERE b.user_id=$1 AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=
				(k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint)
				AND b.status IN ('active','retired') AND b.metric_key=CASE WHEN k.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
				AND b.created_at<=$4
			ORDER BY (b.status='active') DESC,b.created_at DESC LIMIT 1
		) b ON true
		LEFT JOIN LATERAL (
			SELECT id,status,config_unknown FROM eval_production_baselines b
			WHERE b.user_id=$1 AND (b.evaluation_type,b.provider,b.model_id,b.comparison_fingerprint)=
				(k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint) AND b.status='pending'
                AND b.baseline_kind='fixed_condition' AND NOT b.config_unknown
				AND b.metric_key=CASE WHEN k.provider='routing' THEN 'escalation_requested_rate' ELSE 'pass_rate' END
				AND b.created_at<=$4
			ORDER BY created_at DESC LIMIT 1
		) pending ON true
		LEFT JOIN eval_production_baselines h ON h.user_id=$1 AND h.id=s.baseline_id
			AND (h.evaluation_type,h.provider,h.model_id,h.comparison_fingerprint)=
				(k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint)
		CROSS JOIN LATERAL (
			SELECT count(DISTINCT d.local_date) AS n, coalesce(sum(d.sample_count),0) AS samples FROM eval_daily_signals d
			WHERE d.user_id=$1 AND d.signal_source='production' AND (d.evaluation_type,d.provider,d.model_id,d.comparison_fingerprint)=
				(k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint)
			AND d.local_date BETWEEN $2::date AND $3::date AND d.aggregation_complete AND d.aggregated_at<=$4 AND NOT d.config_unknown
			AND ((d.provider<>'routing' AND d.pass_rate IS NOT NULL AND d.valid_count>=100)
			 OR (d.provider='routing' AND d.escalation_requested_rate IS NOT NULL AND d.review_requested_count+d.direct_continue_count>=100
			 AND (d.review_requested_count+d.direct_continue_count)::float8/nullif(d.unique_routing_attempts,0)>=.9))
		) eligible
		ORDER BY s.local_date DESC NULLS LAST,k.evaluation_type,k.provider,k.model_id,k.comparison_fingerprint LIMIT $6`,
		user, since.Format(time.DateOnly), until.Format(time.DateOnly), asOf, expectedDay.Format(time.DateOnly), limit+1)
	if err != nil {
		return nil, false, err
	}
	collected, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (EvaluationBaselineTransition, error) {
		out := EvaluationBaselineTransition{Scope: "production", EvalLabAuditDateEvidence: date, DegradedReasons: []string{}}
		var unknown, comparable, retainedLogs, sufficientSamples bool
		var routeCoverage *float64
		var minimum int
		var enabled *bool
		err := row.Scan(&out.EvaluationType, &out.Provider, &out.ModelID, &out.Fingerprint, &out.LatestDay, &out.LatestSamples,
			&out.BaselineID, &out.PredecessorID, &out.PendingID, &out.EligibleDays, &sufficientSamples, &out.RetiredBaselineID, &unknown, &routeCoverage,
			&out.BaselineStatus, &out.ApprovedBaseline, &out.CurrentSeries, &comparable, &minimum, &enabled, &retainedLogs)
		if err != nil {
			return out, err
		}
		// Approval and historical recorded comparison are independent facts.
		out.ComparisonStatus = "unknown"
		if comparable {
			out.ComparisonStatus = "comparable"
		}
		if unknown {
			out.State = "historical_unknown"
			out.ComparisonStatus = "historical_unknown"
			out.BaselineStatus = "historical_unknown"
			out.DegradedReasons = append(out.DegradedReasons, "configuration_unknown")
		} else if out.CurrentSeries && out.ApprovedBaseline {
			out.State = "active"
		} else if out.BaselineStatus == "retired" || (!out.CurrentSeries && out.LatestDay != "") {
			out.State = "retired"
			if out.CurrentSeries {
				out.DegradationKind = "operational_incident"
			}
		} else if out.CurrentSeries && out.PendingID != nil {
			out.State = "pending_review"
			out.DegradationKind = "initial_readiness"
		} else if out.CurrentSeries && out.EligibleDays >= 7 && sufficientSamples {
			out.State = "candidate_required"
			out.DegradationKind = "initial_readiness"
		} else if out.CurrentSeries {
			out.State = "collecting"
			out.BaselineStatus = "collecting"
			out.DegradationKind = "initial_readiness"
		} else {
			out.State = "unavailable"
		}
		if out.LatestDay != "" {
			out.LatestObservedDate = &out.LatestDay
		}
		// A range ending today does not require a signal for the unfinished day.
		switch {
		case enabled != nil && !*enabled:
			out.ObservationStatus = "disabled"
		case expectedDay.Before(since):
			out.ObservationStatus = "not_due"
		case out.LatestDay >= expectedDay.Format(time.DateOnly):
			out.ObservationStatus = "observed"
		case out.CurrentSeries && enabled != nil && *enabled && retainedLogs:
			out.ObservationStatus = "missing"
			out.DegradedReasons = append(out.DegradedReasons, "latest_day_missing")
			out.DegradationKind = "operational_incident"
		}
		if out.CurrentSeries && out.LatestDay != "" {
			if out.LatestSamples < minimum {
				out.DegradedReasons = append(out.DegradedReasons, "insufficient_latest_samples")
			}
			if out.Provider == "routing" && (routeCoverage == nil || *routeCoverage < .90) {
				out.DegradedReasons = append(out.DegradedReasons, "routing_coverage_low")
			}
			if !out.ApprovedBaseline {
				out.DegradedReasons = append(out.DegradedReasons, "approved_baseline_missing")
			}
			if out.ApprovedBaseline && (out.LatestSamples < minimum || out.Provider == "routing" && (routeCoverage == nil || *routeCoverage < .90)) {
				out.DegradationKind = "operational_incident"
			}
		}
		return out, nil
	})
	if err != nil {
		return nil, false, err
	}
	truncated := len(collected) > limit
	if truncated {
		collected = collected[:limit]
	}
	return collected, truncated, nil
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
