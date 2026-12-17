package repository

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

type productionObservation struct {
	Day  time.Time
	Rate float64
}

type ProductionDetectorRules struct {
	Allowance float64 `json:"cusum_allowance"`
	Threshold float64 `json:"cusum_threshold"`
}

var defaultProductionDetectorRules = ProductionDetectorRules{Allowance: .05, Threshold: .25}

type productionChangeWindow struct {
	Up, Down      float64
	UpStart       *time.Time
	DownStart     *time.Time
	LastNormal    *time.Time
	PreviousDelta *float64
	HasGap        bool
}

// Replay the canonical observations in date order. A correction to a prior
// day's counts changes the next calculation without consuming a day twice.
func replayProductionObservations(observations []productionObservation, baseline float64) productionChangeWindow {
	return replayProductionWithRules(observations, baseline, defaultProductionDetectorRules)
}

func replayProductionWithRules(observations []productionObservation, baseline float64, rules ProductionDetectorRules) productionChangeWindow {
	var result productionChangeWindow
	var lastDay time.Time
	var lastDelta float64
	for _, observation := range observations {
		if !lastDay.IsZero() && !observation.Day.Equal(lastDay.AddDate(0, 0, 1)) {
			result.Up, result.Down = 0, 0
			result.UpStart, result.DownStart, result.PreviousDelta = nil, nil, nil
			result.HasGap = true
		} else if !lastDay.IsZero() {
			previous := lastDelta
			result.PreviousDelta = &previous
		}
		delta := observation.Rate - baseline
		up, down := maxFloat(0, result.Up+delta-rules.Allowance), maxFloat(0, result.Down-delta-rules.Allowance)
		switch {
		case up <= 1e-10:
			result.UpStart = nil
		case result.Up <= 1e-10:
			day := observation.Day
			result.UpStart = &day
		}
		switch {
		case down <= 1e-10:
			result.DownStart = nil
		case result.Down <= 1e-10:
			day := observation.Day
			result.DownStart = &day
		}
		if math.Abs(delta) < rules.Allowance {
			day := observation.Day
			result.LastNormal = &day
		}
		result.Up, result.Down = up, down
		lastDay, lastDelta = observation.Day, delta
	}
	return result
}

func classifyProductionObservation(delta float64, window productionChangeWindow, rules ProductionDetectorRules) (string, string) {
	const epsilon = 1e-10
	switch {
	case delta <= -.20+epsilon:
		return "pass_rate_large_shift", "down"
	case delta >= .20-epsilon:
		return "pass_rate_large_shift", "up"
	case window.PreviousDelta != nil && delta >= .10-epsilon && *window.PreviousDelta >= .10-epsilon:
		return "pass_rate_shift", "up"
	case window.PreviousDelta != nil && delta <= -.10+epsilon && *window.PreviousDelta <= -.10+epsilon:
		return "pass_rate_shift", "down"
	case window.Down >= rules.Threshold-epsilon:
		return "pass_rate_cusum", "down"
	case window.Up >= rules.Threshold-epsilon:
		return "pass_rate_cusum", "up"
	default:
		return "", ""
	}
}

func productionObservations(ctx context.Context, tx pgx.Tx, user, kind, provider, model, fingerprint, periodEnd, observedDay string, minimum int) ([]productionObservation, error) {
	rows, err := tx.Query(ctx, `SELECT local_date,CASE WHEN provider='routing' THEN escalation_requested_rate ELSE pass_rate END
		FROM eval_daily_signals WHERE user_id=$1 AND evaluation_type=$2 AND provider=$3 AND model_id=$4 AND comparison_fingerprint=$5
		AND local_date>$6::date AND local_date<=$7::date AND aggregation_complete
		AND ((provider='routing' AND escalation_requested_rate IS NOT NULL AND review_requested_count+direct_continue_count >= $8
			AND (review_requested_count+direct_continue_count)::float8/nullif(unique_routing_attempts,0)>=.9)
		  OR (provider<>'routing' AND pass_rate IS NOT NULL AND valid_count >= $8)) ORDER BY local_date`,
		user, kind, provider, model, fingerprint, periodEnd, observedDay, minimum)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (productionObservation, error) {
		var observation productionObservation
		err := row.Scan(&observation.Day, &observation.Rate)
		return observation, err
	})
}
