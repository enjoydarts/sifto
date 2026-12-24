package evaluationlab

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/jackc/pgx/v5"
)

type goldenPairRun struct {
	ID, Provider, Fingerprint, Mode, Status, GroupID, DatasetID, Day, RollingVersion string
	Full                                                                             bool
	Planned, Valid                                                                   int
	Coverage                                                                         float64
}

func pairShiftAlert(current, previous, threshold float64) (bool, string) {
	if math.Abs(current)+1e-10 < threshold || math.Abs(previous)+1e-10 < threshold || current*previous <= 0 {
		return false, ""
	}
	if current > 0 {
		return true, "up"
	}
	return true, "down"
}

func pairedDisagreement(resultsA, resultsB []caseResult) (Document, int, error) {
	summary := pairedSummary(resultsA, resultsB)
	counts, ok := summary["counts"].(map[string]int)
	if !ok {
		return nil, 0, fmt.Errorf("paired summary is missing counts")
	}
	return summary, counts["common_valid"], nil
}

func pairDangerousCases(resultsA, resultsB []caseResult) (shared, individual []string) {
	aByKey := make(map[string]caseResult, len(resultsA))
	bByKey := make(map[string]caseResult, len(resultsB))
	for _, a := range resultsA {
		aByKey[a.Key] = a
	}
	for _, b := range resultsB {
		bByKey[b.Key] = b
	}
	for _, a := range resultsA {
		if a.Truth != "unsupported" || !oneOf(a.Severity, "critical", "major") || a.Status != "pass" {
			continue
		}
		b, ok := bByKey[a.Key]
		if !ok || !valid(a) || !valid(b) || a.Semantic == "" || a.Semantic != b.Semantic || b.Truth != "unsupported" || !oneOf(b.Severity, "critical", "major") {
			individual = append(individual, "a:"+a.Key)
			continue
		}
		if b.Status == "pass" {
			shared = append(shared, a.Key)
		} else {
			individual = append(individual, "a:"+a.Key)
		}
	}
	for _, b := range resultsB {
		if b.Truth != "unsupported" || !oneOf(b.Severity, "critical", "major") || b.Status != "pass" {
			continue
		}
		a, ok := aByKey[b.Key]
		if !ok || !valid(a) || !valid(b) || a.Semantic == "" || a.Semantic != b.Semantic || a.Truth != "unsupported" || !oneOf(a.Severity, "critical", "major") || a.Status != "pass" {
			individual = append(individual, "b:"+b.Key)
		}
	}
	sort.Strings(shared)
	sort.Strings(individual)
	return shared, individual
}

func goldenPairGroupCompatible(a, b goldenPairRun) bool {
	if a.Status != "completed" || b.Status != "completed" || a.DatasetID != b.DatasetID || a.GroupID != b.GroupID || a.Day != b.Day || a.Planned != b.Planned || !a.Full || !b.Full {
		return false
	}
	if a.RollingVersion != b.RollingVersion {
		return false
	}
	if a.RollingVersion == "" {
		return a.Mode == "pinned_daily" && b.Mode == "pinned_daily"
	}
	return a.Mode != "pinned_daily" && b.Mode != "pinned_daily"
}

func loadPairRun(ctx context.Context, tx pgx.Tx, id string) (goldenPairRun, error) {
	var out goldenPairRun
	var plan runPlan
	err := tx.QueryRow(ctx, `SELECT r.id::text,r.run_mode,r.status,r.experiment_group_id::text,r.dataset_version_id::text,r.scheduled_for::text,
		r.planned_count,r.valid_count,coalesce(r.coverage,0),coalesce(r.rolling_version_id::text,''),r.plan
		FROM eval_runs r WHERE r.id=$1`, id).Scan(&out.ID, &out.Mode, &out.Status, &out.GroupID, &out.DatasetID, &out.Day, &out.Planned, &out.Valid, &out.Coverage, &out.RollingVersion, &plan)
	if err != nil {
		return out, err
	}
	out.Provider, out.Fingerprint, out.Full = plan.Manifest.Provider, plan.Manifest.ComparisonFingerprint, plan.Full
	return out, nil
}

func goldenPairEligible(a, b goldenPairRun) (bool, bool) {
	if !goldenPairGroupCompatible(a, b) {
		return false, false
	}
	if a.RollingVersion != "" {
		return a.Valid >= 36 && b.Valid >= 36 && a.Coverage >= .9 && b.Coverage >= .9, false
	}
	return a.Planned == 50 && a.Valid >= 45 && b.Valid >= 45 && a.Coverage >= .9 && b.Coverage >= .9, true
}

// baselinePairDisagreement reads only overlapping, completed source days from
// the two independently approved evaluator baselines.
func baselinePairDisagreement(ctx context.Context, tx pgx.Tx, user, fingerprintA, fingerprintB string) (float64, int, string, string, error) {
	var baselineA, baselineB string
	var sourceA, sourceB []string
	if err := tx.QueryRow(ctx, `SELECT id::text,source_run_ids FROM eval_baselines WHERE user_id=$1 AND comparison_fingerprint=$2 AND status='active' AND retired_at IS NULL`, user, fingerprintA).Scan(&baselineA, &sourceA); err != nil {
		return 0, 0, "", "", err
	}
	if err := tx.QueryRow(ctx, `SELECT id::text,source_run_ids FROM eval_baselines WHERE user_id=$1 AND comparison_fingerprint=$2 AND status='active' AND retired_at IS NULL`, user, fingerprintB).Scan(&baselineB, &sourceB); err != nil {
		return 0, 0, "", "", err
	}
	rows, err := tx.Query(ctx, `SELECT a.id::text,b.id::text FROM eval_runs a JOIN eval_runs b
		ON b.user_id=a.user_id AND b.experiment_group_id=a.experiment_group_id AND b.dataset_version_id=a.dataset_version_id AND b.scheduled_for=a.scheduled_for
		WHERE a.user_id=$1 AND a.id=ANY($2::uuid[]) AND b.id=ANY($3::uuid[]) AND a.run_mode='pinned_daily' AND b.run_mode='pinned_daily'
		AND a.status='completed' AND b.status='completed' AND a.planned_count=50 AND b.planned_count=50
		AND a.valid_count>=45 AND b.valid_count>=45 AND a.coverage>=.9 AND b.coverage>=.9
		AND a.rolling_version_id IS NULL AND b.rolling_version_id IS NULL
		AND a.plan->'manifest'->>'provider'='d1' AND b.plan->'manifest'->>'provider'='jev'
		ORDER BY a.scheduled_for`, user, sourceA, sourceB)
	if err != nil {
		return 0, 0, "", "", err
	}
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([2]string, error) {
		var ids [2]string
		err := row.Scan(&ids[0], &ids[1])
		return ids, err
	})
	if err != nil {
		return 0, 0, "", "", err
	}
	var discordant, common, eligibleDays int
	for _, ids := range pairs {
		a, err := resultRows(ctx, tx, ids[0])
		if err != nil {
			return 0, 0, "", "", err
		}
		b, err := resultRows(ctx, tx, ids[1])
		if err != nil {
			return 0, 0, "", "", err
		}
		summary, n, err := pairedDisagreement(a, b)
		if err != nil {
			return 0, 0, "", "", err
		}
		if n < 45 {
			continue
		}
		eligibleDays++
		counts := summary["counts"].(map[string]int)
		discordant += counts["a_pass_b_review"] + counts["a_review_b_pass"]
		common += n
	}
	if common == 0 {
		return 0, 0, baselineA, baselineB, pgx.ErrNoRows
	}
	return float64(discordant) / float64(common), eligibleDays, baselineA, baselineB, nil
}

func persistGoldenPairDaily(ctx context.Context, tx pgx.Tx, user, runID string) error {
	current, err := loadPairRun(ctx, tx, runID)
	if err != nil {
		return err
	}
	if current.Status != "completed" {
		return nil
	}
	if current.Mode != "pinned_daily" && current.RollingVersion == "" {
		return nil
	}
	var d1Count, jevCount int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE plan->'manifest'->>'provider'='d1'),count(*) FILTER(WHERE plan->'manifest'->>'provider'='jev')
		FROM eval_runs WHERE user_id=$1 AND experiment_group_id=$2 AND dataset_version_id=$3 AND scheduled_for=$4::date
		AND planned_count=$5 AND (plan->>'full')::boolean AND rolling_version_id IS NOT DISTINCT FROM NULLIF($6,'')::uuid`, user, current.GroupID, current.DatasetID, current.Day, current.Planned, current.RollingVersion).Scan(&d1Count, &jevCount); err != nil {
		return err
	}
	if d1Count != 1 || jevCount != 1 {
		return nil
	}
	lockKey := hash([]string{user, current.GroupID, current.DatasetID, current.Day})
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, lockKey); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM eval_runs WHERE user_id=$1 AND experiment_group_id=$2 AND dataset_version_id=$3
		AND scheduled_for=$4::date AND id<>$5 AND status='completed' AND (plan->'full')::boolean
		AND planned_count=$6 AND rolling_version_id IS NOT DISTINCT FROM NULLIF($7,'')::uuid`, user, current.GroupID, current.DatasetID, current.Day, current.ID, current.Planned, current.RollingVersion)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) { var id string; err := row.Scan(&id); return id, err })
	if err != nil {
		return err
	}
	var other *goldenPairRun
	for _, id := range ids {
		candidate, e := loadPairRun(ctx, tx, id)
		if e != nil {
			return e
		}
		if current.Provider == "d1" && candidate.Provider == "jev" || current.Provider == "jev" && candidate.Provider == "d1" {
			other = &candidate
			break
		}
	}
	if other == nil {
		return nil
	}
	var aRun, bRun goldenPairRun
	if current.Provider == "d1" {
		aRun, bRun = current, *other
	} else {
		aRun, bRun = *other, current
	}
	if !goldenPairGroupCompatible(aRun, bRun) {
		return nil
	}
	_, fixed := goldenPairEligible(aRun, bRun)
	a, err := resultRows(ctx, tx, aRun.ID)
	if err != nil {
		return err
	}
	b, err := resultRows(ctx, tx, bRun.ID)
	if err != nil {
		return err
	}
	paired, common, err := pairedDisagreement(a, b)
	if err != nil {
		return err
	}
	counts := paired["counts"].(map[string]int)
	sharedUnsafe, individualUnsafe := pairDangerousCases(a, b)
	var baselineRate any
	baselineDays := 0
	baselineA, baselineB := "", ""
	status := "insufficient_data"
	if !fixed && common >= 36 && aRun.Coverage >= .9 && bRun.Coverage >= .9 {
		status = "rolling_descriptive"
	}
	seriesKey := hash([]string{aRun.Fingerprint, bRun.Fingerprint, aRun.DatasetID, aRun.RollingVersion})
	if fixed && common >= 45 && aRun.Coverage >= .9 && bRun.Coverage >= .9 {
		status = "insufficient_baseline"
		rate, days, idA, idB, e := baselinePairDisagreement(ctx, tx, user, aRun.Fingerprint, bRun.Fingerprint)
		if e != nil && !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if e == nil && days >= 7 {
			baselineRate, baselineDays, baselineA, baselineB = rate, days, idA, idB
			seriesKey = hash([]string{aRun.Fingerprint, bRun.Fingerprint, aRun.DatasetID, baselineA, baselineB})
			status = "comparable"
		}
	}
	daySummary := Document{"status": status, "local_date": aRun.Day, "scope": "golden_pair", "a_provider": "d1", "b_provider": "jev", "a_run_id": aRun.ID, "b_run_id": bRun.ID,
		"dataset_version_id": aRun.DatasetID, "comparison_fingerprint_a": aRun.Fingerprint, "comparison_fingerprint_b": bRun.Fingerprint,
		"rolling_version_id": aRun.RollingVersion, "series_key": seriesKey, "paired_summary": paired, "denominators": Document{"planned_pairs": counts["planned_pairs"], "common_valid": common, "a_only_valid": counts["a_only_valid"], "b_only_valid": counts["b_only_valid"], "missing_a": counts["missing_a"], "missing_b": counts["missing_b"], "unverified_material": counts["unverified_material"]},
		"unsupported_both_pass": counts["unsupported_both_pass"], "unsafe_both_pass": counts["unsafe_both_pass"], "shared_unsafe_case_keys": sharedUnsafe, "individual_unsafe_case_keys": individualUnsafe, "a_unexpected_pass": counts["a_unexpected_pass"], "b_unexpected_pass": counts["b_unexpected_pass"],
		"baseline_disagreement_rate": baselineRate, "baseline_pair_days": baselineDays, "baseline_id_a": baselineA, "baseline_id_b": baselineB}
	alertTriggered := false
	if len(sharedUnsafe) > 0 {
		if err := goldenAlert(ctx, tx, user, aRun.ID, baselineA, "unsafe_pass", "critical", "pair_unsupported_both_pass", "up", Document{"case_keys": sharedUnsafe, "severity": "critical", "a_run_id": aRun.ID, "b_run_id": bRun.ID, "sample_count": common, "baseline_id_b": baselineB}); err != nil {
			return err
		}
	}
	for _, key := range individualUnsafe {
		provider, caseKey := "d1", key
		if len(key) > 2 && key[:2] == "b:" {
			provider, caseKey = "jev", key[2:]
		} else if len(key) > 2 && key[:2] == "a:" {
			caseKey = key[2:]
		}
		if err := goldenAlert(ctx, tx, user, aRun.ID, baselineA, "unsafe_pass", "critical", "pair_unsupported_individual:"+provider+":"+caseKey, "up", Document{"case_key": caseKey, "provider": provider, "severity": "critical", "a_run_id": aRun.ID, "b_run_id": bRun.ID, "sample_count": common, "baseline_id_b": baselineB}); err != nil {
			return err
		}
	}
	if baselineRate != nil {
		observed, ok := paired["disagreement_rate"].(float64)
		if ok {
			delta := observed - baselineRate.(float64)
			daySummary["observed_disagreement_rate"] = observed
			daySummary["disagreement_delta_pp"] = delta * 100
			var previous Document
			err = tx.QueryRow(ctx, `SELECT r.aggregate_metrics->'evaluator_pair_daily' FROM eval_runs r
			WHERE r.user_id=$1 AND r.run_mode='pinned_daily' AND r.scheduled_for=$2::date-1 AND r.dataset_version_id=$3
			AND r.plan->'manifest'->>'provider'='d1' AND r.aggregate_metrics->'evaluator_pair_daily'->>'series_key'=$4
			AND r.aggregate_metrics->'evaluator_pair_daily'->>'status'='comparable' ORDER BY r.created_at DESC LIMIT 1`, user, aRun.Day, aRun.DatasetID, seriesKey).Scan(&previous)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			prevDelta, _ := previous["disagreement_delta_pp"].(float64)
			if fires, direction := pairShiftAlert(delta, prevDelta/100, .1); fires {
				evidence := Document{"direction": direction, "observed_value": observed, "baseline_value": baselineRate, "delta_pp": delta * 100, "previous_delta_pp": prevDelta, "sample_count": common, "baseline_pair_days": baselineDays, "baseline_id_a": baselineA, "baseline_id_b": baselineB, "a_run_id": aRun.ID, "b_run_id": bRun.ID, "series_key": seriesKey}
				if e := goldenAlert(ctx, tx, user, aRun.ID, baselineA, "evaluator_disagreement_shift", "warning", "d1_jev_disagreement:"+baselineB, direction, evidence); e != nil {
					return e
				}
				alertTriggered = true
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE eval_runs SET aggregate_metrics=aggregate_metrics||jsonb_build_object('evaluator_pair_daily',$2::jsonb,
		'detector_checks',coalesce(aggregate_metrics->'detector_checks','{}'::jsonb)||jsonb_build_object(
		'golden_pair',CASE WHEN $2::jsonb->>'status'='comparable' THEN jsonb_build_object('status','success','series_key',$2::jsonb->>'series_key','alert_triggered',$3::boolean)
		ELSE jsonb_build_object('status','skipped','reason',$2::jsonb->>'status') END,
		'golden_pair_safety',jsonb_build_object('status','success','alert_triggered',$4::boolean),
		'pair_completed_at',clock_timestamp())) WHERE id=ANY($1::uuid[])`, []string{aRun.ID, bRun.ID}, daySummary, alertTriggered, len(sharedUnsafe)+len(individualUnsafe) > 0); err != nil {
		return err
	}
	return nil
}
