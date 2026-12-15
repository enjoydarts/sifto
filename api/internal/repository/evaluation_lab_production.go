package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type EvaluationLabProductionRepo struct{ db *pgxpool.Pool }

func NewEvaluationLabProductionRepo(db *pgxpool.Pool) *EvaluationLabProductionRepo {
	return &EvaluationLabProductionRepo{db: db}
}

type ProductionDailySignal struct {
	ID                    string         `json:"id"`
	SignalSource          string         `json:"signal_source"`
	LocalDate             time.Time      `json:"local_date"`
	Timezone              string         `json:"timezone"`
	EvaluationType        string         `json:"evaluation_type"`
	Provider              string         `json:"provider"`
	ModelID               string         `json:"model_id"`
	Configuration         map[string]any `json:"configuration"`
	AggregationCutoff     time.Time      `json:"aggregation_cutoff"`
	Revision              int            `json:"revision"`
	ComparisonFingerprint string         `json:"comparison_fingerprint"`
	MetricKey             string         `json:"metric_key"`
	ConfigUnknown         bool           `json:"config_unknown"`
	ValidCount            int            `json:"valid_count"`
	PassCount             int            `json:"pass_count"`
	ReviewCount           int            `json:"review_count"`
	ErrorCount            int            `json:"error_count"`
	PassRate              *float64       `json:"pass_rate"`
	BaselineRate          *float64       `json:"baseline_rate"`
	DeltaPP               *float64       `json:"delta_pp"`
	CriterionDistribution map[string]any `json:"criterion_distribution"`
	UniqueRoutes          int            `json:"unique_routing_attempts"`
	ReviewRequested       int            `json:"review_requested_count"`
	DirectContinue        int            `json:"direct_continue_count"`
	RoutingErrors         int            `json:"routing_error_count"`
	RoutingUnknown        int            `json:"routing_unknown_count"`
	ReviewDispatched      int            `json:"review_dispatched_count"`
	ReviewCompleted       int            `json:"review_completed_count"`
	FollowupCoverage      *float64       `json:"followup_coverage"`
	ReviewRequestedRate   *float64       `json:"review_requested_rate"`
	ReviewDispatchedRate  *float64       `json:"review_dispatched_rate"`
	ReviewCompletedRate   *float64       `json:"review_completed_rate"`
	AvgCostUSD            *float64       `json:"avg_cost_usd"`
	SampleCount           int            `json:"sample_count"`
}

func (r *EvaluationLabProductionRepo) Enabled(ctx context.Context, userID string) (bool, error) {
	var enabled bool
	err := r.db.QueryRow(ctx, `SELECT COALESCE((SELECT enabled FROM eval_lab_production_settings WHERE user_id=$1),false)`, userID).Scan(&enabled)
	return enabled, err
}

func (r *EvaluationLabProductionRepo) SetEnabled(ctx context.Context, userID string, enabled bool, actor *string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO eval_lab_production_settings(user_id,enabled,updated_by) VALUES($1,$2,$3)
	 ON CONFLICT(user_id) DO UPDATE SET enabled=EXCLUDED.enabled,updated_by=EXCLUDED.updated_by,updated_at=now()`, userID, enabled, actor); err != nil {
		return err
	}
	details, err := json.Marshal(map[string]any{"enabled": enabled, "actor_id": actor})
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1,$2,$3)`, userID, "production_monitor_setting_changed", details); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *EvaluationLabProductionRepo) ListEnabledUsers(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT user_id::text FROM eval_lab_production_settings WHERE enabled=true ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		users = append(users, id)
	}
	return users, rows.Err()
}

// RecordRoute inserts one logical route decision. Repeated workflow delivery for the same
// item/type/attempt is idempotent and cannot inflate daily routing denominators.
func (r *EvaluationLabProductionRepo) RecordRoute(ctx context.Context, itemID, triggerID, kind string, attempt int, decision, reason, acceptedProvider, configHash string, decidedAt time.Time) error {
	key := fmt.Sprintf("%s:%s:%s:%d", itemID, kind, triggerID, attempt)
	_, err := r.db.Exec(ctx, `
		INSERT INTO production_evaluation_routes(user_id,item_id,evaluation_type,trigger_id,attempt_index,routing_attempt_id,routing_config_hash,provider,model_id,decision,decision_reason,decided_at)
		SELECT s.user_id,i.id,$2,$3,$4,$5,
		 CASE WHEN $10::text='' THEN NULL ELSE 'routing:'||md5($10::text||':'||
		    coalesce(nullif(us.jev_api_key_enc,'') IS NOT NULL,false)::text||':'||
		    coalesce(nullif(us.d1_api_key_enc,'') IS NOT NULL,false)::text) END,
		 CASE WHEN $6='continue' THEN $9 ELSE 'combined' END,
		 CASE WHEN $6='continue' THEN (SELECT q.model FROM item_quality_evaluations q WHERE q.item_id=i.id AND q.kind=$2 AND q.attempt_index=$4 AND q.provider=$9 AND q.decision='accepted' ORDER BY q.created_at DESC LIMIT 1) ELSE 'combined-routing' END,
		 $6,NULLIF($7,''),$8 FROM items i JOIN sources s ON s.id=i.source_id LEFT JOIN user_settings us ON us.user_id=s.user_id WHERE i.id=$1
		ON CONFLICT(item_id,evaluation_type,trigger_id,attempt_index) DO NOTHING`, itemID, kind, triggerID, attempt, key, decision, reason, decidedAt, acceptedProvider, configHash)
	return err
}

func (r *EvaluationLabProductionRepo) MarkReviewDispatched(ctx context.Context, itemID, triggerID, kind string, attempt int, jobID string, at time.Time) error {
	_, err := r.db.Exec(ctx, `UPDATE production_evaluation_routes SET detailed_review_job_id=NULLIF($5,''), dispatched_at=COALESCE(dispatched_at,$6) WHERE item_id=$1 AND trigger_id=$2 AND evaluation_type=$3 AND attempt_index=$4`, itemID, triggerID, kind, attempt, jobID, at)
	return err
}

func (r *EvaluationLabProductionRepo) MarkReviewCompleted(ctx context.Context, itemID, triggerID, kind string, attempt int, status string, at time.Time) error {
	_, err := r.db.Exec(ctx, `UPDATE production_evaluation_routes SET completed_at=COALESCE(completed_at,$6), completion_status=$5 WHERE item_id=$1 AND trigger_id=$2 AND evaluation_type=$3 AND attempt_index=$4 AND dispatched_at IS NOT NULL`, itemID, triggerID, kind, attempt, status, at)
	return err
}

// AggregateDay recomputes one JST day from persisted production evaluator and route
// records. Historical unknown configuration remains explicitly unknown.
func (r *EvaluationLabProductionRepo) AggregateDay(ctx context.Context, userID string, day time.Time) error {
	localDay := day.In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02")
	_, err := r.db.Exec(ctx, `
		WITH evaluator AS (
		 SELECT (q.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,q.kind,q.provider,q.model,
		        q.gate_policy_version,COALESCE(q.comparison_fingerprint,'unknown:'||md5(q.kind||':'||q.provider||':'||q.model||':'||q.gate_policy_version)) AS comparison_fingerprint,
		        bool_or(q.comparison_fingerprint IS NULL) AS config_unknown,
		        jsonb_build_object('dataset_version_id',NULL,'dataset_hash',NULL,'gate_policy_version',q.gate_policy_version,
		         'requested_model',min(q.requested_model),'prompt_hash',min(q.prompt_hash),'rubric_hash',min(q.rubric_hash),
		         'format_hash',min(q.format_hash),'decision_rules_hash',min(q.decision_rules_hash),'execution_config_hash',min(q.execution_config_hash)) AS configuration,
	        count(*) FILTER (WHERE decision IN ('accepted','escalated'))::int AS valid_count,
		        count(*) FILTER (WHERE decision='accepted')::int AS pass_count,
		        count(*) FILTER (WHERE decision='escalated')::int AS review_count,
		        count(*) FILTER (WHERE decision='error')::int AS error_count,
		        count(*) FILTER (WHERE escalation_reason IN ('low_score','low_dimension_score','low_confidence','critical_dimension_low'))::int AS low_score_count,
		        avg(estimated_cost_usd) AS avg_cost
		 FROM item_quality_evaluations q
		 WHERE (q.created_at AT TIME ZONE 'Asia/Tokyo')::date=$2::date
		   AND EXISTS (SELECT 1 FROM items i JOIN sources s ON s.id=i.source_id WHERE i.id=q.item_id AND s.user_id=$1::uuid)
		 GROUP BY 1,2,3,4,5,q.comparison_fingerprint
		), criteria AS (
		 SELECT local_date,kind,provider,model,gate_policy_version,comparison_fingerprint,
	        jsonb_object_agg(dimension_key,jsonb_build_object('count',n,'mean',mean_score,'p10',p10,'p90',p90,'threshold_count',threshold_count,'low_count',low_count,'low_rate',low_rate)) AS criterion_distribution
		 FROM (
		   SELECT (q.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,q.kind,q.provider,q.model,q.gate_policy_version,
		          COALESCE(q.comparison_fingerprint,'unknown:'||md5(q.kind||':'||q.provider||':'||q.model||':'||q.gate_policy_version)) AS comparison_fingerprint,
		          d.key AS dimension_key,count(*) AS n,avg((d.value->>'score')::double precision) AS mean_score,
	          count(*) FILTER (WHERE q.dimension_thresholds_json ? d.key) AS threshold_count,
	          count(*) FILTER (WHERE q.dimension_thresholds_json ? d.key AND (d.value->>'score')::double precision < (q.dimension_thresholds_json->>d.key)::double precision) AS low_count,
		          CASE WHEN count(*) FILTER (WHERE q.dimension_thresholds_json ? d.key)=0 THEN NULL ELSE
		            count(*) FILTER (WHERE q.dimension_thresholds_json ? d.key AND (d.value->>'score')::double precision < (q.dimension_thresholds_json->>d.key)::double precision)::float /
		            count(*) FILTER (WHERE q.dimension_thresholds_json ? d.key) END AS low_rate,
		          percentile_cont(0.10) WITHIN GROUP (ORDER BY (d.value->>'score')::double precision) AS p10,
		          percentile_cont(0.90) WITHIN GROUP (ORDER BY (d.value->>'score')::double precision) AS p90
		   FROM item_quality_evaluations q CROSS JOIN LATERAL jsonb_each(q.dimensions_json) d
		   WHERE (q.created_at AT TIME ZONE 'Asia/Tokyo')::date=$2::date AND d.value ? 'score'
		     AND EXISTS (SELECT 1 FROM items i JOIN sources s ON s.id=i.source_id WHERE i.id=q.item_id AND s.user_id=$1::uuid)
		   GROUP BY 1,2,3,4,5,q.comparison_fingerprint,7
		 ) by_criterion GROUP BY local_date,kind,provider,model,gate_policy_version,comparison_fingerprint
		), routes AS (
		 SELECT (decided_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date, evaluation_type,
		        COALESCE(routing_config_hash,'unknown:routing') AS route_fingerprint,(routing_config_hash IS NULL) AS config_unknown,
		        count(*)::int AS total,
		        count(*) FILTER (WHERE decision='review_requested')::int AS requested,
		        count(*) FILTER (WHERE decision='continue')::int AS continued,
		        count(*) FILTER (WHERE decision='error')::int AS errors,
		        count(*) FILTER (WHERE decision='unknown')::int AS unknown,
		        count(*) FILTER (WHERE dispatched_at IS NOT NULL)::int AS dispatched,
		        count(*) FILTER (WHERE completion_status='completed')::int AS completed,
		        CASE WHEN count(*) FILTER (WHERE decision='review_requested')=0 THEN NULL
		          ELSE count(*) FILTER (WHERE decision='review_requested' AND dispatched_at IS NOT NULL)::float / count(*) FILTER (WHERE decision='review_requested') END AS followup_coverage
		 FROM production_evaluation_routes WHERE (decided_at AT TIME ZONE 'Asia/Tokyo')::date=$2::date AND user_id=$1::uuid
		 GROUP BY 1,2,routing_config_hash
		), combined AS (
		 SELECT e.*, COALESCE(c.criterion_distribution,'{}'::jsonb) AS criterion_distribution,
		        0 AS route_total, 0 AS requested, 0 AS continued, 0 AS route_errors,
		        0 AS route_unknown, 0 AS dispatched, 0 AS completed, NULL::float AS followup_coverage
		 FROM evaluator e LEFT JOIN criteria c USING(local_date,kind,provider,model,gate_policy_version,comparison_fingerprint)
		), route_rows AS (
		 SELECT local_date,evaluation_type AS kind,'routing'::text AS provider,'routing-v1'::text AS model,'routing-v1'::text AS gate_policy_version,
		        route_fingerprint,config_unknown,jsonb_build_object('routing_config_hash',CASE WHEN config_unknown THEN NULL ELSE route_fingerprint END) AS configuration,
		        0 AS valid_count,0 AS pass_count,0 AS review_count,0 AS error_count,0 AS low_score_count,NULL::float AS avg_cost,
		        '{}'::jsonb AS criterion_distribution,total AS route_total,requested,continued,errors AS route_errors,unknown AS route_unknown,
		        dispatched,completed,followup_coverage
		 FROM routes
		), production_rows AS (
		 SELECT local_date,kind,provider,model,gate_policy_version,COALESCE(comparison_fingerprint,'unknown:'||md5(kind||':'||provider||':'||model||':'||gate_policy_version)) AS comparison_fingerprint,config_unknown,configuration,
		        valid_count,pass_count,review_count,error_count,low_score_count,avg_cost,criterion_distribution,route_total,requested,continued,route_errors,route_unknown,dispatched,completed,followup_coverage FROM combined
		 UNION ALL SELECT local_date,kind,provider,model,gate_policy_version,route_fingerprint,config_unknown,configuration,valid_count,pass_count,review_count,error_count,low_score_count,avg_cost,criterion_distribution,route_total,requested,continued,route_errors,route_unknown,dispatched,completed,followup_coverage FROM route_rows
		)
		INSERT INTO eval_daily_signals(
		 user_id,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,configuration,
		 valid_count,pass_count,review_count,error_count,pass_rate,low_score_count,low_score_rate,criterion_distribution,
		 unique_routing_attempts,review_requested_count,direct_continue_count,routing_error_count,routing_unknown_count,
		 review_dispatched_count,review_completed_count,escalation_requested_rate,escalation_dispatched_rate,escalation_completed_rate,followup_coverage,avg_cost_usd,sample_count,revision,aggregated_at
		)
		SELECT $1::uuid,'production',local_date,'Asia/Tokyo',kind,provider,model,
	       comparison_fingerprint,config_unknown,configuration,
		       valid_count,pass_count,review_count,error_count,
		       CASE WHEN valid_count=0 THEN NULL ELSE pass_count::float/valid_count END,
		       low_score_count,CASE WHEN valid_count=0 THEN NULL ELSE low_score_count::float/valid_count END,
		       criterion_distribution,route_total,requested,continued,route_errors,route_unknown,dispatched,completed,
		       CASE WHEN provider!='routing' OR requested+continued=0 THEN NULL ELSE requested::float/(requested+continued) END,
		       CASE WHEN provider!='routing' OR requested=0 THEN NULL ELSE dispatched::float/requested END,
		       CASE WHEN provider!='routing' OR dispatched=0 THEN NULL ELSE completed::float/dispatched END,followup_coverage,avg_cost,
		       CASE WHEN provider='routing' THEN route_total ELSE valid_count END,1,now() FROM production_rows
		ON CONFLICT(user_id,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint)
		DO UPDATE SET valid_count=EXCLUDED.valid_count,pass_count=EXCLUDED.pass_count,review_count=EXCLUDED.review_count,
		 error_count=EXCLUDED.error_count,pass_rate=EXCLUDED.pass_rate,low_score_count=EXCLUDED.low_score_count,
		 low_score_rate=EXCLUDED.low_score_rate,criterion_distribution=EXCLUDED.criterion_distribution,
		 configuration=EXCLUDED.configuration,unique_routing_attempts=EXCLUDED.unique_routing_attempts,review_requested_count=EXCLUDED.review_requested_count,
		 direct_continue_count=EXCLUDED.direct_continue_count,routing_error_count=EXCLUDED.routing_error_count,
		 routing_unknown_count=EXCLUDED.routing_unknown_count,review_dispatched_count=EXCLUDED.review_dispatched_count,
		 review_completed_count=EXCLUDED.review_completed_count,escalation_requested_rate=EXCLUDED.escalation_requested_rate,
		 escalation_dispatched_rate=EXCLUDED.escalation_dispatched_rate,escalation_completed_rate=EXCLUDED.escalation_completed_rate,followup_coverage=EXCLUDED.followup_coverage,
		 avg_cost_usd=EXCLUDED.avg_cost_usd,sample_count=EXCLUDED.sample_count,aggregated_at=now()`, userID, localDay)
	return err
}

func (r *EvaluationLabProductionRepo) BackfillSignals(ctx context.Context, userID string, since, until time.Time) error {
	start := since.In(time.FixedZone("JST", 9*60*60))
	end := until.In(time.FixedZone("JST", 9*60*60))
	if end.Before(start) {
		return fmt.Errorf("until must be on or after since")
	}
	if end.Sub(start) > 366*24*time.Hour {
		return fmt.Errorf("production signal backfill is limited to 366 days")
	}
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		if err := r.AggregateDay(ctx, userID, day); err != nil {
			return err
		}
	}
	return nil
}

type ProductionBaseline struct {
	ID                    string         `json:"id"`
	EvaluationType        string         `json:"evaluation_type"`
	Provider              string         `json:"provider"`
	ModelID               string         `json:"model_id"`
	ComparisonFingerprint string         `json:"comparison_fingerprint"`
	MetricKey             string         `json:"metric_key"`
	ConfigUnknown         bool           `json:"config_unknown"`
	BaselineKind          string         `json:"baseline_kind"`
	PeriodStart           time.Time      `json:"period_start"`
	PeriodEnd             time.Time      `json:"period_end"`
	DayCount              int            `json:"day_count"`
	SampleCount           int            `json:"sample_count"`
	PassCount             int            `json:"pass_count"`
	PassRate              float64        `json:"pass_rate"`
	CriterionMetrics      map[string]any `json:"criterion_metrics"`
	Status                string         `json:"status"`
	Reason                *string        `json:"reason"`
	CreatedAt             time.Time      `json:"created_at"`
	ActivatedAt           *time.Time     `json:"activated_at"`
}

type ProductionBaselineCriteria struct {
	MinDailyValidCount  int     `json:"min_daily_valid_count"`
	MinFollowupCoverage float64 `json:"min_followup_coverage"`
}

func DefaultProductionBaselineCriteria() ProductionBaselineCriteria {
	return ProductionBaselineCriteria{MinDailyValidCount: 100, MinFollowupCoverage: 0.90}
}

func (r *EvaluationLabProductionRepo) CreateBaselineCandidate(ctx context.Context, userID, evaluationType, provider, modelID, fingerprint string, since, until time.Time, actor *string, criteria ProductionBaselineCriteria) (string, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return "", err
	}
	if criteria.MinDailyValidCount <= 0 {
		criteria.MinDailyValidCount = 100
	}
	if criteria.MinDailyValidCount > 10000 {
		return "", fmt.Errorf("min_daily_valid_count exceeds 10000")
	}
	if criteria.MinFollowupCoverage <= 0 {
		criteria.MinFollowupCoverage = 0.90
	}
	if criteria.MinFollowupCoverage > 1 {
		return "", fmt.Errorf("min_followup_coverage must be at most 1")
	}
	start := since.In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02")
	end := until.In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02")
	metricKey := "pass_rate"
	minimumCountColumn := "valid_count"
	numeratorColumn, denominatorSQL := "pass_count", "valid_count"
	if provider == "routing" {
		metricKey = "escalation_requested_rate"
		minimumCountColumn = "unique_routing_attempts"
		numeratorColumn, denominatorSQL = "review_requested_count", "(review_requested_count+direct_continue_count)"
	}
	query := fmt.Sprintf(`SELECT count(DISTINCT local_date),COALESCE(sum(sample_count),0),COALESCE(sum(%s),0),COALESCE(sum(%s),0),COALESCE(bool_or(config_unknown),true)
	 FROM eval_daily_signals WHERE user_id=$1::uuid AND signal_source='production' AND evaluation_type=$2 AND provider=$3 AND model_id=$4
	 AND comparison_fingerprint=$5 AND local_date BETWEEN $6::date AND $7::date AND %s >= $8
	 AND (review_requested_count=0 OR followup_coverage >= $9)`, numeratorColumn, denominatorSQL, minimumCountColumn)
	var days, samples, numerator, denominator int
	var configUnknown bool
	if err := r.db.QueryRow(ctx, query, userID, evaluationType, provider, modelID, fingerprint, start, end, criteria.MinDailyValidCount, criteria.MinFollowupCoverage).Scan(&days, &samples, &numerator, &denominator, &configUnknown); err != nil {
		return "", err
	}
	if days < 7 || samples < criteria.MinDailyValidCount*7 || denominator == 0 {
		return "", fmt.Errorf("production baseline requires at least seven eligible daily signals and 100 valid observations per day")
	}
	criterionJSON := []byte(`{}`)
	if provider != "routing" {
		err := r.db.QueryRow(ctx, `SELECT COALESCE(jsonb_object_agg(dimension_key,jsonb_build_object('sample_count',threshold_count,'low_count',low_count,'low_rate',low_count::float/NULLIF(threshold_count,0))),'{}'::jsonb)
		 FROM (SELECT d.key AS dimension_key,sum(COALESCE((d.value->>'threshold_count')::int,0)) AS threshold_count,
		 sum(COALESCE((d.value->>'low_count')::int,0)) AS low_count
		 FROM eval_daily_signals s CROSS JOIN LATERAL jsonb_each(s.criterion_distribution) d
		 WHERE s.user_id=$1::uuid AND s.signal_source='production' AND s.evaluation_type=$2 AND s.provider=$3 AND s.model_id=$4
		 AND s.comparison_fingerprint=$5 AND s.local_date BETWEEN $6::date AND $7::date AND s.valid_count >= $8
		 AND (s.review_requested_count=0 OR s.followup_coverage >= $9) GROUP BY d.key) metrics WHERE threshold_count>0`, userID, evaluationType, provider, modelID, fingerprint, start, end, criteria.MinDailyValidCount, criteria.MinFollowupCoverage).Scan(&criterionJSON)
		if err != nil {
			return "", err
		}
	}
	baselineRate := float64(numerator) / float64(denominator)
	baselineKind := "fixed_condition"
	if configUnknown {
		baselineKind = "historical_observation"
	}
	criteriaJSON, err := json.Marshal(map[string]any{"min_daily_valid_count": criteria.MinDailyValidCount, "min_followup_coverage": criteria.MinFollowupCoverage})
	if err != nil {
		return "", err
	}
	var id string
	err = r.db.QueryRow(ctx, `INSERT INTO eval_production_baselines(user_id,evaluation_type,provider,model_id,comparison_fingerprint,metric_key,config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,criterion_metrics,reason,created_by,minimum_daily_count,minimum_followup_coverage)
	 VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9::date,$10::date,$11,$12,$13,$14,$15,NULL,$16::uuid,$17,$18) RETURNING id::text`, userID, evaluationType, provider, modelID, fingerprint, metricKey, configUnknown, baselineKind, start, end, days, samples, numerator, baselineRate, criterionJSON, actor, criteria.MinDailyValidCount, criteria.MinFollowupCoverage).Scan(&id)
	if err != nil {
		return "", err
	}
	auditDetails, err := json.Marshal(map[string]any{"baseline_id": id, "criteria": criteriaJSON, "baseline_kind": baselineKind, "config_unknown": configUnknown})
	if err != nil {
		return "", err
	}
	_, err = r.db.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1::uuid,'production_baseline_candidate_created',$2)`, userID, auditDetails)
	return id, err
}

func (r *EvaluationLabProductionRepo) ApproveBaseline(ctx context.Context, userID, baselineID string, actor *string, reason string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var kind, provider, modelID, fingerprint string
	if err := tx.QueryRow(ctx, `SELECT evaluation_type,provider,model_id,comparison_fingerprint FROM eval_production_baselines WHERE id=$1::uuid AND user_id=$2::uuid AND status='pending' FOR UPDATE`, baselineID, userID).Scan(&kind, &provider, &modelID, &fingerprint); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE eval_production_baselines SET status='retired',retired_at=now() WHERE user_id=$1::uuid AND evaluation_type=$2 AND provider=$3 AND model_id=$4 AND comparison_fingerprint=$5 AND status='active'`, userID, kind, provider, modelID, fingerprint); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE eval_production_baselines SET status='active',approved_by=$3::uuid,reason=NULLIF($4,''),activated_at=now() WHERE id=$1::uuid AND user_id=$2::uuid AND status='pending'`, baselineID, userID, actor, reason)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	details, _ := json.Marshal(map[string]any{"baseline_id": baselineID, "reason": reason, "actor_id": actor})
	if _, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1::uuid,'production_baseline_approved',$2)`, userID, details); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *EvaluationLabProductionRepo) ListProductionBaselines(ctx context.Context, userID string) ([]ProductionBaseline, error) {
	rows, err := r.db.Query(ctx, `SELECT id::text,evaluation_type,provider,model_id,comparison_fingerprint,metric_key,config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,criterion_metrics,status,reason,created_at,activated_at
	 FROM eval_production_baselines WHERE user_id=$1::uuid ORDER BY created_at DESC LIMIT 100`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]ProductionBaseline, 0)
	for rows.Next() {
		var item ProductionBaseline
		var metrics []byte
		if err := rows.Scan(&item.ID, &item.EvaluationType, &item.Provider, &item.ModelID, &item.ComparisonFingerprint, &item.MetricKey, &item.ConfigUnknown, &item.BaselineKind, &item.PeriodStart, &item.PeriodEnd, &item.DayCount, &item.SampleCount, &item.PassCount, &item.PassRate, &metrics, &item.Status, &item.Reason, &item.CreatedAt, &item.ActivatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(metrics, &item.CriterionMetrics); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// DetectChanges compares daily production signals with the user-approved fixed baseline.
func (r *EvaluationLabProductionRepo) DetectChanges(ctx context.Context, userID string, day time.Time) error {
	localDay := day.In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02")
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sifto-production-eval:' || $1::text,0))`, userID); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id::text,evaluation_type,provider,model_id,comparison_fingerprint,
	 CASE WHEN provider='routing' THEN escalation_requested_rate ELSE pass_rate END,
	 CASE WHEN provider='routing' THEN review_requested_count+direct_continue_count ELSE valid_count END,criterion_distribution,revision
	 FROM eval_daily_signals WHERE user_id=$1::uuid AND signal_source='production' AND local_date=$2::date
	 AND ((provider='routing' AND escalation_requested_rate IS NOT NULL
	 AND (review_requested_count+direct_continue_count)::float8/nullif(unique_routing_attempts,0)>=.9)
	 OR (provider<>'routing' AND pass_rate IS NOT NULL))`, userID, localDay)
	if err != nil {
		return err
	}
	type point struct {
		id, typ, provider, model, fingerprint string
		rate                                  float64
		n                                     int
		criteria                              []byte
		revision                              int
	}
	var points []point
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.id, &p.typ, &p.provider, &p.model, &p.fingerprint, &p.rate, &p.n, &p.criteria, &p.revision); err != nil {
			rows.Close()
			return err
		}
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range points {
		var baselineID, periodEnd string
		var baselineRate float64
		var baselineSamples, baselineDays, minimumCount int
		var baselineUnknown bool
		var baselineCriteria []byte
		metricKey := "pass_rate"
		if p.provider == "routing" {
			metricKey = "escalation_requested_rate"
		}
		err := tx.QueryRow(ctx, `SELECT id::text,pass_rate,sample_count,day_count,config_unknown,criterion_metrics,period_end::text,minimum_daily_count
		 FROM eval_production_baselines WHERE user_id=$1::uuid AND evaluation_type=$2 AND provider=$3 AND model_id=$4
		 AND comparison_fingerprint=$5 AND metric_key=$6 AND status='active'`, userID, p.typ, p.provider, p.model, p.fingerprint, metricKey).Scan(&baselineID, &baselineRate, &baselineSamples, &baselineDays, &baselineUnknown, &baselineCriteria, &periodEnd, &minimumCount)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if p.n < minimumCount || localDay <= periodEnd {
			continue
		}
		delta := p.rate - baselineRate
		seriesDigest := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s:%s:%s:%s", p.typ, p.provider, p.model, p.fingerprint, baselineID, metricKey)))
		seriesKey := "production:" + hex.EncodeToString(seriesDigest[:])
		if err := tx.QueryRow(ctx, `SELECT greatest($3::date,coalesce(max((evidence_snapshot->>'recovery_local_date')::date),$3::date))::text
			FROM eval_change_points WHERE user_id=$1 AND series_key=$2 AND state='resolved'`, userID, seriesKey, periodEnd).Scan(&periodEnd); err != nil {
			return err
		}
		observations, err := productionObservations(ctx, tx, userID, p.typ, p.provider, p.model, p.fingerprint, periodEnd, localDay, minimumCount)
		if err != nil {
			return err
		}
		window := replayProductionObservations(observations, baselineRate)
		metric, direction := classifyProductionChange(delta, window.Up, window.Down)
		previousDelta := window.PreviousDelta
		if previousDelta != nil && metric != "pass_rate_large_shift" {
			switch {
			case delta >= .10-1e-10 && *previousDelta >= .10-1e-10:
				metric, direction = "pass_rate_shift", "up"
			case delta <= -.10+1e-10 && *previousDelta <= -.10+1e-10:
				metric, direction = "pass_rate_shift", "down"
			case delta > -.1 && delta < .1 && *previousDelta > -.1 && *previousDelta < .1:
				recovered, err := tx.Exec(ctx, `UPDATE eval_change_points SET state='resolved',state_updated_at=now(),
					state_reason='two comparable observations within 10 percentage points',
					evidence_snapshot=evidence_snapshot||jsonb_build_object('recovery_local_date',$3::text)
					WHERE user_id=$1 AND series_key=$2 AND criterion_key IS NULL AND state<>'resolved'
					AND (evidence_snapshot->>'observed_local_date')::date<$3::date-1`, userID, seriesKey, localDay)
				if err != nil {
					return err
				}
				if recovered.RowsAffected() > 0 {
					window.Up, window.Down = 0, 0
					metric, direction = "", ""
				}
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO eval_change_point_state(user_id,series_key,detector_version,last_signal_day,cumulative_up,cumulative_down,last_zero_day)
		 VALUES($1,$2,'cusum-v1',$3::date,$4,$5,$6::date)
		 ON CONFLICT(user_id,series_key) DO UPDATE SET last_signal_day=excluded.last_signal_day,cumulative_up=excluded.cumulative_up,
		 cumulative_down=excluded.cumulative_down,last_zero_day=excluded.last_zero_day,updated_at=now()
		 WHERE eval_change_point_state.last_signal_day IS NULL OR eval_change_point_state.last_signal_day<=excluded.last_signal_day`,
			userID, seriesKey, localDay, window.Up, window.Down, dateString(window.LastNormal)); err != nil {
			return err
		}
		if p.provider == "routing" {
			if direction != "up" {
				metric = ""
			} else if metric != "" {
				metric = "escalation_requested_rate_" + strings.TrimPrefix(metric, "pass_rate_")
			}
		}
		if p.provider != "routing" {
			if err := r.detectCriterionChanges(ctx, tx, userID, p.id, seriesKey, baselineID, p.n, baselineUnknown, baselineCriteria, p.criteria, day); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE eval_daily_signals SET baseline_id=$3::uuid,baseline_rate=$4,delta_pp=$5 WHERE id=$1::uuid AND user_id=$2::uuid`, p.id, userID, baselineID, baselineRate, delta*100)
		if err != nil {
			return err
		}
		if metric == "" {
			continue
		}
		existing, err := tx.Exec(ctx, `UPDATE eval_change_points SET
			evidence_snapshot=evidence_snapshot||jsonb_build_object('last_observed_local_date',$4::text,'last_observed_rate',$5::float8,
			'last_observed_revision',$6::int),
			metric_key=CASE WHEN $7::text LIKE '%large_shift' THEN $7 ELSE metric_key END,
			post_rate=CASE WHEN abs($8::float8)>abs(delta_pp) THEN $5 ELSE post_rate END,
			delta_pp=CASE WHEN abs($8::float8)>abs(delta_pp) THEN $8 ELSE delta_pp END
			WHERE user_id=$1 AND series_key=$2 AND direction=$3 AND criterion_key IS NULL AND state<>'resolved'`,
			userID, seriesKey, direction, localDay, p.rate, p.revision, metric, delta*100)
		if err != nil {
			return err
		}
		if existing.RowsAffected() > 0 {
			continue
		}
		startDay := day.In(time.FixedZone("JST", 9*60*60))
		if strings.HasSuffix(metric, "cusum") {
			start := window.UpStart
			if direction == "down" {
				start = window.DownStart
			}
			if start != nil {
				startDay = *start
			}
		} else if strings.HasSuffix(metric, "rate_shift") {
			startDay = startDay.AddDate(0, 0, -1)
		}
		startDate := startDay.Format(time.DateOnly)
		signalDate, _ := time.Parse(time.DateOnly, localDay)
		candidateDate, _ := time.Parse(time.DateOnly, startDate)
		lag := int(signalDate.Sub(candidateDate).Hours() / 24)
		dedupe := fmt.Sprintf("%s:%s:%s:%s", userID, seriesKey, metric, startDate)
		confidence := "suspected"
		if baselineUnknown {
			confidence = "inconclusive"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO eval_change_points(user_id,signal_source,series_key,metric_key,baseline_id,detector_version,algorithm,direction,suspected_start_day,last_normal_day,signal_day_id,pre_rate,post_rate,delta_pp,sample_count,evidence_snapshot,confidence_status,dedupe_key,data_gap)
		 VALUES($1::uuid,'production',$2,$3::text,$4::uuid,'cusum-v1',CASE WHEN $3::text LIKE '%cusum' THEN 'cusum' ELSE 'step' END,$5,$6::date,$17::date,$7::uuid,$8,$9,$10,$11,jsonb_build_object('baseline_id',$4::uuid,'baseline_days',$12::int,'baseline_sample_count',$13::int,'baseline_config_unknown',$14::boolean,'current_rate',$9::float8,'observation_revision',$18::int,'observed_local_date',$19::text,'detection_delay_days',$20::int),$15,$16,$21)
		 ON CONFLICT(dedupe_key) DO NOTHING`, userID, seriesKey, metric, baselineID, direction, startDate, p.id, baselineRate, p.rate, delta*100, p.n, baselineDays, baselineSamples, baselineUnknown, confidence, dedupe, dateString(window.LastNormal), p.revision, localDay, lag, window.HasGap); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func dateString(day *time.Time) *string {
	if day == nil {
		return nil
	}
	value := day.Format(time.DateOnly)
	return &value
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func advanceProductionCUSUM(cumulativeUp, cumulativeDown, delta float64) (float64, float64) {
	return maxFloat(0, cumulativeUp+delta-0.05), maxFloat(0, cumulativeDown-delta-0.05)
}

func classifyProductionChange(delta, cumulativeUp, cumulativeDown float64) (string, string) {
	if delta <= -0.20 {
		return "pass_rate_large_shift", "down"
	}
	if delta >= 0.20 {
		return "pass_rate_large_shift", "up"
	}
	if cumulativeDown >= 0.25 {
		return "pass_rate_cusum", "down"
	}
	if cumulativeUp >= 0.25 {
		return "pass_rate_cusum", "up"
	}
	return "", ""
}

func (r *EvaluationLabProductionRepo) detectCriterionChanges(ctx context.Context, tx pgx.Tx, userID, signalID, seriesKey, baselineID string, currentCount int, baselineUnknown bool, baselineJSON, currentJSON []byte, day time.Time) error {
	type metric struct {
		SampleCount    int      `json:"sample_count"`
		ThresholdCount int      `json:"threshold_count"`
		LowCount       int      `json:"low_count"`
		LowRate        *float64 `json:"low_rate"`
	}
	baseline := map[string]metric{}
	current := map[string]metric{}
	if err := json.Unmarshal(baselineJSON, &baseline); err != nil {
		return err
	}
	if err := json.Unmarshal(currentJSON, &current); err != nil {
		return err
	}
	localDay := day.In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02")
	for key, observed := range current {
		prior, ok := baseline[key]
		if !ok || observed.ThresholdCount < 30 || prior.SampleCount < 30 || observed.LowRate == nil || prior.LowRate == nil {
			continue
		}
		metricKey, direction := classifyCriterionLowRateChange(*prior.LowRate, *observed.LowRate, prior.SampleCount, observed.ThresholdCount)
		if metricKey == "" {
			continue
		}
		delta := *observed.LowRate - *prior.LowRate
		dedupe := fmt.Sprintf("%s:%s:%s:%s", userID, baselineID, key, localDay)
		confidence := "suspected"
		if baselineUnknown {
			confidence = "inconclusive"
		}
		evidence, err := json.Marshal(map[string]any{"baseline_id": baselineID, "criterion_key": key, "baseline_low_rate": *prior.LowRate, "current_low_rate": *observed.LowRate, "baseline_sample_count": prior.SampleCount, "current_sample_count": observed.ThresholdCount, "config_unknown": baselineUnknown})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO eval_change_points(user_id,signal_source,series_key,metric_key,criterion_key,baseline_id,detector_version,algorithm,direction,suspected_start_day,last_normal_day,signal_day_id,pre_rate,post_rate,delta_pp,sample_count,evidence_snapshot,confidence_status,dedupe_key)
		 VALUES($1::uuid,'production',$2,'criterion_low_score_step',$3,$4::uuid,'criterion-step-v1','step',$5,$6::date,$6::date-1,$7::uuid,$8,$9,$10,$11,$12,$13,$14)
		 ON CONFLICT(dedupe_key) DO NOTHING`, userID, seriesKey, key, baselineID, direction, localDay, signalID, *prior.LowRate, *observed.LowRate, delta*100, observed.ThresholdCount, evidence, confidence, dedupe); err != nil {
			return err
		}
	}
	return nil
}

func classifyCriterionLowRateChange(baselineRate, currentRate float64, baselineCount, currentCount int) (string, string) {
	if baselineCount < 30 || currentCount < 30 {
		return "", ""
	}
	delta := currentRate - baselineRate
	if delta >= 0.20 {
		return "criterion_low_score_step", "up"
	}
	if delta <= -0.20 {
		return "criterion_low_score_step", "down"
	}
	return "", ""
}

func (r *EvaluationLabProductionRepo) ListSignals(ctx context.Context, userID string, since, until time.Time) ([]ProductionDailySignal, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT id::text,signal_source,local_date,timezone,evaluation_type,provider,model_id,comparison_fingerprint,config_unknown,configuration,aggregated_at,revision,
	 valid_count,pass_count,review_count,error_count,pass_rate,baseline_rate,delta_pp,criterion_distribution,
	 unique_routing_attempts,review_requested_count,direct_continue_count,routing_error_count,routing_unknown_count,
	 review_dispatched_count,review_completed_count,followup_coverage,
	 CASE WHEN review_requested_count+direct_continue_count=0 THEN NULL ELSE review_requested_count::float/(review_requested_count+direct_continue_count) END,
	 CASE WHEN review_requested_count=0 THEN NULL ELSE review_dispatched_count::float/review_requested_count END,
	 CASE WHEN review_dispatched_count=0 THEN NULL ELSE review_completed_count::float/review_dispatched_count END,
	 avg_cost_usd,sample_count
	 FROM eval_daily_signals WHERE user_id=$1::uuid AND signal_source='production' AND local_date >= $2::date AND local_date <= $3::date
		 ORDER BY local_date,evaluation_type,provider,model_id LIMIT 5000`, userID, since, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	signals := make([]ProductionDailySignal, 0)
	for rows.Next() {
		var signal ProductionDailySignal
		var distribution []byte
		if err := rows.Scan(&signal.ID, &signal.SignalSource, &signal.LocalDate, &signal.Timezone, &signal.EvaluationType, &signal.Provider, &signal.ModelID, &signal.ComparisonFingerprint, &signal.ConfigUnknown, &signal.Configuration, &signal.AggregationCutoff, &signal.Revision,
			&signal.ValidCount, &signal.PassCount, &signal.ReviewCount, &signal.ErrorCount, &signal.PassRate, &signal.BaselineRate, &signal.DeltaPP, &distribution,
			&signal.UniqueRoutes, &signal.ReviewRequested, &signal.DirectContinue, &signal.RoutingErrors, &signal.RoutingUnknown, &signal.ReviewDispatched, &signal.ReviewCompleted, &signal.FollowupCoverage,
			&signal.ReviewRequestedRate, &signal.ReviewDispatchedRate, &signal.ReviewCompletedRate, &signal.AvgCostUSD, &signal.SampleCount); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(distribution, &signal.CriterionDistribution); err != nil {
			return nil, err
		}
		signal.MetricKey = "pass_rate"
		if signal.Provider == "routing" {
			signal.MetricKey = "escalation_requested_rate"
		}
		signals = append(signals, signal)
	}
	return signals, rows.Err()
}

type ProductionChangePoint struct {
	ID                string         `json:"id"`
	SeriesKey         string         `json:"series_key"`
	MetricKey         string         `json:"metric_key"`
	DetectorVersion   string         `json:"detector_version"`
	Algorithm         string         `json:"algorithm"`
	Direction         string         `json:"direction"`
	State             string         `json:"state"`
	ConfidenceStatus  string         `json:"confidence_status"`
	SignalDayID       *string        `json:"signal_day_id"`
	SuspectedStartDay time.Time      `json:"suspected_start_day"`
	LastNormalDay     *time.Time     `json:"last_normal_day"`
	DetectedAt        time.Time      `json:"detected_at"`
	PreRate           *float64       `json:"pre_rate"`
	PostRate          *float64       `json:"post_rate"`
	DeltaPP           *float64       `json:"delta_pp"`
	SampleCount       int            `json:"sample_count"`
	Evidence          map[string]any `json:"evidence"`
}

func (r *EvaluationLabProductionRepo) ListChangePoints(ctx context.Context, userID string, since, until time.Time) ([]ProductionChangePoint, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `SELECT id::text,series_key,metric_key,detector_version,algorithm,direction,state,confidence_status,signal_day_id::text,suspected_start_day,last_normal_day,detected_at,pre_rate,post_rate,delta_pp,sample_count,evidence_snapshot
	 FROM eval_change_points WHERE user_id=$1::uuid AND signal_source='production' AND suspected_start_day >= $2::date AND suspected_start_day <= $3::date
	 ORDER BY detected_at DESC LIMIT 500`, userID, since, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make([]ProductionChangePoint, 0)
	for rows.Next() {
		var point ProductionChangePoint
		var evidence []byte
		if err := rows.Scan(&point.ID, &point.SeriesKey, &point.MetricKey, &point.DetectorVersion, &point.Algorithm, &point.Direction, &point.State, &point.ConfidenceStatus, &point.SignalDayID, &point.SuspectedStartDay, &point.LastNormalDay, &point.DetectedAt, &point.PreRate, &point.PostRate, &point.DeltaPP, &point.SampleCount, &evidence); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(evidence, &point.Evidence); err != nil {
			return nil, err
		}
		results = append(results, point)
	}
	return results, rows.Err()
}

func validateProductionSignalRange(since, until time.Time) error {
	if until.Before(since) {
		return fmt.Errorf("until must be on or after since")
	}
	if until.Sub(since) > 366*24*time.Hour {
		return fmt.Errorf("production signal queries are limited to 366 days")
	}
	return nil
}

func (r *EvaluationLabProductionRepo) UpdateChangePointState(ctx context.Context, userID, changePointID, state string, reason *string, actor *string) error {
	if state != "acknowledged" && state != "resolved" {
		return fmt.Errorf("invalid production change point state %q", state)
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `UPDATE eval_change_points SET state=$3,state_reason=$4,state_updated_by=$5,state_updated_at=now() WHERE user_id=$1::uuid AND id=$2::uuid AND signal_source='production'`, userID, changePointID, state, reason, actor)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	details, err := json.Marshal(map[string]any{"change_point_id": changePointID, "state": state, "reason": reason, "actor_id": actor})
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details) VALUES($1,$2,$3)`, userID, "production_change_point_state_changed", details); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
