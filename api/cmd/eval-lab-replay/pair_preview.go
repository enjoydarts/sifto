package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
)

func validatePairPreview(start, end, timezone, format string, asOf, now time.Time) (time.Time, time.Time, error) {
	if timezone != "Asia/Tokyo" || format != "json" {
		return time.Time{}, time.Time{}, fmt.Errorf("--pair-preview requires --timezone Asia/Tokyo and --format json")
	}
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	from, err := time.ParseInLocation(time.DateOnly, start, jst)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("--start requires a JST date (YYYY-MM-DD)")
	}
	to, err := time.ParseInLocation(time.DateOnly, end, jst)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("--end requires a JST date (YYYY-MM-DD)")
	}
	if to.Before(from) || to.Sub(from) > 30*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("--pair-preview requires a chronological range of at most 31 JST dates")
	}
	if asOf.Before(to.AddDate(0, 0, 1)) || asOf.After(now) {
		return time.Time{}, time.Time{}, fmt.Errorf("--as-of must be after the last JST day closes and no later than the current time")
	}
	return from, to, nil
}

type pairPreviewDay struct {
	LocalDate string                                  `json:"local_date"`
	Preview   []repository.ProductionEvaluatorPairDay `json:"preview_v3_1"`
	Archived  []repository.ProductionEvaluatorPairDay `json:"archived_v3"`
}

type pairPreviewReport struct {
	Mode                    string           `json:"mode"`
	Timezone                string           `json:"timezone"`
	From                    string           `json:"from"`
	To                      string           `json:"to"`
	AsOf                    time.Time        `json:"as_of"`
	MetricDefinitionVersion string           `json:"metric_definition_version"`
	Days                    []pairPreviewDay `json:"days"`
	Limitations             []string         `json:"limitations"`
}

func writePairPreview(ctx context.Context, output io.Writer, repo *repository.EvaluationLabProductionRepo, user string, from, to, cutoff time.Time) error {
	report := pairPreviewReport{
		Mode: "read_only_pair_preview", Timezone: "Asia/Tokyo", From: from.Format(time.DateOnly),
		To: to.Format(time.DateOnly), AsOf: cutoff, MetricDefinitionVersion: "v3.1",
		Days: []pairPreviewDay{},
		Limitations: []string{
			"preview_uses_retained_evidence_visible_at_cutoff",
			"missing_historical_plan_or_configuration_remains_unknown",
			"late_or_overwritten_evidence_may_be_unavailable_at_requested_cutoff",
			"empty_rows_do_not_establish_zero_planned_attempts",
			"archived_v3_ratios_use_legacy_denominators_and_are_not_v3_1_comparisons",
			"no_saved_revision_detector_execution_alert_or_delivery",
			"each_day_uses_a_separate_read_only_transaction_use_a_snapshot_for_cross_day_consistency",
		},
	}
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		localDate := day.Format(time.DateOnly)
		rows, err := repo.PreviewProductionPairDays(ctx, user, localDate, cutoff)
		if err != nil {
			return fmt.Errorf("pair preview %s: %w", localDate, err)
		}
		archived, err := repo.ListProductionPairsAsOf(ctx, user, day, day, "v3", &cutoff)
		if err != nil {
			return fmt.Errorf("archived pair rows %s: %w", localDate, err)
		}
		entry := pairPreviewDay{LocalDate: localDate, Preview: rows, Archived: archived}
		if entry.Preview == nil {
			entry.Preview = []repository.ProductionEvaluatorPairDay{}
		}
		if entry.Archived == nil {
			entry.Archived = []repository.ProductionEvaluatorPairDay{}
		}
		report.Days = append(report.Days, entry)
	}
	enc := json.NewEncoder(output)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
