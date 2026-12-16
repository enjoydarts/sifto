// eval-lab-replay reads stored observations under a repeatable, read-only transaction.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "eval-lab-replay:", err)
		os.Exit(1)
	}
}

func run(output io.Writer) error {
	var o repository.EvaluationReplayOptions
	var user, asOf, incident, format string
	flag.StringVar(&user, "user", "", "tenant user UUID (omitted from output)")
	flag.StringVar(&o.BaselineStart, "baseline-start", "", "first baseline JST date")
	flag.StringVar(&o.BaselineEnd, "baseline-end", "", "last baseline JST date")
	flag.StringVar(&o.PeriodStart, "start", "", "first comparison JST date")
	flag.StringVar(&o.PeriodEnd, "end", "", "last comparison JST date")
	flag.StringVar(&asOf, "as-of", "", "latest visible cutoff, RFC3339")
	flag.StringVar(&incident, "incident-at", "", "reference event time for reporting delay only, RFC3339")
	flag.StringVar(&o.Timezone, "timezone", "Asia/Tokyo", "reporting timezone")
	flag.IntVar(&o.CutoffHour, "cutoff-hour", 3, "next-day JST closing hour")
	flag.IntVar(&o.Minimum, "minimum", 100, "minimum valid observations per daily comparison")
	flag.StringVar(&o.RuleVersion, "rule-version", "cusum-v1", "replay detector version")
	flag.Float64Var(&o.Rules.Allowance, "cusum-allowance", .05, "two-sided CUSUM allowance")
	flag.Float64Var(&o.Rules.Threshold, "cusum-threshold", .25, "two-sided CUSUM alarm threshold")
	flag.StringVar(&format, "format", "json", "json or markdown")
	flag.Parse()
	if _, err := uuid.Parse(user); err != nil {
		return fmt.Errorf("--user must be a tenant UUID")
	}
	var err error
	o.AsOf, err = time.Parse(time.RFC3339, asOf)
	if err != nil {
		return fmt.Errorf("--as-of requires an RFC3339 cutoff")
	}
	if incident != "" {
		at, err := time.Parse(time.RFC3339, incident)
		if err != nil {
			return fmt.Errorf("--incident-at requires an RFC3339 time")
		}
		o.IncidentAt = &at
	}
	dsn := os.Getenv("EVAL_LAB_REPLAY_DATABASE_URL")
	if dsn == "" || (format != "json" && format != "markdown") {
		return fmt.Errorf("set EVAL_LAB_REPLAY_DATABASE_URL for a read-only connection and choose json or markdown")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("invalid replay database connection settings")
	}
	defer pool.Close()
	report, err := repository.NewEvaluationLabProductionRepo(pool).ReplayEvaluationLab(ctx, user, o)
	if err != nil {
		return err
	}
	if format == "json" {
		enc := json.NewEncoder(output)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	var doc strings.Builder
	fmt.Fprintf(&doc, "# Evaluation Lab historical replay\n\n- Baseline: %s to %s\n- Comparison: %s to %s\n- Cutoff: %s, %02d:00 JST closing\n- Rules: %s (k=%g, h=%g), minimum %d\n- Source: %s (%d recorded, %d reconstructed, %d missing dates)\n",
		report.BaselineStart, report.BaselineEnd, report.PeriodStart, report.PeriodEnd, report.AsOf.Format(time.RFC3339),
		report.CutoffHour, report.RuleVersion, report.Rules.Allowance, report.Rules.Threshold, report.Minimum,
		report.Source, report.RecordedDays, report.ReconstructedDays, report.NoObservationDays)
	for _, note := range report.Limitations {
		fmt.Fprintf(&doc, "- %s\n", note)
	}
	doc.WriteString("\n| Series | Metric | Status | First alert | Valid/missing days | Delay hours | Hours ahead of cost | Pre-incident alerts / days | Recovery |\n|---|---|---|---|---:|---:|---:|---:|---|\n")
	for _, m := range report.Metrics {
		hours := func(value *float64) string {
			if value == nil {
				return "—"
			}
			return fmt.Sprintf("%.1f", *value)
		}
		escape := strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ")
		fmt.Fprintf(&doc, "| %s | %s | %s | %s | %d/%d | %s | %s | %d / %d | %s |\n",
			escape.Replace(strings.Join([]string{m.Kind, m.Provider, m.Model, m.Fingerprint}, " ")),
			escape.Replace(m.Metric), m.ComparisonStatus, m.FirstDetectedDay,
			m.ValidDays, m.MissingDays, hours(m.DelayHours), hours(m.LeadBeforeCostHours), m.PreIncidentAlerts, m.PreIncidentValidDays, m.RecoveryDay)
	}
	_, err = io.WriteString(output, doc.String())
	return err
}
