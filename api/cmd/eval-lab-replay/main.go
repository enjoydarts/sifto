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
	var pairPreview bool
	flag.BoolVar(&pairPreview, "pair-preview", false, "preview v3.1 pair aggregation alongside retained v3 rows (JSON, read-only)")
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
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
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
	var pairStart, pairEnd time.Time
	if pairPreview {
		var conflictingFlag string
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "baseline-start", "baseline-end", "incident-at", "minimum", "rule-version", "cusum-allowance", "cusum-threshold", "cutoff-hour":
				conflictingFlag = f.Name
			}
		})
		if conflictingFlag != "" {
			return fmt.Errorf("--%s is only available for detector replay", conflictingFlag)
		}
		pairStart, pairEnd, err = validatePairPreview(o.PeriodStart, o.PeriodEnd, o.Timezone, format, o.AsOf, time.Now())
		if err != nil {
			return err
		}
	}
	dsn := os.Getenv("EVAL_LAB_REPLAY_DATABASE_URL")
	if dsn == "" || (format != "json" && format != "markdown") {
		return fmt.Errorf("set EVAL_LAB_REPLAY_DATABASE_URL for a read-only connection and choose json or markdown")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("invalid replay database connection settings")
	}
	// All connections, including the archived-v3 SELECT, default to read-only.
	// Repository preview and replay also open explicit read-only transactions.
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("invalid replay database connection settings")
	}
	defer pool.Close()
	repo := repository.NewEvaluationLabProductionRepo(pool)
	if pairPreview {
		return writePairPreview(ctx, output, repo, user, pairStart, pairEnd, o.AsOf)
	}
	report, err := repo.ReplayEvaluationLab(ctx, user, o)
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
