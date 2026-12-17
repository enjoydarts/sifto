package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	reviewWorkloadProvider    = "review_workload"
	reviewWorkloadVersion     = "review-workload-v1"
	reviewWorkloadMetric      = "detailed_review_records_per_100_articles"
	reviewWorkloadMinArticles = 100
)

var ErrReviewWorkloadBaselineInvalid = errors.New("invalid review workload baseline")

type ProductionWorkloadDay struct {
	LocalDate                  string   `json:"local_date"`
	EvaluationType             string   `json:"evaluation_type"`
	SummarizedArticles         int64    `json:"summarized_articles"`
	DetailedReviewLogs         int64    `json:"detailed_review_logs"`
	LogsPer100Articles         *float64 `json:"logs_per_100_articles"`
	CostUSD                    *float64 `json:"cost_usd"`
	BaselineID                 *string  `json:"baseline_id"`
	BaselineLogsPer100Articles *float64 `json:"baseline_logs_per_100_articles"`
	DeltaLogsPer100Articles    *float64 `json:"delta_logs_per_100_articles"`
	MinimumDailyArticles       int      `json:"minimum_daily_articles"`
	ComparisonStatus           string   `json:"comparison_status"`
}

const productionWorkloadRows = `
		WITH days AS (
			SELECT generate_series($2::date,$3::date,'1 day'::interval)::date AS local_date
		), articles AS (
			SELECT (sm.summarized_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date, count(*) AS n
			FROM item_summaries sm JOIN items i ON i.id=sm.item_id JOIN sources s ON s.id=i.source_id
			WHERE s.user_id=$1 AND sm.summarized_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND sm.summarized_at<(($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND sm.summarized_at<=$4::timestamptz
			GROUP BY 1
		), logs AS (
			SELECT (l.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,
				CASE l.purpose WHEN 'facts_check' THEN 'facts' ELSE 'faithfulness' END AS kind,
				count(*) AS n,sum(l.estimated_cost_usd) FILTER (WHERE l.estimated_cost_usd>=0 AND l.pricing_source<>'unknown') AS cost
			FROM llm_usage_logs l WHERE l.user_id=$1 AND l.execution_scope='production'
				AND l.purpose IN ('facts_check','faithfulness_check')
				AND l.created_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND l.created_at<(($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND l.created_at<=$4::timestamptz
			GROUP BY 1,2
		), direct AS (
			SELECT DISTINCT (decided_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,evaluation_type AS kind
			FROM production_evaluation_routes WHERE user_id=$1
				AND decided_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND decided_at<(($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND decided_at<=$4::timestamptz
		), workload AS (
			SELECT d.local_date,k.kind,coalesce(a.n,0) AS articles,coalesce(l.n,0) AS logs,
				100.0::float8*coalesce(l.n,0)/nullif(a.n,0) AS logs_per_100_articles,l.cost
			FROM days d CROSS JOIN (VALUES ('facts'),('faithfulness')) AS k(kind)
			LEFT JOIN articles a USING(local_date)
			LEFT JOIN logs l ON l.local_date=d.local_date AND l.kind=k.kind
			LEFT JOIN direct x ON x.local_date=d.local_date AND x.kind=k.kind
			WHERE x.kind IS NULL AND (a.n>0 OR l.n>0)
		)`

const productionWorkloadComparison = productionWorkloadRows + `,
		comparisons AS (
			SELECT w.*, b.id AS baseline_id,b.period_end,b.day_count,b.sample_count AS baseline_articles,
				b.detailed_review_logs AS baseline_logs,b.logs_per_100_articles AS baseline_value,
				coalesce(b.minimum_daily_count,$8::int) AS minimum_daily_articles
			FROM workload w LEFT JOIN eval_production_baselines b ON b.user_id=$1 AND b.evaluation_type=w.kind
				AND b.provider=$5 AND b.model_id=$6 AND b.comparison_fingerprint=$6 AND b.metric_key=$7
				AND b.status='active' AND b.activated_at<=$4::timestamptz
		), reported AS (
			SELECT c.*, c.logs_per_100_articles-c.baseline_value AS delta,
				100*c.logs::numeric*c.baseline_articles >=
					(100*c.baseline_logs::numeric+10*c.baseline_articles::numeric)*c.articles AS shift,
				CASE
					WHEN c.local_date>=($4::timestamptz AT TIME ZONE 'Asia/Tokyo')::date THEN 'day_incomplete'
					WHEN c.articles<c.minimum_daily_articles THEN 'insufficient_articles'
					WHEN c.baseline_id IS NULL THEN 'no_active_baseline'
					WHEN c.local_date<=c.period_end THEN 'baseline_period'
					ELSE 'eligible'
				END AS comparison_status
			FROM comparisons c
		)`

// ListEscalationWorkload reads the historical workload proxy on execution
// dates for which no direct route cohort was recorded. Retries can contribute
// multiple logs, so the resulting value can exceed 100. A zero means no matching
// usage rows were recorded, and this historical source has no log coverage metric.
func (r *EvaluationLabProductionRepo) ListEscalationWorkload(ctx context.Context, user string, since, until time.Time) ([]ProductionWorkloadDay, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, productionWorkloadComparison+`
		SELECT local_date::text,kind,articles,logs,logs_per_100_articles,cost,baseline_id::text,baseline_value,
			CASE WHEN comparison_status='eligible' THEN delta END,minimum_daily_articles,comparison_status
		FROM reported ORDER BY local_date,kind`, user, since.In(evaluationReportingZone).Format(time.DateOnly),
		until.In(evaluationReportingZone).Format(time.DateOnly), time.Now(), reviewWorkloadProvider, reviewWorkloadVersion,
		reviewWorkloadMetric, reviewWorkloadMinArticles)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProductionWorkloadDay, 0)
	for rows.Next() {
		var row ProductionWorkloadDay
		if err := rows.Scan(&row.LocalDate, &row.EvaluationType, &row.SummarizedArticles, &row.DetailedReviewLogs, &row.LogsPer100Articles,
			&row.CostUSD, &row.BaselineID, &row.BaselineLogsPer100Articles, &row.DeltaLogsPer100Articles,
			&row.MinimumDailyArticles, &row.ComparisonStatus); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *EvaluationLabProductionRepo) createWorkloadBaselineCandidate(ctx context.Context, user, evaluationType, model, fingerprint, start, end string, actor *string, minimumArticles int) (string, error) {
	if model != reviewWorkloadVersion || fingerprint != reviewWorkloadVersion {
		return "", fmt.Errorf("%w: unknown review workload series", ErrReviewWorkloadBaselineInvalid)
	}
	if evaluationType != "facts" && evaluationType != "faithfulness" {
		return "", fmt.Errorf("%w: unsupported evaluation type", ErrReviewWorkloadBaselineInvalid)
	}
	now := time.Now()
	if end >= now.In(evaluationReportingZone).Format(time.DateOnly) {
		return "", fmt.Errorf("%w: requires completed JST dates", ErrReviewWorkloadBaselineInvalid)
	}
	minimumArticles = max(minimumArticles, reviewWorkloadMinArticles)
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, productionWorkloadRows+`,
		eligible AS (
			SELECT count(*) AS days,sum(articles) AS articles,sum(logs) AS logs,
				jsonb_agg(jsonb_build_object('local_date',local_date,'summarized_articles',articles,
					'detailed_review_logs',logs) ORDER BY local_date) AS daily_observations
			FROM workload WHERE kind=$7 AND articles>=$8
		)
		INSERT INTO eval_production_baselines(user_id,evaluation_type,provider,model_id,comparison_fingerprint,metric_key,
			config_unknown,baseline_kind,period_start,period_end,day_count,sample_count,pass_count,pass_rate,
			detailed_review_logs,logs_per_100_articles,criterion_metrics,created_by,minimum_daily_count)
		SELECT $1,$7,$5,$6,$6,$9,true,'historical_observation',$2,$3,days,articles,NULL,NULL,logs,
			100.0::float8*logs/articles,jsonb_build_object('as_of',$4::timestamptz,'daily_observations',daily_observations),$10,$8
		FROM eligible WHERE days>=7
		RETURNING id::text`, user, start, end, now, reviewWorkloadProvider, reviewWorkloadVersion, evaluationType,
		minimumArticles, reviewWorkloadMetric, actor).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: requires at least seven historical days with %d summarized articles per day", ErrReviewWorkloadBaselineInvalid, minimumArticles)
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO eval_audit(user_id,action,details)
		VALUES($1,'production_baseline_candidate_created',jsonb_build_object('baseline_id',$2::uuid,'metric_key',$3::text,'actor_id',$4::uuid))`,
		user, id, reviewWorkloadMetric, actor); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}
