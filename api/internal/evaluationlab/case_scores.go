package evaluationlab

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"
)

const MaxCaseScoreLimit = 50

// CompareCaseScores returns saved numeric observations for valid cases whose
// case key and semantic input hash match in both runs. It intentionally omits
// prompts, snapshots, provider request identifiers, and provider responses.
func (s Store) CompareCaseScores(ctx context.Context, user, oldID, newID string, limit, offset int) (Document, error) {
	if oldID == newID || limit < 1 || limit > MaxCaseScoreLimit || offset < 0 {
		return nil, ErrInvalid
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, errors.New("case score comparison failed")
	}
	defer tx.Rollback(ctx)
	oldDataset, oldRolling, err := caseScoreRunScope(ctx, tx, user, oldID)
	if err != nil {
		return nil, errors.New("case score comparison failed")
	}
	newDataset, newRolling, err := caseScoreRunScope(ctx, tx, user, newID)
	if err != nil {
		return nil, errors.New("case score comparison failed")
	}
	rollingIncompatible := oldDataset != newDataset && (oldRolling || newRolling)
	var left, right []caseResult
	if !rollingIncompatible {
		oldRows, err := resultRows(ctx, tx, oldID)
		if err != nil {
			return nil, errors.New("case score comparison failed")
		}
		newRows, err := resultRows(ctx, tx, newID)
		if err != nil {
			return nil, errors.New("case score comparison failed")
		}
		left, right, _, _, _ = pairResults(oldRows, newRows)
	}
	oldObservations, err := runScoreObservations(ctx, tx, oldID)
	if err != nil {
		return nil, errors.New("case score comparison failed")
	}
	newObservations, err := runScoreObservations(ctx, tx, newID)
	if err != nil {
		return nil, errors.New("case score comparison failed")
	}
	pairs := make([]Document, 0, len(left))
	matchedCount, scoredCaseCount, pairedScoreCount := 0, 0, 0
	for i, before := range left {
		after := right[i]
		if !caseKey.MatchString(before.Key) || before.Key != after.Key {
			continue
		}
		matchedCount++
		oldObservation := oldObservations[before.Key]
		newObservation := newObservations[after.Key]
		oldScored := hasNumericObservation(oldObservation)
		newScored := hasNumericObservation(newObservation)
		if oldScored || newScored {
			scoredCaseCount++
		}
		if oldScored && newScored {
			pairedScoreCount++
		}
		pairs = append(pairs, Document{
			"case_key":  before.Key,
			"baseline":  caseScoreObservation(oldObservation, before.Status),
			"candidate": caseScoreObservation(newObservation, after.Status),
		})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i]["case_key"].(string) < pairs[j]["case_key"].(string) })
	total := len(pairs)
	start := min(offset, total)
	end := min(start+limit, total)
	page := pairs[start:end]
	pageItems := make([]any, 0, len(page))
	for _, item := range page {
		pageItems = append(pageItems, item)
	}
	status := "available"
	if rollingIncompatible {
		status = "incomparable_rolling_versions"
	} else if matchedCount == 0 {
		status = "no_common_valid_cases"
	} else if scoredCaseCount == 0 {
		status = "scores_unavailable"
	} else if pairedScoreCount < matchedCount {
		status = "partially_available"
	}
	result := Document{
		"status":                               status,
		"total_common_valid_cases":             matchedCount,
		"cases_with_score_observations":        scoredCaseCount,
		"cases_with_paired_score_observations": pairedScoreCount,
		"offset":                               offset,
		"limit":                                limit,
		"returned_count":                       len(page),
		"has_more":                             end < total,
		"provider_raw_response_status":         "not_saved_not_available",
		"score_scales":                         Document{"aggregate_raw_score": "gate aggregate score, normalized 0-1", "confidence": "gate minimum confidence, normalized 0-1", "criterion_score": "normalized 0-1", "criterion_raw_score": "provider raw score, 0-4"},
		"cases":                                pageItems,
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, errors.New("case score comparison failed")
	}
	return result, nil
}

func caseScoreRunScope(ctx context.Context, tx pgx.Tx, user, runID string) (string, bool, error) {
	var dataset string
	var rolling bool
	if err := tx.QueryRow(ctx, `SELECT dataset_version_id::text,rolling_version_id IS NOT NULL FROM eval_runs WHERE user_id=$1 AND id=$2`, user, runID).Scan(&dataset, &rolling); err != nil {
		return "", false, errors.New("case score comparison failed")
	}
	return dataset, rolling, nil
}

type numericObservation struct {
	RawScore   json.RawMessage            `json:"raw_score"`
	Confidence json.RawMessage            `json:"confidence"`
	Criteria   map[string]json.RawMessage `json:"criteria_scores"`
}

func runScoreObservations(ctx context.Context, db queryer, runID string) (map[string]numericObservation, error) {
	rows, err := db.Query(ctx, `SELECT x.case_key,jsonb_build_object('raw_score',x.observation->'raw_score',
		'confidence',x.observation->'confidence','criteria_scores',x.observation->'criteria_scores')
		FROM eval_run_results x WHERE x.run_id=$1`, runID)
	if err != nil {
		return nil, errors.New("case score comparison failed")
	}
	defer rows.Close()
	out := make(map[string]numericObservation)
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, errors.New("case score comparison failed")
		}
		var observation numericObservation
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &observation); err != nil {
				return nil, errors.New("case score comparison failed")
			}
		}
		out[key] = observation
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("case score comparison failed")
	}
	return out, nil
}

func hasNumericObservation(observation numericObservation) bool {
	return numericJSON(observation.RawScore) != nil || numericJSON(observation.Confidence) != nil || hasNumericCriterion(observation.Criteria)
}

func hasNumericCriterion(criteria map[string]json.RawMessage) bool {
	for name, raw := range criteria {
		if !caseAuditCriterion(name) {
			continue
		}
		var values map[string]json.RawMessage
		if json.Unmarshal(raw, &values) != nil {
			continue
		}
		if numericJSON(values["score"]) != nil || numericJSON(values["raw_score"]) != nil || numericJSON(values["confidence"]) != nil {
			return true
		}
	}
	return false
}

func numericJSON(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	return value
}

func caseScoreObservation(observation numericObservation, decision string) Document {
	criteria := make(map[string]Document, len(observation.Criteria))
	for key, raw := range observation.Criteria {
		if !caseAuditCriterion(key) {
			continue
		}
		var values map[string]json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			continue
		}
		criteria[key] = Document{"score": numericJSON(values["score"]), "raw_score": numericJSON(values["raw_score"]), "confidence": numericJSON(values["confidence"])}
	}
	return Document{
		"decision":   decision,
		"raw_score":  numericJSON(observation.RawScore),
		"confidence": numericJSON(observation.Confidence),
		"criteria":   criteria,
	}
}
