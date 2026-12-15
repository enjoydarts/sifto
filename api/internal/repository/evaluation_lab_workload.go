package repository

import (
	"context"
	"time"
)

type ProductionWorkloadDay struct {
	LocalDate          string   `json:"local_date"`
	EvaluationType     string   `json:"evaluation_type"`
	SummarizedArticles int64    `json:"summarized_articles"`
	DetailedReviewLogs int64    `json:"detailed_review_logs"`
	LogsPer100Articles *float64 `json:"logs_per_100_articles"`
	CostUSD            *float64 `json:"cost_usd"`
}

// ListEscalationWorkload reads the historical workload proxy on execution
// dates for which no direct route cohort was recorded. Retries can contribute
// multiple logs, so the resulting value can exceed 100.
func (r *EvaluationLabProductionRepo) ListEscalationWorkload(ctx context.Context, user string, since, until time.Time) ([]ProductionWorkloadDay, error) {
	if err := validateProductionSignalRange(since, until); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		WITH days AS (
			SELECT generate_series($2::date,$3::date,'1 day'::interval)::date AS local_date
		), articles AS (
			SELECT (sm.summarized_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date, count(*) AS n
			FROM item_summaries sm JOIN items i ON i.id=sm.item_id JOIN sources s ON s.id=i.source_id
			WHERE s.user_id=$1 AND sm.summarized_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND sm.summarized_at<(($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
			GROUP BY 1
		), logs AS (
			SELECT (l.created_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,
				CASE l.purpose WHEN 'facts_check' THEN 'facts' ELSE 'faithfulness' END AS kind,
				count(*) AS n,sum(l.estimated_cost_usd) FILTER (WHERE l.estimated_cost_usd>=0 AND l.pricing_source<>'unknown') AS cost
			FROM llm_usage_logs l WHERE l.user_id=$1 AND l.execution_scope='production'
				AND l.purpose IN ('facts_check','faithfulness_check')
				AND l.created_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND l.created_at<(($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
			GROUP BY 1,2
		), direct AS (
			SELECT DISTINCT (decided_at AT TIME ZONE 'Asia/Tokyo')::date AS local_date,evaluation_type AS kind
			FROM production_evaluation_routes WHERE user_id=$1
				AND decided_at>=($2::date::timestamp AT TIME ZONE 'Asia/Tokyo')
				AND decided_at<(($3::date+1)::timestamp AT TIME ZONE 'Asia/Tokyo')
		)
		SELECT d.local_date::text,k.kind,coalesce(a.n,0),coalesce(l.n,0),
			100.0::float8*coalesce(l.n,0)/nullif(a.n,0),l.cost
		FROM days d CROSS JOIN (VALUES ('facts'),('faithfulness')) AS k(kind)
		LEFT JOIN articles a USING(local_date)
		LEFT JOIN logs l ON l.local_date=d.local_date AND l.kind=k.kind
		LEFT JOIN direct x ON x.local_date=d.local_date AND x.kind=k.kind
		WHERE x.kind IS NULL AND (a.n>0 OR l.n>0)
		ORDER BY d.local_date,k.kind`, user, since.Format(time.DateOnly), until.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProductionWorkloadDay, 0)
	for rows.Next() {
		var row ProductionWorkloadDay
		if err := rows.Scan(&row.LocalDate, &row.EvaluationType, &row.SummarizedArticles, &row.DetailedReviewLogs, &row.LogsPer100Articles, &row.CostUSD); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
