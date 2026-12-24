package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

type productionCriterion struct {
	Scale          string   `json:"scale,omitempty"`
	RubricHash     string   `json:"rubric_hash,omitempty"`
	Count          int      `json:"count"`
	SampleCount    int      `json:"sample_count,omitempty"`
	ThresholdCount int      `json:"threshold_count"`
	LowCount       int      `json:"low_count"`
	LowRate        *float64 `json:"low_rate"`
	Mean           *float64 `json:"mean"`
	P10            *float64 `json:"p10,omitempty"`
	IQR            *float64 `json:"iqr,omitempty"`
	Threshold      *float64 `json:"threshold"`
	MissingCount   int      `json:"missing_count"`
	Histogram      []int    `json:"histogram,omitempty"`
}

const productionCriterionJSON = `criterion_distribution||
	CASE WHEN confidence_sample_count>0 THEN jsonb_build_object('minimum_confidence',
	  jsonb_build_object('threshold_count',confidence_sample_count,'count',confidence_sample_count,
		'low_count',low_confidence_count,'low_rate',low_confidence_count::float8/confidence_sample_count))
	  ELSE '{}'::jsonb END`

func (r *EvaluationLabProductionRepo) productionBaselineCriteria(ctx context.Context, user, kind, provider, model, fingerprint, since, until string, minimum int) ([]byte, error) {
	rows, err := r.db.Query(ctx, `SELECT `+productionCriterionJSON+`
		FROM eval_daily_signals WHERE user_id=$1 AND evaluation_type=$2 AND provider=$3 AND model_id=$4
		AND comparison_fingerprint=$5 AND local_date BETWEEN $6::date AND $7::date
		AND aggregation_complete AND valid_count>=$8 ORDER BY local_date`,
		user, kind, provider, model, fingerprint, since, until, minimum)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pooled := map[string]productionCriterion{}
	meanSums := map[string]float64{}
	meanCounts := map[string]int{}
	// Tail comparisons use the daily statistic against the same statistic on baseline days.
	p10Days, iqrDays := map[string][]float64{}, map[string][]float64{}
	for rows.Next() {
		var daily map[string]productionCriterion
		if err := rows.Scan(&daily); err != nil {
			return nil, err
		}
		for key, part := range daily {
			current, exists := pooled[key]
			if !exists {
				current = productionCriterion{Scale: part.Scale, RubricHash: part.RubricHash, Threshold: part.Threshold}
				if len(part.Histogram) == 10 {
					current.Histogram = make([]int, 10)
				}
			}
			if current.Scale != part.Scale || current.RubricHash != part.RubricHash || len(part.Histogram) != 10 {
				current.Scale = ""
				current.Histogram = nil
			}
			for i := range current.Histogram {
				current.Histogram[i] += part.Histogram[i]
			}
			if current.Threshold != nil && (part.Threshold == nil || *current.Threshold != *part.Threshold) {
				current.Threshold = nil
			}
			if part.Mean != nil {
				meanSums[key] += *part.Mean * float64(part.Count)
				meanCounts[key] += part.Count
			}
			if part.Count >= 40 && part.P10 != nil && part.IQR != nil {
				p10Days[key] = append(p10Days[key], *part.P10)
				iqrDays[key] = append(iqrDays[key], *part.IQR)
			}
			current.Count += part.Count
			current.MissingCount += part.MissingCount
			current.ThresholdCount += part.ThresholdCount
			current.LowCount += part.LowCount
			pooled[key] = current
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for key, value := range pooled {
		value.SampleCount = value.ThresholdCount
		value.LowRate = evaluationFraction(value.LowCount, value.ThresholdCount)
		if meanCounts[key] > 0 {
			mean := meanSums[key] / float64(meanCounts[key])
			value.Mean = &mean
		}
		if len(p10Days[key]) >= 7 {
			p10, iqr := medianFloat(p10Days[key]), medianFloat(iqrDays[key])
			value.P10, value.IQR = &p10, &iqr
		}
		pooled[key] = value
	}
	return json.Marshal(pooled)
}

func productionHistogramDistance(a, b productionCriterion) (float64, bool) {
	if a.Scale != "0..1" || b.Scale != a.Scale || a.RubricHash == "" || b.RubricHash != a.RubricHash ||
		len(a.Histogram) != 10 || len(b.Histogram) != 10 || a.Count < 40 || b.Count < 40 {
		return 0, false
	}
	var distance float64
	for i, v := range a.Histogram {
		distance += math.Abs(float64(v)/float64(a.Count) - float64(b.Histogram[i])/float64(b.Count))
	}
	return distance / 2, true
}

func (r *EvaluationLabProductionRepo) detectCriterionChanges(ctx context.Context, tx pgx.Tx, user, signalID, seriesKey, baselineID string, baselineUnknown bool, baselineJSON, currentJSON []byte, day time.Time) (bool, error) {
	fired := false
	baseline, current, previous := map[string]productionCriterion{}, map[string]productionCriterion{}, map[string]productionCriterion{}
	if err := json.Unmarshal(baselineJSON, &baseline); err != nil {
		return false, err
	}
	if err := json.Unmarshal(currentJSON, &current); err != nil {
		return false, err
	}
	previousErr := tx.QueryRow(ctx, `SELECT `+productionCriterionJSON+` FROM eval_daily_signals d
		WHERE d.id IN (SELECT p.id FROM eval_daily_signals now JOIN eval_daily_signals p
		  ON (p.user_id,p.evaluation_type,p.provider,p.model_id,p.comparison_fingerprint)=
		     (now.user_id,now.evaluation_type,now.provider,now.model_id,now.comparison_fingerprint)
		  AND p.local_date=now.local_date-1 AND p.aggregation_complete
		  WHERE now.id=$1 AND now.user_id=$2)`, signalID, user).Scan(&previous)
	if previousErr != nil && !errors.Is(previousErr, pgx.ErrNoRows) {
		return false, previousErr
	}
	for key, observed := range current {
		prior, ok := baseline[key]
		if !ok {
			continue
		}
		before := previous[key]
		if prior.LowRate != nil && observed.LowRate != nil && max(prior.ThresholdCount, prior.SampleCount) >= 40 && observed.ThresholdCount >= 40 {
			delta := *observed.LowRate - *prior.LowRate
			direction := "up"
			if delta < 0 {
				direction = "down"
			}
			continued := before.LowRate != nil && before.ThresholdCount >= 40 && sameProductionDirection(delta, *before.LowRate-*prior.LowRate, .10)
			metric := ""
			switch {
			case math.Abs(delta) >= .20-1e-10:
				metric = "criterion_low_score_step"
			case continued:
				metric = "below_threshold_shift"
			}
			if metric != "" {
				if key == "minimum_confidence" {
					metric = "confidence_low_" + metric
				}
				if err := writeProductionCriterionAlert(ctx, tx, user, signalID, seriesKey, baselineID, key, metric, direction, "below_threshold",
					*prior.LowRate, *observed.LowRate, observed.ThresholdCount, baselineUnknown, day); err != nil {
					return false, err
				}
				fired = true
			}
		}
		if baselineUnknown {
			continue
		}
		distance, comparable := productionHistogramDistance(prior, observed)
		priorDistance, priorComparable := productionHistogramDistance(prior, before)
		if comparable && priorComparable && distance >= .20-1e-10 && priorDistance >= .20-1e-10 {
			if err := writeProductionCriterionAlert(ctx, tx, user, signalID, seriesKey, baselineID, key,
				"criterion_distribution_shift", "up", "tvd", 0, distance, observed.Count, false, day); err != nil {
				return false, err
			}
			fired = true
		}
		if comparable && priorComparable {
			for _, tail := range []struct {
				name, direction             string
				baseline, previous, current *float64
				limit                       float64
			}{
				{"p10", "down", prior.P10, before.P10, observed.P10, .10},
				{"iqr", "up", prior.IQR, before.IQR, observed.IQR, .15},
			} {
				if tail.baseline == nil || tail.previous == nil || tail.current == nil {
					continue
				}
				delta, previousDelta := *tail.current-*tail.baseline, *tail.previous-*tail.baseline
				if (delta < 0) != (tail.direction == "down") || !sameProductionDirection(delta, previousDelta, tail.limit) {
					continue
				}
				if err := writeProductionCriterionAlert(ctx, tx, user, signalID, seriesKey, baselineID, key,
					"criterion_distribution_shift", tail.direction, tail.name, *tail.baseline, *tail.current, observed.Count, false, day); err != nil {
					return false, err
				}
				fired = true
			}
		}
		if prior.Mean != nil && observed.Mean != nil && before.Mean != nil &&
			prior.Count >= 40 && observed.Count >= 40 && before.Count >= 40 && comparable && priorComparable {
			delta := *observed.Mean - *prior.Mean
			if sameProductionDirection(delta, *before.Mean-*prior.Mean, .10) {
				direction := "up"
				if delta < 0 {
					direction = "down"
				}
				if err := writeProductionCriterionAlert(ctx, tx, user, signalID, seriesKey, baselineID, key,
					"score_shift", direction, "mean", *prior.Mean, *observed.Mean, observed.Count, false, day); err != nil {
					return false, err
				}
				fired = true
			}
		}
	}
	return fired, nil
}

func sameProductionDirection(delta, previous, limit float64) bool {
	return delta*previous > 0 && math.Abs(delta) >= limit-1e-10 && math.Abs(previous) >= limit-1e-10
}

func writeProductionCriterionAlert(ctx context.Context, tx pgx.Tx, user, signalID, seriesKey, baselineID, key, metric, direction, basis string,
	prior, observed float64, count int, unknown bool, day time.Time) error {
	localDay := day.In(evaluationReportingZone).Format(time.DateOnly)
	confidence, severity := "suspected", "warning"
	if unknown {
		confidence = "inconclusive"
	}
	if metric == "criterion_low_score_step" || metric == "confidence_low_criterion_low_score_step" {
		severity = "critical"
	}
	existing, err := tx.Exec(ctx, `UPDATE eval_change_points SET evidence_snapshot=evidence_snapshot ||
		jsonb_build_object('last_observed_local_date',$6::text,'last_observed_value',$7::float8)
		WHERE user_id=$1 AND series_key=$2 AND criterion_key=$3 AND metric_key=$4 AND direction=$5 AND state<>'resolved'
		AND coalesce(evidence_snapshot->>'rule_component',$8)=$8`,
		user, seriesKey, key, metric, direction, localDay, observed, basis)
	if err != nil || existing.RowsAffected() > 0 {
		return err
	}
	dedupe := fmt.Sprintf("%s:%s:%s:%s:%s:%s:%s", user, seriesKey, key, metric, direction, basis, localDay)
	_, err = tx.Exec(ctx, `INSERT INTO eval_change_points(user_id,signal_source,series_key,metric_key,criterion_key,baseline_id,
		detector_version,algorithm,direction,suspected_start_day,signal_day_id,pre_rate,post_rate,delta_pp,sample_count,evidence_snapshot,confidence_status,dedupe_key)
		VALUES($1,'production',$2,$3,$4,$5,'criterion-v2','step',$6,$7::date,$8,$9,$10,100*($10::float8-$9::float8),$11,
		jsonb_build_object('severity',$12::text,'observed_local_date',$7::text,'criterion_key',$4::text,'config_unknown',$13::bool,'rule_component',$16::text),$14,$15)
		ON CONFLICT(dedupe_key) DO NOTHING`, user, seriesKey, metric, key, baselineID, direction, localDay, signalID,
		prior, observed, count, severity, unknown, confidence, dedupe, basis)
	return err
}
