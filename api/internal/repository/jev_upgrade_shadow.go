package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrJevShadowConflict = errors.New("Jev Shadow requires a full, comparable 1.14/1.16 Golden Dataset run pair and no overlapping campaign")

const jevShadowReferenceModel = "jev-1.14.0"
const jevShadowCandidateModel = "jev-1.16.0"

// The sample uniqueness constraint allows one reservation per kind per hour.
const jevShadowDailyReservationLimit = 2 * 24

var jevShadowJST = time.FixedZone("JST", 9*3600)

type JevShadowRepo struct{ db *pgxpool.Pool }

func NewJevShadowRepo(db *pgxpool.Pool) *JevShadowRepo { return &JevShadowRepo{db: db} }

type JevShadowDimension struct {
	Score      float64 `json:"score"`
	Confidence float64 `json:"confidence"`
}

type JevShadowOutcome struct {
	Model            string                        `json:"model"`
	Decision         string                        `json:"decision"`
	Dimensions       map[string]JevShadowDimension `json:"dimensions"`
	ErrorKind        string                        `json:"error_kind,omitempty"`
	ErrorCode        string                        `json:"error_code,omitempty"`
	InputTokens      int                           `json:"input_tokens"`
	OutputTokens     int                           `json:"output_tokens"`
	EstimatedCostUSD float64                       `json:"estimated_cost_usd"`
	LatencyMS        int64                         `json:"latency_ms"`
	PricingSource    string                        `json:"pricing_source"`
	RequestAttempted bool                          `json:"request_attempted"`
}

type JevShadowCampaign struct {
	ID             string     `json:"id"`
	ReferenceRunID string     `json:"reference_run_id"`
	CandidateRunID string     `json:"candidate_run_id"`
	StartAt        time.Time  `json:"start_at"`
	EndAt          time.Time  `json:"end_at"`
	StoppedAt      *time.Time `json:"stopped_at"`
}

type JevShadowSample struct {
	ID, ItemID, Kind, LogicalTrigger, MaterialHash string
	Attempt                                        int
	Status                                         string
}

type JevShadowDay struct {
	Date         string `json:"date"`
	Facts        int    `json:"facts"`
	Faithfulness int    `json:"faithfulness"`
	Reserved     int    `json:"reserved"`
	ValidPairs   int    `json:"valid_pairs"`
	Missing      int    `json:"missing"`
	Errors       int    `json:"errors"`
}

type JevShadowCriterion struct {
	Kind                    string  `json:"kind"`
	Name                    string  `json:"name"`
	Count                   int     `json:"count"`
	ReferenceScoreMean      float64 `json:"reference_score_mean"`
	CandidateScoreMean      float64 `json:"candidate_score_mean"`
	ReferenceScoreP10       float64 `json:"reference_score_p10"`
	CandidateScoreP10       float64 `json:"candidate_score_p10"`
	ReferenceConfidenceMean float64 `json:"reference_confidence_mean"`
	CandidateConfidenceMean float64 `json:"candidate_confidence_mean"`
	ReferenceConfidenceP10  float64 `json:"reference_confidence_p10"`
	CandidateConfidenceP10  float64 `json:"candidate_confidence_p10"`
}

type JevShadowTotals struct {
	Pairs   int `json:"pairs"`
	Missing int `json:"missing"`
	Errors  int `json:"errors"`
}

type JevShadowErrorCount struct {
	Kind  string `json:"kind"`
	Code  string `json:"code"`
	Count int    `json:"count"`
}

type JevShadowReport struct {
	Status         string                `json:"status"`
	Campaign       *JevShadowCampaign    `json:"campaign"`
	ReferenceModel string                `json:"reference_model"`
	CandidateModel string                `json:"candidate_model"`
	Days           []JevShadowDay        `json:"days"`
	Totals         JevShadowTotals       `json:"totals"`
	Reversals      map[string]int        `json:"reversals"`
	Criteria       []JevShadowCriterion  `json:"criteria"`
	ErrorCounts    []JevShadowErrorCount `json:"error_counts"`
}

// Closed vocabulary for both newly classified errors and historical coarse
// codes. Never expose arbitrary persisted provider text through audit APIs.
func SafeJevShadowErrorCode(code, legacy string) string {
	switch code {
	case "shadow_timeout", "shadow_rate_limited", "shadow_provider_authentication", "shadow_provider_unavailable",
		"shadow_provider_rejected", "shadow_transport_error", "shadow_configuration_error", "shadow_provider_error",
		"shadow_schema_invalid", "shadow_canceled", "shadow_returned_model_mismatch", "shadow_failure_unknown", "shadow_key_lookup_failed":
		return code
	}
	switch legacy {
	case "timeout":
		return "shadow_timeout"
	case "http_error":
		return "shadow_provider_error"
	case "schema_error", "missing_evaluation":
		return "shadow_schema_invalid"
	case "configuration_error":
		return "shadow_configuration_error"
	case "returned_model_mismatch":
		return "shadow_returned_model_mismatch"
	default:
		return "shadow_failure_unknown"
	}
}

func (r *JevShadowRepo) Start(ctx context.Context, user, reference, candidate string, now time.Time) (JevShadowCampaign, error) {
	var campaign JevShadowCampaign
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return campaign, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('jev-shadow:' || $1, 0))`, user); err != nil {
		return campaign, err
	}
	var paired, planned int
	err = tx.QueryRow(ctx, `SELECT count(*), coalesce(max(a.planned_count),0) FROM eval_runs a JOIN eval_runs b ON b.experiment_group_id=a.experiment_group_id
		JOIN eval_dataset_versions v ON v.id=a.dataset_version_id
		JOIN eval_run_results x ON x.run_id=a.id
		JOIN eval_run_results y ON y.run_id=b.id AND y.dataset_item_id=x.dataset_item_id
		WHERE a.id=$2 AND b.id=$3 AND a.user_id=$1 AND b.user_id=$1
		AND a.run_mode='candidate_compare' AND b.run_mode='candidate_compare'
		AND a.status='completed' AND b.status='completed' AND a.dataset_version_id=b.dataset_version_id AND v.status='published'
		AND a.plan->>'full'='true' AND b.plan->>'full'='true'
		AND a.plan->>'case_set_hash'=b.plan->>'case_set_hash'
		AND a.plan->'manifest'->>'provider'='jev' AND b.plan->'manifest'->>'provider'='jev'
		AND a.plan->'manifest'->>'requested_model'=$4 AND b.plan->'manifest'->>'requested_model'=$5
		AND a.plan->'manifest'->>'dataset_hash'=b.plan->'manifest'->>'dataset_hash'
		AND a.plan->'manifest'->>'prompt_hash'=b.plan->'manifest'->>'prompt_hash'
		AND a.plan->'manifest'->>'rubric_hash'=b.plan->'manifest'->>'rubric_hash'
		AND a.plan->'manifest'->>'format_hash'=b.plan->'manifest'->>'format_hash'
		AND a.plan->'manifest'->>'decision_rules_hash'=b.plan->'manifest'->>'decision_rules_hash'
		AND a.plan->'manifest'->>'execution_config_hash'=b.plan->'manifest'->>'execution_config_hash'
		AND x.manifest->>'semantic_input_hash'=y.manifest->>'semantic_input_hash'
		AND x.status IN ('pass','review') AND y.status IN ('pass','review')
		AND x.observation->>'returned_model_id'=$4 AND y.observation->>'returned_model_id'=$5`, user, reference, candidate, jevShadowReferenceModel, jevShadowCandidateModel).Scan(&paired, &planned)
	if err != nil {
		return campaign, err
	}
	if paired < 45 || paired*10 < planned*9 {
		return campaign, ErrJevShadowConflict
	}
	local := now.In(jevShadowJST)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, jevShadowJST).AddDate(0, 0, 1)
	end := start.Add(168 * time.Hour)
	err = tx.QueryRow(ctx, `INSERT INTO eval_jev_shadow_campaigns(user_id,reference_run_id,candidate_run_id,start_at,end_at)
		SELECT $1,$2,$3,$4,$5 WHERE NOT EXISTS(SELECT 1 FROM eval_jev_shadow_campaigns WHERE user_id=$1 AND stopped_at IS NULL AND end_at>$6)
		RETURNING id::text, reference_run_id::text, candidate_run_id::text, start_at, end_at`, user, reference, candidate, start, end, now).Scan(&campaign.ID, &campaign.ReferenceRunID, &campaign.CandidateRunID, &campaign.StartAt, &campaign.EndAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return campaign, ErrJevShadowConflict
	}
	if err != nil {
		return campaign, err
	}
	return campaign, tx.Commit(ctx)
}

func (r *JevShadowRepo) Stop(ctx context.Context, user string, now time.Time) error {
	_, err := r.db.Exec(ctx, `WITH stopped AS (
		UPDATE eval_jev_shadow_campaigns SET stopped_at=$2 WHERE user_id=$1 AND stopped_at IS NULL AND end_at>$2 RETURNING id
	) UPDATE eval_jev_shadow_samples SET status='canceled' WHERE campaign_id IN (SELECT id FROM stopped) AND status='pending'`, user, now)
	return err
}

func (r *JevShadowRepo) Reserve(ctx context.Context, user, item, kind, trigger, materialHash string, attempt int, reference JevShadowOutcome, now time.Time) (string, error) {
	body, err := json.Marshal(reference)
	if err != nil {
		return "", err
	}
	var id string
	err = r.db.QueryRow(ctx, `INSERT INTO eval_jev_shadow_samples(campaign_id,user_id,item_id,kind,logical_trigger,material_hash,attempt,reserved_at,reference)
		SELECT c.id,$1,i.id,$3,$4,$5,$6,$7,$8 FROM eval_jev_shadow_campaigns c, items i JOIN sources s ON s.id=i.source_id
		WHERE c.user_id=$1 AND c.stopped_at IS NULL AND c.start_at<=$7 AND c.end_at>$7 AND i.id=$2 AND s.user_id=$1
		ON CONFLICT DO NOTHING RETURNING id::text`, user, item, kind, trigger, materialHash, attempt, now, body).Scan(&id)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	// Retry a failed event publication only for the identical pending sample.
	err = r.db.QueryRow(ctx, `SELECT x.id::text FROM eval_jev_shadow_samples x JOIN eval_jev_shadow_campaigns c ON c.id=x.campaign_id
		WHERE x.user_id=$1 AND x.item_id=$2 AND x.kind=$3 AND x.logical_trigger=$4 AND x.material_hash=$5 AND x.attempt=$6
		AND c.stopped_at IS NULL AND c.start_at<=$7 AND c.end_at>$7 AND x.status='pending'`, user, item, kind, trigger, materialHash, attempt, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (r *JevShadowRepo) GetSample(ctx context.Context, user, id string, now time.Time) (*JevShadowSample, error) {
	var sample JevShadowSample
	err := r.db.QueryRow(ctx, `SELECT x.id::text,x.item_id::text,x.kind,x.logical_trigger,x.material_hash,x.attempt,x.status
		FROM eval_jev_shadow_samples x JOIN eval_jev_shadow_campaigns c ON c.id=x.campaign_id
		WHERE x.user_id=$1 AND x.id=$2 AND c.start_at<=$3 AND c.end_at>$3 AND c.stopped_at IS NULL`, user, id, now).Scan(&sample.ID, &sample.ItemID, &sample.Kind, &sample.LogicalTrigger, &sample.MaterialHash, &sample.Attempt, &sample.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sample, nil
}

func (r *JevShadowRepo) Claim(ctx context.Context, user, id string, now time.Time) (bool, error) {
	tag, err := r.db.Exec(ctx, `WITH active AS (SELECT c.id FROM eval_jev_shadow_campaigns c JOIN eval_jev_shadow_samples x ON x.campaign_id=c.id
		WHERE x.id=$2 AND c.user_id=$1 AND c.stopped_at IS NULL AND c.start_at<=$3 AND c.end_at>$3 FOR UPDATE OF c)
		UPDATE eval_jev_shadow_samples SET status='running' WHERE user_id=$1 AND id=$2 AND status='pending' AND campaign_id IN (SELECT id FROM active)`, user, id, now)
	return tag.RowsAffected() == 1, err
}

func (r *JevShadowRepo) Complete(ctx context.Context, user, id string, outcome JevShadowOutcome) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if outcome.ErrorKind != "" || outcome.ErrorCode != "" {
		outcome.ErrorCode = SafeJevShadowErrorCode(outcome.ErrorCode, outcome.ErrorKind)
	}
	body, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	status := "error"
	if outcome.ErrorKind == "" && outcome.ErrorCode == "" && outcome.Model == jevShadowCandidateModel && (outcome.Decision == "accepted" || outcome.Decision == "escalated") {
		status = "success"
	}
	var sampleID string
	err = tx.QueryRow(ctx, `UPDATE eval_jev_shadow_samples SET candidate=$3,status=$4 WHERE user_id=$1 AND id=$2 AND status='running' RETURNING id::text`, user, id, body, status).Scan(&sampleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if outcome.RequestAttempted {
		pricing, cost := outcome.PricingSource, outcome.EstimatedCostUSD
		if pricing == "" || pricing == "unknown_returned_model" || outcome.InputTokens <= 0 {
			pricing, cost = "unknown", 0
		}
		_, err = tx.Exec(ctx, `INSERT INTO llm_usage_logs(idempotency_key,user_id,provider,model,requested_model,resolved_model,
			purpose,execution_scope,pricing_source,input_tokens,output_tokens,estimated_cost_usd,request_count)
			VALUES($1,$2,'jev',coalesce(nullif($3,''),$4),$4,nullif($3,''),'evaluation_lab','evaluation_lab',$5,$6,$7,$8,1)
			ON CONFLICT(idempotency_key) DO NOTHING`, "jev-upgrade-shadow:"+id, user, outcome.Model, jevShadowCandidateModel, pricing, outcome.InputTokens, outcome.OutputTokens, cost)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *JevShadowRepo) Report(ctx context.Context, user string, now time.Time) (*JevShadowReport, error) {
	out := &JevShadowReport{Status: "idle", ReferenceModel: jevShadowReferenceModel, CandidateModel: jevShadowCandidateModel, Days: []JevShadowDay{}, Criteria: []JevShadowCriterion{}, ErrorCounts: []JevShadowErrorCount{}, Reversals: map[string]int{"both_pass": 0, "reference_only": 0, "candidate_only": 0, "both_review": 0}}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var campaign JevShadowCampaign
	err = tx.QueryRow(ctx, `SELECT id::text,reference_run_id::text,candidate_run_id::text,start_at,end_at,stopped_at FROM eval_jev_shadow_campaigns WHERE user_id=$1 ORDER BY created_at DESC LIMIT 1`, user).Scan(&campaign.ID, &campaign.ReferenceRunID, &campaign.CandidateRunID, &campaign.StartAt, &campaign.EndAt, &campaign.StoppedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Campaign = &campaign
	switch {
	case campaign.StoppedAt != nil:
		out.Status = "stopped"
	case now.Before(campaign.StartAt):
		out.Status = "scheduled"
	case !now.Before(campaign.EndAt):
		out.Status = "completed"
	default:
		out.Status = "running"
	}
	rows, err := tx.Query(ctx, `WITH days AS (SELECT ($2::timestamptz AT TIME ZONE 'Asia/Tokyo')::date+i AS dt FROM generate_series(0,6) i),
		ss AS (SELECT (reserved_at AT TIME ZONE 'Asia/Tokyo')::date dt,kind,status,count(*) n FROM eval_jev_shadow_samples WHERE campaign_id=$1 GROUP BY 1,2,3)
		SELECT d.dt::text,coalesce(sum(n) FILTER(WHERE kind='facts'),0),coalesce(sum(n) FILTER(WHERE kind='faithfulness'),0),coalesce(sum(n),0),
		coalesce(sum(n) FILTER(WHERE status='success'),0),coalesce(sum(n) FILTER(WHERE status IN ('pending','running','canceled')),0),coalesce(sum(n) FILTER(WHERE status='error'),0)
		FROM days d LEFT JOIN ss USING(dt) GROUP BY d.dt ORDER BY d.dt`, campaign.ID, campaign.StartAt)
	if err != nil {
		return nil, err
	}
	out.Days, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (JevShadowDay, error) {
		var d JevShadowDay
		err := row.Scan(&d.Date, &d.Facts, &d.Faithfulness, &d.Reserved, &d.ValidPairs, &d.Missing, &d.Errors)
		return d, err
	})
	if err != nil {
		return nil, err
	}
	for _, day := range out.Days {
		out.Totals.Pairs += day.ValidPairs
		out.Totals.Missing += day.Missing
		out.Totals.Errors += day.Errors
	}
	rows, err = tx.Query(ctx, `SELECT kind,coalesce(candidate->>'error_code',''),coalesce(candidate->>'error_kind',''),count(*)
		FROM eval_jev_shadow_samples WHERE campaign_id=$1 AND user_id=$2 AND status='error' GROUP BY 1,2,3`, campaign.ID, user)
	if err != nil {
		return nil, err
	}
	counts := map[[2]string]int{}
	for rows.Next() {
		var kind, code, legacy string
		var n int
		if err := rows.Scan(&kind, &code, &legacy, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[[2]string{kind, SafeJevShadowErrorCode(code, legacy)}] += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for key, n := range counts {
		out.ErrorCounts = append(out.ErrorCounts, JevShadowErrorCount{Kind: key[0], Code: key[1], Count: n})
	}
	sort.Slice(out.ErrorCounts, func(i, j int) bool {
		if out.ErrorCounts[i].Kind != out.ErrorCounts[j].Kind {
			return out.ErrorCounts[i].Kind < out.ErrorCounts[j].Kind
		}
		return out.ErrorCounts[i].Code < out.ErrorCounts[j].Code
	})
	var outBothPass, outReferenceOnly, outCandidateOnly, outBothReview int
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE reference->>'decision'='accepted' AND candidate->>'decision'='accepted'),
		count(*) FILTER(WHERE reference->>'decision'='accepted' AND candidate->>'decision'='escalated'),
		count(*) FILTER(WHERE reference->>'decision'='escalated' AND candidate->>'decision'='accepted'),
		count(*) FILTER(WHERE reference->>'decision'='escalated' AND candidate->>'decision'='escalated')
		FROM eval_jev_shadow_samples WHERE campaign_id=$1 AND status='success'`, campaign.ID).Scan(&outBothPass, &outReferenceOnly, &outCandidateOnly, &outBothReview)
	if err != nil {
		return nil, err
	}
	out.Reversals = map[string]int{"both_pass": outBothPass, "reference_only": outReferenceOnly, "candidate_only": outCandidateOnly, "both_review": outBothReview}
	rows, err = tx.Query(ctx, `WITH paired AS (
		SELECT x.kind, a.key name, (a.value->>'score')::double precision rs, (b.value->>'score')::double precision cs,
		(a.value->>'confidence')::double precision rc, (b.value->>'confidence')::double precision cc
		FROM eval_jev_shadow_samples x CROSS JOIN LATERAL jsonb_each(x.reference->'dimensions') a
		JOIN LATERAL jsonb_each(x.candidate->'dimensions') b ON b.key=a.key
		WHERE x.campaign_id=$1 AND x.status='success')
		SELECT kind,name,count(*),avg(rs),avg(cs),percentile_cont(0.1) WITHIN GROUP(ORDER BY rs),percentile_cont(0.1) WITHIN GROUP(ORDER BY cs),
		avg(rc),avg(cc),percentile_cont(0.1) WITHIN GROUP(ORDER BY rc),percentile_cont(0.1) WITHIN GROUP(ORDER BY cc)
		FROM paired GROUP BY kind,name ORDER BY kind,name`, campaign.ID)
	if err != nil {
		return nil, fmt.Errorf("shadow criterion distribution: %w", err)
	}
	out.Criteria, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (JevShadowCriterion, error) {
		var c JevShadowCriterion
		err := row.Scan(&c.Kind, &c.Name, &c.Count, &c.ReferenceScoreMean, &c.CandidateScoreMean, &c.ReferenceScoreP10, &c.CandidateScoreP10, &c.ReferenceConfidenceMean, &c.CandidateConfidenceMean, &c.ReferenceConfidenceP10, &c.CandidateConfidenceP10)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}
