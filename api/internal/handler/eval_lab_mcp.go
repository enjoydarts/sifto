package handler

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/evaluationlab"
	"github.com/enjoydarts/sifto/api/internal/middleware"
	"github.com/enjoydarts/sifto/api/internal/model"
	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type EvalLabMCPStore interface {
	Datasets(context.Context, string) ([]evaluationlab.Document, error)
	GoldenSeries(context.Context, string) ([]evaluationlab.Document, error)
	RollingVersions(context.Context, string, string) ([]evaluationlab.Document, error)
	Versions(context.Context, string, string) ([]evaluationlab.Document, error)
	Runs(context.Context, string, evaluationlab.RunFilter) ([]evaluationlab.Document, error)
	Alerts(context.Context, string, int) ([]evaluationlab.Document, error)
	Baselines(context.Context, string) ([]evaluationlab.Document, error)
	Compare(context.Context, string, string, string) (evaluationlab.Document, error)
	UpgradeReviews(context.Context, string, int) ([]evaluationlab.Document, error)
}

type evalLabMCPFilteredAlertsReader interface {
	FilteredAlerts(context.Context, string, evaluationlab.AlertFilter) ([]evaluationlab.Document, error)
}

type evalLabMCPLimitedGoldenSeriesReader interface {
	GoldenSeriesLimited(context.Context, string, int) ([]evaluationlab.Document, error)
}

type evalLabMCPGoldenCaseAuditReader interface {
	GoldenRunCaseAudit(context.Context, string, string) (evaluationlab.Document, error)
}

type evalLabMCPRunBaselinesReader interface {
	BaselinesForRuns(context.Context, string, []string, []string) ([]evaluationlab.Document, error)
}

type evalLabMCPCaseScoreReader interface {
	CompareCaseScores(context.Context, string, string, string, int, int) (evaluationlab.Document, error)
}

type EvalLabMCPProductionReader interface {
	ListSignals(context.Context, string, time.Time, time.Time) ([]repository.ProductionDailySignal, error)
	ListChangePoints(context.Context, string, time.Time, time.Time) ([]repository.ProductionChangePoint, error)
	ListChangePointsByDetectionDate(context.Context, string, time.Time, time.Time) ([]repository.ProductionChangePoint, error)
	ListEscalationWorkload(context.Context, string, time.Time, time.Time) ([]repository.ProductionWorkloadDay, error)
}

type EvalLabMCPArticleAnalyticsReader interface {
	ListArticleTaskCosts(context.Context, string, time.Time, time.Time) ([]repository.ArticleTaskCostDay, error)
	ListArticleTaskCostAlerts(context.Context, string, time.Time, time.Time) ([]repository.ArticleTaskCostAlert, error)
	ListArticleTaskCostBaselines(context.Context, string) ([]repository.ArticleTaskCostBaseline, error)
	CompareInputComposition(context.Context, string, time.Time, time.Time, time.Time, time.Time) (repository.InputCompositionComparison, error)
	ListProductionPairsAsOf(context.Context, string, time.Time, time.Time, string, *time.Time) ([]repository.ProductionEvaluatorPairDay, error)
}

type EvalLabMCPBacktestReader interface {
	ListBacktests(context.Context, string, time.Time, time.Time) ([]repository.EvaluationBacktestSummary, error)
}

type EvalLabMCPTransitionReader interface {
	ListProductionTransitions(context.Context, string, time.Time, time.Time) ([]repository.EvaluationBaselineTransition, error)
}

type EvalLabMCPJevShadowReader interface {
	Report(context.Context, string, time.Time) (*repository.JevShadowReport, error)
}

type EvalLabMCPUserLookup interface {
	GetByID(context.Context, string) (*model.User, error)
}

type EvalLabMCPDependencies struct {
	Store      EvalLabMCPStore
	Production EvalLabMCPProductionReader
	Users      EvalLabMCPUserLookup
	Auth       *service.PromptAdminAuthService
	Health     EvalLabMCPHealthReader
	Delivery   EvalLabMCPDeliveryReader
	Jobs       EvalLabMCPJobHistoryReader
	JevShadow  EvalLabMCPJevShadowReader
}

type evalLabAdminContextKey struct{}

type evalLabMCPListInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"Maximum rows to return. Defaults to 20 and is capped at 100."`
}

type evalLabMCPHistoryInput struct {
	evalLabMCPDateRangeInput
	Limit                 int    `json:"limit,omitempty"`
	DatasetVersionID      string `json:"dataset_version_id,omitempty"`
	Provider              string `json:"provider,omitempty"`
	Model                 string `json:"model,omitempty"`
	RunMode               string `json:"run_mode,omitempty"`
	Status                string `json:"status,omitempty"`
	ComparisonFingerprint string `json:"comparison_fingerprint,omitempty"`
}

type evalLabMCPDatasetInput struct {
	DatasetID string `json:"dataset_id,omitempty"`
}

type evalLabMCPDateRangeInput struct {
	From string `json:"from,omitempty" jsonschema:"Inclusive JST date YYYY-MM-DD. Provide both dates or omit both for the latest 30 complete days."`
	To   string `json:"to,omitempty" jsonschema:"Inclusive JST date YYYY-MM-DD. When both dates are omitted, the range ends yesterday."`
}

type evalLabMCPPairInput struct {
	evalLabMCPDateRangeInput
	MetricDefinitionVersion string `json:"metric_definition_version,omitempty" jsonschema:"latest (default), v3.1, or archived v3 definition. Legacy coverage is not eligible for monitoring."`
	AsOf                    string `json:"as_of,omitempty" jsonschema:"Optional RFC3339 publication cutoff; defaults to latest."`
}

type evalLabMCPCompositionInput struct {
	BeforeFrom string `json:"before_from" jsonschema:"Inclusive before-period date YYYY-MM-DD."`
	BeforeTo   string `json:"before_to" jsonschema:"Inclusive before-period date YYYY-MM-DD."`
	AfterFrom  string `json:"after_from" jsonschema:"Inclusive after-period date YYYY-MM-DD."`
	AfterTo    string `json:"after_to" jsonschema:"Inclusive after-period date YYYY-MM-DD."`
}

type evalLabMCPRegressionInput struct {
	evalLabMCPDateRangeInput
	Limit            int    `json:"limit,omitempty"`
	DatasetVersionID string `json:"dataset_version_id,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
}

type evalLabMCPRegressionAuditInput struct {
	evalLabMCPRegressionInput
	IncludeCaseAudit bool `json:"include_case_audit,omitempty" jsonschema:"Include aggregate prior-day and approved fixed-baseline case audit for up to 10 runs."`
}

type evalLabMCPFilterInput struct {
	evalLabMCPListInput
	evalLabMCPDateRangeInput
	AlertType string `json:"alert_type,omitempty"`
	Severity  string `json:"severity,omitempty"`
	Status    string `json:"status,omitempty"`
	Model     string `json:"model,omitempty"`
}

type evalLabMCPCompareInput struct {
	OldRunID          string `json:"old_run_id" jsonschema:"ID of the older run."`
	NewRunID          string `json:"new_run_id" jsonschema:"ID of the newer run."`
	IncludeCaseScores *bool  `json:"include_case_scores,omitempty" jsonschema:"Include saved per-case aggregate and criterion score/confidence for common valid cases (default true). Set false to omit details. Provider raw responses are not saved or returned."`
	CaseLimit         int    `json:"case_limit,omitempty" jsonschema:"Maximum case score details to return. Defaults to 50 and is capped at 50."`
	CaseOffset        int    `json:"case_offset,omitempty" jsonschema:"Zero-based case score offset for pagination."`
}

type evalLabMCPListResult struct {
	Items     []evaluationlab.Document `json:"items"`
	Truncated bool                     `json:"truncated,omitempty"`
}

type evalLabMCPCompareResult struct {
	Comparison evaluationlab.Document `json:"comparison"`
}

type evalLabMCPJevShadowResult struct {
	AsOf           time.Time                        `json:"as_of"`
	Timezone       string                           `json:"timezone"`
	Status         string                           `json:"status"`
	Campaign       *evalLabMCPJevShadowCampaign     `json:"campaign"`
	ReferenceModel string                           `json:"reference_model"`
	CandidateModel string                           `json:"candidate_model"`
	Days           []repository.JevShadowDay        `json:"days"`
	Totals         repository.JevShadowTotals       `json:"totals"`
	Reversals      map[string]int                   `json:"reversals"`
	ReversalRate   *float64                         `json:"reversal_rate"`
	Criteria       []repository.JevShadowCriterion  `json:"criteria"`
	ErrorCounts    []repository.JevShadowErrorCount `json:"error_counts"`
}

type evalLabMCPJevShadowCampaign struct {
	ID             string     `json:"id"`
	ReferenceRunID string     `json:"reference_run_id"`
	CandidateRunID string     `json:"candidate_run_id"`
	StartAt        time.Time  `json:"start_at"`
	EndAt          time.Time  `json:"end_at"`
	StoppedAt      *time.Time `json:"stopped_at"`
}

func safeJevShadowReport(report *repository.JevShadowReport, asOf time.Time) evalLabMCPJevShadowResult {
	reversals := map[string]int{
		"both_pass":      report.Reversals["both_pass"],
		"reference_only": report.Reversals["reference_only"],
		"candidate_only": report.Reversals["candidate_only"],
		"both_review":    report.Reversals["both_review"],
	}
	var rate *float64
	if report.Totals.Pairs > 0 {
		value := float64(reversals["reference_only"]+reversals["candidate_only"]) / float64(report.Totals.Pairs)
		rate = &value
	}
	criteria := make([]repository.JevShadowCriterion, 0, len(report.Criteria))
	allowed := map[string]map[string]struct{}{
		"facts": {
			"source_support": {}, "contradiction_free": {}, "coverage": {}, "inference_control": {}, "specificity": {},
		},
		"faithfulness": {
			"facts_support": {}, "contradiction_free": {}, "coverage": {}, "inference_control": {}, "entity_numeric_accuracy": {},
		},
	}
	for _, criterion := range report.Criteria {
		if names, ok := allowed[criterion.Kind]; ok {
			if _, ok := names[criterion.Name]; ok {
				criteria = append(criteria, criterion)
			}
		}
	}
	var campaign *evalLabMCPJevShadowCampaign
	if report.Campaign != nil {
		campaign = &evalLabMCPJevShadowCampaign{ID: report.Campaign.ID, ReferenceRunID: report.Campaign.ReferenceRunID, CandidateRunID: report.Campaign.CandidateRunID, StartAt: report.Campaign.StartAt, EndAt: report.Campaign.EndAt, StoppedAt: report.Campaign.StoppedAt}
	}
	errorCounts := make([]repository.JevShadowErrorCount, 0, len(report.ErrorCounts))
	for _, entry := range report.ErrorCounts {
		if (entry.Kind == "facts" || entry.Kind == "faithfulness") && entry.Count > 0 {
			entry.Code = repository.SafeJevShadowErrorCode(entry.Code, "")
			errorCounts = append(errorCounts, entry)
		}
	}
	return evalLabMCPJevShadowResult{
		AsOf: asOf.UTC(), Timezone: "Asia/Tokyo", Status: report.Status,
		Campaign: campaign, ReferenceModel: report.ReferenceModel, CandidateModel: report.CandidateModel,
		Days: report.Days, Totals: report.Totals, Reversals: reversals, ReversalRate: rate, Criteria: criteria, ErrorCounts: errorCounts,
	}
}

type evalLabMCPDatasetResult struct {
	Datasets []evaluationlab.Document `json:"datasets"`
	Versions []evaluationlab.Document `json:"versions,omitempty"`
}
type evalLabMCPProductionResult struct {
	Source        string                             `json:"source"`
	Timezone      string                             `json:"timezone"`
	Signals       []repository.ProductionDailySignal `json:"signals"`
	GoldenRuns    []evaluationlab.Document           `json:"golden_runs,omitempty"`
	Escalations   []evaluationlab.Document           `json:"escalation_metrics,omitempty"`
	ProxyWorkload []repository.ProductionWorkloadDay `json:"proxy_workload,omitempty"`
}
type evalLabMCPRegressionResult struct {
	Baselines          []evaluationlab.Document `json:"baselines"`
	Runs               []evaluationlab.Document `json:"runs"`
	ComparisonGroup    string                   `json:"comparison_group"`
	CaseAuditLimit     int                      `json:"case_audit_limit,omitempty"`
	CaseAuditTruncated bool                     `json:"case_audit_truncated,omitempty"`
}
type evalLabMCPChangePointResult struct {
	Golden     []evaluationlab.Document           `json:"golden"`
	Production []repository.ProductionChangePoint `json:"production"`
}

func registerEvaluationLabMCPTools(server *mcp.Server, deps EvalLabMCPDependencies) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	if deps.JevShadow != nil {
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_jev_upgrade_shadow", Description: "Read the latest Jev 1.14/1.16 production shadow campaign status, seven-day daily counts, verdict reversals, and aggregate criterion score/confidence distributions. Daily missing counts refer to reserved samples still pending, running, or canceled; they do not indicate unreserved hourly slots. A day with no reservations is not evidence of successful execution. The scheduler caps reservations at 48 per day. No human truth labels are available, so agreement/reversal is not accuracy. This tool does not start or stop a campaign.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, evalLabMCPJevShadowResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, evalLabMCPJevShadowResult{}, err
			}
			asOf := time.Now().UTC()
			report, err := deps.JevShadow.Report(ctx, userID, asOf)
			if err != nil {
				return nil, evalLabMCPJevShadowResult{}, errors.New("Jev shadow report unavailable")
			}
			if report == nil {
				return nil, evalLabMCPJevShadowResult{}, errors.New("Jev shadow report unavailable")
			}
			return nil, safeJevShadowReport(report, asOf), nil
		})
	}
	mcp.AddTool(server, &mcp.Tool{Name: "get_eval_golden_series", Description: "Read Golden baseline series status and approval state. This tool cannot approve or restore a series.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPListInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		limit := evalLabLimit(input.Limit)
		var items []evaluationlab.Document
		if reader, ok := deps.Store.(evalLabMCPLimitedGoldenSeriesReader); ok {
			items, err = reader.GoldenSeriesLimited(ctx, userID, limit+1)
		} else {
			items, err = deps.Store.GoldenSeries(ctx, userID)
		}
		return nil, limitedEvalLabMCPList(sanitizeEvalLabDocuments(items), limit), err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "get_eval_rolling_versions", Description: "Read rolling dataset version sampling metadata. This tool cannot create or publish rolling datasets.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDatasetInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		items, err := deps.Store.RollingVersions(ctx, userID, input.DatasetID)
		projected := make([]evaluationlab.Document, 0, len(items))
		for _, item := range items {
			projected = append(projected, evaluationlab.Document{"dataset_version_id": item["dataset_version_id"], "period_start": item["period_start"], "period_end": item["period_end"], "seed": item["seed"], "population_count": item["population_count"], "target_count": item["target_count"], "strata": item["strata"]})
		}
		return nil, evalLabMCPListResult{Items: sanitizeEvalLabDocuments(projected)}, err
	})
	if transitions, ok := deps.Production.(EvalLabMCPTransitionReader); ok {
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_baseline_transitions", Description: "Read production baseline transition and degraded-series status by exact comparison series. candidate_required indicates eligible data with no candidate; pending_review requires an actual pending candidate. Up to 250 rows; truncated results require narrower date windows.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDateRangeInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			from, until, err := evalLabDateRange(input)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			var rows []repository.EvaluationBaselineTransition
			var truncated bool
			if reader, ok := transitions.(interface {
				ListProductionTransitionsWithTruncation(context.Context, string, time.Time, time.Time) ([]repository.EvaluationBaselineTransition, bool, error)
			}); ok {
				rows, truncated, err = reader.ListProductionTransitionsWithTruncation(ctx, userID, from, until)
			} else {
				rows, err = transitions.ListProductionTransitions(ctx, userID, from, until)
			}
			items := make([]evaluationlab.Document, 0, len(rows))
			for _, row := range rows {
				items = append(items, evaluationlab.Document{"scope": row.Scope, "evaluation_type": row.EvaluationType, "provider": row.Provider, "model_id": row.ModelID, "comparison_fingerprint": row.Fingerprint, "state": row.State, "baseline_id": row.BaselineID, "pending_baseline_id": row.PendingID, "predecessor_baseline_id": row.PredecessorID, "latest_day": row.LatestDay, "eligible_days": row.EligibleDays, "latest_samples": row.LatestSamples, "degraded_reasons": row.DegradedReasons,
					"latest_requested_date": row.LatestRequestedDate, "latest_due_date": row.LatestDueDate,
					"latest_observed_date": row.LatestObservedDate, "next_expected_at": row.NextExpectedAt,
					"observation_status": row.ObservationStatus, "requested_date_status": row.RequestedDateStatus, "current_series": row.CurrentSeries,
					"approved_baseline": row.ApprovedBaseline, "baseline_status": row.BaselineStatus,
					"comparison_status": row.ComparisonStatus, "degradation_kind": row.DegradationKind, "retired_baseline_id": row.RetiredBaselineID})
			}
			return nil, evalLabMCPListResult{Items: items, Truncated: truncated}, err
		})
	}
	if backtests, ok := deps.Production.(EvalLabMCPBacktestReader); ok {
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_backtests", Description: "Read stored historical replay summaries. Up to 30 reports; truncated results require a narrower date range. This tool does not execute or create replays.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDateRangeInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			from, until, err := evalLabDateRange(input)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			var rows []repository.EvaluationBacktestSummary
			var truncated bool
			if reader, ok := backtests.(interface {
				ListBacktestsWithTruncation(context.Context, string, time.Time, time.Time) ([]repository.EvaluationBacktestSummary, bool, error)
			}); ok {
				rows, truncated, err = reader.ListBacktestsWithTruncation(ctx, userID, from, until)
			} else {
				rows, err = backtests.ListBacktests(ctx, userID, from, until)
			}
			items := make([]evaluationlab.Document, 0, len(rows))
			for _, row := range rows {
				items = append(items, evaluationlab.Document{"baseline_start": row.BaselineStart, "baseline_end": row.BaselineEnd, "period_start": row.PeriodStart, "period_end": row.PeriodEnd, "as_of": row.AsOf, "incident_at": row.IncidentAt, "timezone": row.Timezone, "cutoff_hour": row.CutoffHour, "rule_version": row.RuleVersion, "minimum_daily_count": row.Minimum, "rules": row.Rules, "source": row.Source, "recorded_days": row.RecordedDays, "reconstructed_days": row.ReconstructedDays, "no_observation_days": row.NoObservationDays, "metrics": row.Metrics, "limitations": row.Limitations, "schema_version": row.SchemaVersion, "study_id": row.StudyID, "snapshot_hash": row.SnapshotHash, "git_commit": row.GitCommit, "rolling_algorithm": row.RollingAlgorithm, "rolling_config": row.RollingConfig, "golden_observations": row.GoldenObservations, "quiet_windows": row.QuietWindows, "incident_end": row.IncidentEnd, "detector_comparisons": row.DetectorComparisons})
			}
			return nil, evalLabMCPListResult{Items: items, Truncated: truncated}, err
		})
	}
	if analytics, ok := deps.Production.(EvalLabMCPArticleAnalyticsReader); ok {
		type articleCostAlertsResult struct {
			Items []repository.ArticleTaskCostAlert `json:"items"`
		}
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_article_task_cost_alerts", Description: "Read evaluated article-cohort unit cost and workload alert history.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDateRangeInput) (*mcp.CallToolResult, articleCostAlertsResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, articleCostAlertsResult{}, err
			}
			from, until, err := evalLabDateRange(input)
			if err != nil {
				return nil, articleCostAlertsResult{}, err
			}
			rows, err := analytics.ListArticleTaskCostAlerts(ctx, userID, from, until)
			return nil, articleCostAlertsResult{Items: rows}, err
		})
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_production_pairs", Description: "Read overall, series and unassigned production evaluator pairs in JST, with metric definition and publication cutoff. v3.1 coverage is valid planned pairs divided by all planned pairs, including unassigned; use summed overall numerators and denominators for multi-day coverage. Missing both is included in missing A and missing B, and unassigned can overlap with missing. Archived v3 coverage is labeled legacy. Up to 5000 rows; when truncated, narrow the date range before aggregating.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPPairInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			from, until, err := evalLabDateRange(input.evalLabMCPDateRangeInput)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			version, cutoff, err := evalPairViewParameters(input.MetricDefinitionVersion, input.AsOf)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			var rows []repository.ProductionEvaluatorPairDay
			var truncated bool
			if reader, ok := analytics.(interface {
				ListProductionPairsAsOfWithTruncation(context.Context, string, time.Time, time.Time, string, *time.Time) ([]repository.ProductionEvaluatorPairDay, bool, error)
			}); ok {
				rows, truncated, err = reader.ListProductionPairsAsOfWithTruncation(ctx, userID, from, until, version, cutoff)
			} else {
				rows, err = analytics.ListProductionPairsAsOf(ctx, userID, from, until, version, cutoff)
			}
			items := make([]evaluationlab.Document, 0, len(rows))
			for _, row := range rows {
				item := evaluationlab.Document{"local_date": row.LocalDate, "scope": row.Scope, "evaluation_type": row.EvaluationType, "series_key": row.SeriesKey, "a_provider": row.AProvider, "b_provider": row.BProvider, "a_model": row.AModel, "b_model": row.BModel, "a_fingerprint": row.AFingerprint, "b_fingerprint": row.BFingerprint, "attempts": row.Attempts, "planned_pairs": row.PlannedPairs, "valid_pairs": row.ValidPairs, "both_pass": row.BothPass, "a_only_pass": row.AOnlyPass, "b_only_pass": row.BOnlyPass, "both_review": row.BothReview, "missing_a": row.MissingA, "missing_b": row.MissingB, "unverified_material": row.UnverifiedMaterial, "unverified_attempts": row.UnverifiedAttempts, "planned_rate": row.PlannedRate, "pair_coverage": row.PairCoverage, "disagreement_rate": row.DisagreementRate, "a_pass_rate": row.APassRate, "b_pass_rate": row.BPassRate, "comparison_status": row.ComparisonStatus, "selection_basis": row.SelectionBasis, "as_of": row.AsOf, "revision": row.Revision, "metric_definition_version": row.MetricDefinitionVersion, "aggregation_level": row.AggregationLevel}
				item["pair_coverage_definition"] = row.PairCoverageDefinition
				if row.MetricDefinitionVersion == "v3.1" {
					item["unassigned_planned_pairs"] = row.UnassignedPlannedPairs
					item["unverified_configuration"] = row.UnverifiedConfiguration
					item["missing_both"] = row.MissingBoth
					item["missing_either"] = row.MissingEither
					item["unplanned_valid_pairs"] = row.UnplannedValidPairs
					item["unknown_plan_valid_pairs"] = row.UnknownPlanValidPairs
				} else {
					item["legacy_comparison_status"] = row.LegacyComparisonStatus
				}
				items = append(items, item)
			}
			return nil, evalLabMCPListResult{Items: items, Truncated: truncated}, err
		})
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_article_task_costs", Description: "Read JST article-creation cohort costs, detailed-review log counts, and time from article creation to saved summary.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDateRangeInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			from, until, err := evalLabDateRange(input)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			rows, err := analytics.ListArticleTaskCosts(ctx, userID, from, until)
			items := make([]evaluationlab.Document, 0, len(rows))
			for _, row := range rows {
				items = append(items, evaluationlab.Document{
					"local_date": row.LocalDate, "purpose": row.Purpose, "articles": row.Articles,
					"reached_articles": row.ReachedArticles, "reached_rate": row.ReachedRate,
					"calls": row.Calls, "call_count_is_proxy": row.CallCountIsProxy, "retries": row.Retries,
					"input_tokens": row.InputTokens, "output_tokens": row.OutputTokens,
					"known_cost_usd": row.KnownCostUSD, "priced_calls": row.PricedCalls,
					"unpriced_calls": row.UnpricedCalls, "price_coverage": row.PriceCoverage,
					"cost_per_article_usd": row.CostPerArticleUSD, "cost_per_reached_article_usd": row.CostPerReachedUSD,
					"input_tokens_per_article": row.InputTokensPerItem, "output_tokens_per_article": row.OutputTokensPerItem,
					"input_tokens_per_reached_article": row.InputTokensPerReached, "output_tokens_per_reached_article": row.OutputTokensPerReached,
					"calls_per_article": row.CallsPerItem, "retries_per_article": row.RetriesPerItem,
					"detailed_review_logs": row.DetailedReviewLogs, "detailed_review_logs_per_100_articles": row.DetailedReviewLogsPer100,
					"runtime_p50_ms": row.RuntimeP50MS, "runtime_p95_ms": row.RuntimeP95MS,
					"article_completion_observed_articles": row.ArticleCompletionObservedArticles,
					"article_completion_coverage":          row.ArticleCompletionCoverage, "article_completion_source": row.ArticleCompletionSource,
					"article_completion_p50_ms": row.ArticleCompletionP50MS, "article_completion_p95_ms": row.ArticleCompletionP95MS,
					"metric_eligibility": row.MetricEligibility, "mature": row.Mature, "as_of": row.AsOf,
					"scope": row.Scope, "cost_basis": row.CostBasis, "pricing_sources": row.PricingSources, "pricing_source_costs_usd": row.PricingSourceCostsUSD, "model_mix_calls": row.ModelMixCalls,
					"recorded_pricing_basis": row.RecordedPricingBasis, "pricing_definition_version": row.PricingDefinitionVersion, "pricing_changes": row.PricingChanges, "prior_day_pricing_changes": row.PriorDayPricingChanges,
					"cost_monitoring_state": row.CostMonitoringState, "cost_monitoring_reason": row.CostMonitoringReason, "regime_eligible_days": row.RegimeEligibleDays, "regime_window_start": row.RegimeWindowStart, "regime_window_end": row.RegimeWindowEnd,
					"baseline_state": row.BaselineState, "baseline_id": row.BaselineID, "baseline_cost_per_article_usd": row.BaselineCostPerArticleUSD, "cost_delta_pct": row.CostDeltaPct, "reference_cost_delta_pct": row.ReferenceCostDeltaPct, "cost_eligibility": row.CostEligibility, "cost_eligibility_reason": row.CostEligibilityReason,
					"token_coverage": row.TokenCoverage, "runtime_coverage": row.RuntimeCoverage, "completion_rate": row.CompletionRate,
				})
			}
			return nil, evalLabMCPListResult{Items: items}, err
		})
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_article_task_cost_baselines", Description: "Read task cost baseline candidates and review state. This tool cannot create, approve, or reject a baseline.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPListInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			rows, err := analytics.ListArticleTaskCostBaselines(ctx, userID)
			items := make([]evaluationlab.Document, 0, len(rows))
			for _, row := range rows {
				items = append(items, evaluationlab.Document{"id": row.ID, "purpose": row.Purpose, "period_start": row.PeriodStart, "period_end": row.PeriodEnd, "eligible_day_count": row.EligibleDayCount, "baseline_cost_per_article_usd": row.BaselineCostPerArticleUSD, "baseline_metrics": row.BaselineMetrics, "pricing_definition_version": row.PricingDefinitionVersion, "pricing_signature": row.PricingSignature, "status": row.Status, "created_at": row.CreatedAt, "reviewed_at": row.ReviewedAt, "review_reason": row.ReviewReason})
			}
			return nil, limitedEvalLabMCPList(items, evalLabLimit(input.Limit)), err
		})
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_input_composition", Description: "Compare production input composition across two non-overlapping JST periods. Returns aggregate strata only.", Annotations: readOnly}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPCompositionInput) (*mcp.CallToolResult, repository.InputCompositionComparison, error) {
			userID, err := requireEvalLabMCPAdmin(ctx)
			if err != nil {
				return nil, repository.InputCompositionComparison{}, err
			}
			beforeFrom, beforeTo, err := evalMCPRange(input.BeforeFrom, input.BeforeTo)
			if err != nil {
				return nil, repository.InputCompositionComparison{}, err
			}
			afterFrom, afterTo, err := evalMCPRange(input.AfterFrom, input.AfterTo)
			if err != nil {
				return nil, repository.InputCompositionComparison{}, err
			}
			if !beforeTo.Before(afterFrom) && !afterTo.Before(beforeFrom) {
				return nil, repository.InputCompositionComparison{}, errors.New("comparison periods must not overlap")
			}
			result, err := analytics.CompareInputComposition(ctx, userID, beforeFrom, beforeTo, afterFrom, afterTo)
			return nil, result, err
		})
	}
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_datasets", Description: "Read Evaluation Lab datasets and versions. A dataset ID returns its version list.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDatasetInput) (*mcp.CallToolResult, evalLabMCPDatasetResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPDatasetResult{}, err
		}
		datasets, err := deps.Store.Datasets(ctx, userID)
		if err != nil {
			return nil, evalLabMCPDatasetResult{}, err
		}
		result := evalLabMCPDatasetResult{Datasets: sanitizeEvalLabDocuments(datasets)}
		if input.DatasetID != "" {
			versions, err := deps.Store.Versions(ctx, userID, input.DatasetID)
			if err != nil {
				return nil, evalLabMCPDatasetResult{}, err
			}
			result.Versions = sanitizeEvalLabDocuments(versions)
		}
		return nil, result, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_run_history", Description: "Read Evaluation Lab run history and aggregate coverage, metrics, and cost for a model, dataset version, and date range.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPHistoryInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		filter, err := evalLabRunFilter(input.evalLabMCPDateRangeInput, input.Limit, input.DatasetVersionID, input.Provider, input.Model)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		limit := filter.Limit
		filter.Limit++
		filter.Mode, filter.Status, filter.ComparisonFingerprint = input.RunMode, input.Status, input.ComparisonFingerprint
		items, err := deps.Store.Runs(ctx, userID, filter)
		return nil, limitedEvalLabMCPList(projectEvalLabMCPRuns(items), limit), err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_regression_metrics", Description: "Read Golden Evaluation Lab runs and their baseline comparison metrics for a date range and comparison group. Optional case-level audit compares the exact previous day and run-bound approved baseline.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPRegressionAuditInput) (*mcp.CallToolResult, evalLabMCPRegressionResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		filter, err := evalLabRunFilter(input.evalLabMCPDateRangeInput, input.Limit, input.DatasetVersionID, input.Provider, input.Model)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		auditLimit := 0
		if input.IncludeCaseAudit {
			auditLimit = 10
			filter.Limit = min(filter.Limit, auditLimit) + 1
		}
		runs, err := deps.Store.Runs(ctx, userID, filter)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		truncated := input.IncludeCaseAudit && len(runs) >= filter.Limit
		if truncated {
			runs = runs[:filter.Limit-1]
		}
		fingerprints := make(map[string]bool)
		var baselineIDs []string
		for _, run := range runs {
			if value := evalLabDocumentString(run, "comparison_fingerprint"); value != "" {
				fingerprints[value] = true
			}
			if id := evalLabDocumentString(run, "baseline_id"); id != "" {
				baselineIDs = append(baselineIDs, id)
			}
		}
		var baselines []evaluationlab.Document
		if reader, ok := deps.Store.(evalLabMCPRunBaselinesReader); ok {
			baselines, err = reader.BaselinesForRuns(ctx, userID, slices.Collect(maps.Keys(fingerprints)), baselineIDs)
		} else {
			baselines, err = deps.Store.Baselines(ctx, userID)
		}
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		applicable := make([]evaluationlab.Document, 0)
		for _, baseline := range baselines {
			if key, ok := baseline["comparison_fingerprint"].(string); ok && fingerprints[key] {
				applicable = append(applicable, baseline)
			}
		}
		runs = projectEvalLabMCPRuns(runs)
		for _, run := range runs {
			run["comparison_status"] = evalLabMCPRegressionStatus(run, baselines)
			if input.IncludeCaseAudit {
				reader, ok := deps.Store.(evalLabMCPGoldenCaseAuditReader)
				if !ok {
					run["golden_case_audit"] = evaluationlab.Document{"status": "unavailable"}
					continue
				}
				evidence, err := reader.GoldenRunCaseAudit(ctx, userID, evalLabDocumentString(run, "id"))
				if err != nil {
					return nil, evalLabMCPRegressionResult{}, err
				}
				run["golden_case_audit"] = sanitizeEvalLabDocument(evidence)
			}
		}
		return nil, evalLabMCPRegressionResult{Baselines: sanitizeEvalLabDocuments(applicable), Runs: runs, ComparisonGroup: strings.Join([]string{input.DatasetVersionID, input.Provider, input.Model}, ":"), CaseAuditLimit: auditLimit, CaseAuditTruncated: truncated}, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_drift_alerts", Description: "Read recent Evaluation Lab drift alerts. Results include aggregate evidence, severity, and alert state.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPFilterInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		from, until, err := evalLabDateRange(input.evalLabMCPDateRangeInput)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		combined, truncated, err := evalLabGoldenMCPAlerts(ctx, deps.Store, userID, input, from, until)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		if deps.Production != nil {
			points, err := deps.Production.ListChangePointsByDetectionDate(ctx, userID, from, until)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			production := productionChangePointAlerts(points)
			combined = append(combined, filterEvalLabAlerts(production, input, from, until)...)
			truncated = truncated || len(points) >= evalLabProductionChangePointReadCap
		}
		return nil, limitedEvalLabMCPAlerts(combined, input.Limit, truncated), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_leading_signals", Description: "Read daily production evaluator PASS rates, criterion distributions, and detailed-review routing metrics in JST. Golden run data is available through regression and run-history tools.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPRegressionInput) (*mcp.CallToolResult, evalLabMCPProductionResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPProductionResult{}, err
		}
		if deps.Production == nil {
			return nil, evalLabMCPProductionResult{}, errors.New("production leading signals are unavailable")
		}
		from, until, err := evalLabDateRange(input.evalLabMCPDateRangeInput)
		if err != nil {
			return nil, evalLabMCPProductionResult{}, err
		}
		signals, err := deps.Production.ListSignals(ctx, userID, from, until)
		if err != nil {
			return nil, evalLabMCPProductionResult{}, err
		}
		filter := evaluationlab.RunFilter{DatasetVersionID: input.DatasetVersionID, Provider: input.Provider, Model: input.Model,
			From: from.Format(time.DateOnly), To: until.Format(time.DateOnly), Limit: evalLabLimit(input.Limit)}
		goldenRuns, err := deps.Store.Runs(ctx, userID, filter)
		return nil, evalLabMCPProductionResult{Source: "production_and_golden", Timezone: "Asia/Tokyo", Signals: signals, GoldenRuns: sanitizeEvalLabDocuments(goldenRuns)}, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_escalation_metrics", Description: "Read actual production routing rates and historical proxy workload measured in detailed-review logs per 100 summarized articles.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPDateRangeInput) (*mcp.CallToolResult, evalLabMCPProductionResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPProductionResult{}, err
		}
		if deps.Production == nil {
			return nil, evalLabMCPProductionResult{}, errors.New("production routing metrics are unavailable")
		}
		from, until, err := evalLabDateRange(input)
		if err != nil {
			return nil, evalLabMCPProductionResult{}, err
		}
		signals, err := deps.Production.ListSignals(ctx, userID, from, until)
		if err != nil {
			return nil, evalLabMCPProductionResult{}, err
		}
		workload, err := deps.Production.ListEscalationWorkload(ctx, userID, from, until)
		return nil, evalLabMCPProductionResult{Source: "production", Timezone: "Asia/Tokyo", Signals: signals,
			Escalations: evalLabEscalationMetrics(signals), ProxyWorkload: workload}, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_change_points", Description: "Read detected Evaluation Lab change points with suspected start date, detection date, direction, and evidence.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPFilterInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		from, until, err := evalLabDateRange(input.evalLabMCPDateRangeInput)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		goldenInput := input
		goldenInput.AlertType = "pass_rate_change_point"
		combined, truncated, err := evalLabGoldenMCPAlerts(ctx, deps.Store, userID, goldenInput, from, until)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		if deps.Production != nil {
			points, err := deps.Production.ListChangePoints(ctx, userID, from, until)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			// Production change points retain their suspected-start date window.
			for _, item := range productionChangePointAlerts(points) {
				if matchesEvalLabAlertFields(item, input) {
					combined = append(combined, item)
				}
			}
			truncated = truncated || len(points) >= evalLabProductionChangePointReadCap
		}
		return nil, limitedEvalLabMCPAlerts(combined, input.Limit, truncated), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_criterion_distributions", Description: "Read Golden and production criterion distributions, tail metrics, thresholds and comparison evidence.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPRegressionInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		filter, err := evalLabRunFilter(input.evalLabMCPDateRangeInput, input.Limit, input.DatasetVersionID, input.Provider, input.Model)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		runs, err := deps.Store.Runs(ctx, userID, filter)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		items := sanitizeEvalLabDocuments(runs)
		for _, run := range items {
			run["signal_source"] = "golden"
			if metrics, ok := run["aggregate_metrics"].(map[string]any); ok {
				run["criterion_distribution"] = metrics["criterion_distribution"]
				run["baseline_comparison"] = metrics["baseline_comparison"]
			}
		}
		if deps.Production != nil && filter.DatasetVersionID == "" {
			from, until, _ := evalLabDateRange(input.evalLabMCPDateRangeInput)
			signals, err := deps.Production.ListSignals(ctx, userID, from, until)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			added := 0
			for i := len(signals) - 1; i >= 0 && added < filter.Limit; i-- {
				signal := signals[i]
				if len(signal.CriterionDistribution) == 0 || filter.Provider != "" && filter.Provider != signal.Provider || filter.Model != "" && filter.Model != signal.ModelID {
					continue
				}
				items = append(items, evaluationlab.Document{"signal_source": signal.SignalSource, "local_date": signal.LocalDate.Format(time.DateOnly),
					"evaluation_type": signal.EvaluationType, "provider": signal.Provider, "model_id": signal.ModelID,
					"comparison_fingerprint": signal.ComparisonFingerprint, "criterion_distribution": signal.CriterionDistribution,
					"baseline_id": signal.BaselineID, "comparison_status": signal.ComparisonStatus, "revision": signal.Revision, "as_of": signal.AggregationCutoff})
				added++
			}
		}
		return nil, evalLabMCPListResult{Items: items}, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "compare_eval_runs", Description: "Compare two Evaluation Lab runs by their run IDs, including common-case transitions, quality and cost deltas, and up to 50 saved per-case scores and confidence. Set include_case_scores=false for aggregate comparison only. Provider raw responses are not saved or returned.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPCompareInput) (*mcp.CallToolResult, evalLabMCPCompareResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPCompareResult{}, err
		}
		if strings.TrimSpace(input.OldRunID) == "" || strings.TrimSpace(input.NewRunID) == "" || input.OldRunID == input.NewRunID {
			return nil, evalLabMCPCompareResult{}, errors.New("old_run_id and new_run_id must identify different runs")
		}
		comparison, err := deps.Store.Compare(ctx, userID, input.OldRunID, input.NewRunID)
		if err != nil {
			return nil, evalLabMCPCompareResult{}, err
		}
		reader, supportsCaseScores := deps.Store.(evalLabMCPCaseScoreReader)
		includeCaseScores := supportsCaseScores
		if input.IncludeCaseScores != nil {
			includeCaseScores = *input.IncludeCaseScores
		}
		availability := evaluationlab.Document{
			"supported":                    supportsCaseScores,
			"input_parameter":              "include_case_scores",
			"included":                     includeCaseScores,
			"provider_raw_response_status": "not_saved_not_available",
		}
		comparison["case_score_availability"] = availability
		if includeCaseScores {
			if !supportsCaseScores {
				return nil, evalLabMCPCompareResult{}, errors.New("case score comparison is unavailable")
			}
			limit := input.CaseLimit
			if limit <= 0 {
				limit = evaluationlab.MaxCaseScoreLimit
			}
			if limit > evaluationlab.MaxCaseScoreLimit {
				limit = evaluationlab.MaxCaseScoreLimit
			}
			offset := input.CaseOffset
			if offset < 0 {
				offset = 0
			}
			caseScores, scoreErr := reader.CompareCaseScores(ctx, userID, input.OldRunID, input.NewRunID, limit, offset)
			if scoreErr != nil {
				if input.IncludeCaseScores != nil {
					return nil, evalLabMCPCompareResult{}, scoreErr
				}
				availability["included"] = false
				availability["status"] = "source_unavailable"
			} else {
				comparison["case_scores"] = sanitizeEvalLabDocument(caseScores)
			}
		}
		return nil, evalLabMCPCompareResult{Comparison: sanitizeEvalLabDocument(comparison)}, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_upgrade_reviews", Description: "Read recent model-upgrade review summaries and calibration deltas.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPListInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		items, err := deps.Store.UpgradeReviews(ctx, userID, evalLabLimit(input.Limit))
		return nil, evalLabMCPListResult{Items: sanitizeEvalLabDocuments(items)}, err
	})
}

func requireEvalLabMCPAdmin(ctx context.Context) (string, error) {
	admin, _ := ctx.Value(evalLabAdminContextKey{}).(bool)
	userID, _ := ctx.Value(middleware.UserIDKey).(string)
	if !admin || strings.TrimSpace(userID) == "" {
		return "", errors.New("Evaluation Lab MCP tools require prompt administrator access")
	}
	return userID, nil
}

func evalLabLimit(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > 100 {
		return 100
	}
	return limit
}

func evalLabDateRange(input evalLabMCPDateRangeInput) (time.Time, time.Time, error) {
	location, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	to := strings.TrimSpace(input.To)
	from := strings.TrimSpace(input.From)
	if (from == "") != (to == "") {
		return time.Time{}, time.Time{}, errors.New("provide both from and to as YYYY-MM-DD")
	}
	if from == "" {
		end := time.Now().In(location).AddDate(0, 0, -1)
		to = end.Format(time.DateOnly)
		from = end.AddDate(0, 0, -29).Format(time.DateOnly)
	}
	start, err := time.ParseInLocation(time.DateOnly, from, location)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("from must use YYYY-MM-DD")
	}
	end, err := time.ParseInLocation(time.DateOnly, to, location)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("to must use YYYY-MM-DD")
	}
	today := time.Now().In(location).Format(time.DateOnly)
	if end.Before(start) || end.Sub(start) > 366*24*time.Hour || to > today {
		return time.Time{}, time.Time{}, errors.New("date range must be chronological, at most 366 days, and no later than today in Asia/Tokyo")
	}
	return start, end, nil
}

func evalMCPRange(from, to string) (time.Time, time.Time, error) {
	return evalMCPRangeAt(from, to, time.Now())
}

func evalMCPRangeAt(from, to string, now time.Time) (time.Time, time.Time, error) {
	start, err := time.ParseInLocation(time.DateOnly, from, evalJST)
	if err != nil {
		return time.Time{}, time.Time{}, errors.New("invalid from date; use YYYY-MM-DD")
	}
	end, err := time.ParseInLocation(time.DateOnly, to, evalJST)
	now = now.In(evalJST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, evalJST)
	if err != nil || start.After(end) || end.Sub(start) > 366*24*time.Hour || end.After(today) {
		return time.Time{}, time.Time{}, errors.New("invalid date range")
	}
	return start, end, nil
}

func evalLabRunFilter(dates evalLabMCPDateRangeInput, limit int, datasetVersion, provider, modelID string) (evaluationlab.RunFilter, error) {
	from, to, err := evalLabDateRange(dates)
	if err != nil {
		return evaluationlab.RunFilter{}, err
	}
	return evaluationlab.RunFilter{DatasetVersionID: strings.TrimSpace(datasetVersion), Provider: strings.TrimSpace(provider), Model: strings.TrimSpace(modelID),
		From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Limit: evalLabLimit(limit)}, nil
}

const evalLabProductionChangePointReadCap = 500 // The production change-point repository's query cap.

func projectEvalLabMCPRuns(items []evaluationlab.Document) []evaluationlab.Document {
	fields := [...]string{
		"id", "dataset_version_id", "target_version_id", "experiment_group_id", "run_mode", "replicate_index", "parent_run_id",
		"scheduled_for", "created_at", "started_at", "finished_at", "status", "rolling_version_id", "baseline_id",
		"planned_count", "valid_count", "pass_count", "review_count", "error_count", "skipped_count", "cost_usd", "coverage", "aggregate_metrics",
		"provider", "requested_model", "dataset_hash", "prompt_hash", "rubric_hash", "format_hash", "decision_rules_hash",
		"execution_config_hash", "semantic_input_hash", "request_hash", "comparison_fingerprint", "estimated_cost_usd", "cost_estimate_known",
		"estimated_input_tokens", "max_output_tokens", "hash_schema_version", "configuration_hash", "full_dataset", "case_set_hash", "criterion_threshold",
	}
	runs := make([]evaluationlab.Document, 0, len(items))
	for _, item := range items {
		run := make(evaluationlab.Document, len(fields))
		for _, field := range fields {
			if value, exists := item[field]; exists {
				run[field] = sanitizeEvalLabValue(value)
			}
		}
		runs = append(runs, run)
	}
	return runs
}

func evalLabMCPRegressionStatus(run evaluationlab.Document, baselines []evaluationlab.Document) string {
	fingerprint := evalLabDocumentString(run, "comparison_fingerprint")
	if fingerprint == "" {
		return "unknown"
	}
	if evalLabDocumentString(run, "status") == "partial" {
		return "partial"
	}
	baselineID := evalLabDocumentString(run, "baseline_id")
	if baselineID == "" {
		return "no_baseline_applied"
	}
	for _, baseline := range baselines {
		if evalLabDocumentString(baseline, "id") != baselineID {
			continue
		}
		if evalLabDocumentString(baseline, "comparison_fingerprint") != fingerprint {
			return "fingerprint_mismatch"
		}
		metrics, _ := run["aggregate_metrics"].(map[string]any)
		comparison, _ := metrics["baseline_comparison"].(map[string]any)
		status, _ := comparison["status"].(string)
		switch status {
		case "comparable", "insufficient_data":
			return status
		default:
			return "unknown"
		}
	}
	return "baseline_unavailable"
}

func evalLabGoldenMCPAlerts(ctx context.Context, store EvalLabMCPStore, user string, input evalLabMCPFilterInput, since, until time.Time) ([]evaluationlab.Document, bool, error) {
	if reader, ok := store.(evalLabMCPFilteredAlertsReader); ok {
		items, err := reader.FilteredAlerts(ctx, user, evaluationlab.AlertFilter{
			From: since.Format(time.DateOnly), To: until.Format(time.DateOnly),
			AlertType: input.AlertType, Severity: input.Severity, Status: input.Status,
			Model: input.Model, Limit: evalLabLimit(input.Limit) + 1,
		})
		return sanitizeEvalLabDocuments(items), false, err
	}
	const legacyReadCap = 200
	items, err := store.Alerts(ctx, user, legacyReadCap)
	return filterEvalLabAlerts(sanitizeEvalLabDocuments(items), input, since, until), len(items) >= legacyReadCap, err
}

func limitedEvalLabMCPList(items []evaluationlab.Document, limit int) evalLabMCPListResult {
	return evalLabMCPListResult{Items: items[:min(len(items), limit)], Truncated: len(items) > limit}
}

func limitedEvalLabMCPAlerts(items []evaluationlab.Document, limit int, sourceTruncated bool) evalLabMCPListResult {
	slices.SortFunc(items, func(a, b evaluationlab.Document) int {
		if order := evalLabAlertTime(b).Compare(evalLabAlertTime(a)); order != 0 {
			return order
		}
		if order := cmp.Compare(evalLabDocumentString(a, "signal_source"), evalLabDocumentString(b, "signal_source")); order != 0 {
			return order
		}
		return cmp.Compare(evalLabDocumentString(a, "id"), evalLabDocumentString(b, "id"))
	})
	result := limitedEvalLabMCPList(items, evalLabLimit(limit))
	result.Truncated = result.Truncated || sourceTruncated
	return result
}

func filterEvalLabAlerts(items []evaluationlab.Document, input evalLabMCPFilterInput, since, until time.Time) []evaluationlab.Document {
	filtered := make([]evaluationlab.Document, 0, len(items))
	from, to := since.Format(time.DateOnly), until.Format(time.DateOnly)
	for _, item := range items {
		alertDate := evalLabDocumentLocalDate(item)
		if (alertDate == "" || alertDate >= from && alertDate <= to) && matchesEvalLabAlertFields(item, input) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func matchesEvalLabAlertFields(item evaluationlab.Document, input evalLabMCPFilterInput) bool {
	alertType := evalLabDocumentString(item, "alert_type")
	if alertType == "" {
		alertType = evalLabDocumentString(item, "reason_code")
	}
	return (input.AlertType == "" || alertType == input.AlertType) &&
		(input.Severity == "" || evalLabDocumentString(item, "severity") == input.Severity) &&
		(input.Status == "" || evalLabDocumentString(item, "status") == input.Status) &&
		(input.Model == "" || evalLabDocumentString(item, "model") == input.Model ||
			evalLabDocumentString(item, "model_id") == input.Model || evalLabDocumentString(item, "requested_model") == input.Model)
}

func evalLabDocumentLocalDate(item evaluationlab.Document) string {
	for _, field := range []string{"detection_date_jst", "local_date", "suspected_start_day"} {
		value := evalLabDocumentString(item, field)
		if value != "" {
			if len(value) >= len(time.DateOnly) {
				return value[:len(time.DateOnly)]
			}
		}
	}
	if at := evalLabAlertTime(item); !at.IsZero() {
		return at.In(evalJST).Format(time.DateOnly)
	}
	return ""
}

func evalLabAlertTime(item evaluationlab.Document) time.Time {
	for _, field := range []string{"last_detected_at", "detected_at"} {
		switch value := item[field].(type) {
		case time.Time:
			if !value.IsZero() {
				return value
			}
		case string:
			if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
				return parsed
			}
		}
	}
	return time.Time{}
}

func productionChangePointAlerts(points []repository.ProductionChangePoint) []evaluationlab.Document {
	alerts := make([]evaluationlab.Document, 0, len(points))
	location, _ := time.LoadLocation("Asia/Tokyo")
	for _, point := range points {
		level := "warning"
		if point.DeltaPP != nil && (*point.DeltaPP >= 20 || *point.DeltaPP <= -20) {
			level = "critical"
		}
		reason := evalLabAnyString(point.Evidence["reason_code"])
		if reason == "" {
			reason = point.MetricKey
		}
		alert := evaluationlab.Document{
			"id": point.ID, "signal_source": "production", "alert_type": reason,
			"reason_code": reason, "severity": level, "status": point.State,
			"metric_key": point.MetricKey, "provider": evalLabAnyString(point.Evidence["provider"]),
			"model_id": evalLabAnyString(point.Evidence["model_id"]), "direction": point.Direction,
			"confidence_status": point.ConfidenceStatus, "local_date": point.SuspectedStartDay.Format(time.DateOnly),
			"suspected_start_day": point.SuspectedStartDay.Format(time.DateOnly), "last_normal_day": point.LastNormalDay,
			"detection_date_jst": point.DetectedAt.In(location).Format(time.DateOnly), "detected_at": point.DetectedAt,
			"observed_value": point.PostRate, "baseline_value": point.PreRate,
			"delta_pp": point.DeltaPP, "sample_count": point.SampleCount, "evidence": point.Evidence,
		}
		if unit := evalLabAnyString(point.Evidence["metric_unit"]); unit == "logs_per_100_articles" {
			alert["metric_unit"] = unit
			alert["observed_value"] = point.Evidence["current_logs_per_100_articles"]
			alert["baseline_value"] = point.Evidence["baseline_logs_per_100_articles"]
			alert["delta_logs_per_100_articles"] = point.Evidence["delta_logs_per_100_articles"]
		}
		alerts = append(alerts, alert)
	}
	return alerts
}

func evalLabAnyString(value any) string {
	text, _ := value.(string)
	return text
}

func evalLabDocumentString(doc evaluationlab.Document, key string) string {
	value, _ := doc[key].(string)
	return value
}

func evalLabEscalationMetrics(signals []repository.ProductionDailySignal) []evaluationlab.Document {
	results := make([]evaluationlab.Document, 0, len(signals))
	for _, signal := range signals {
		results = append(results, evaluationlab.Document{
			"local_date": signal.LocalDate.Format(time.DateOnly), "evaluation_type": signal.EvaluationType,
			"provider": signal.Provider, "model_id": signal.ModelID, "comparison_fingerprint": signal.ComparisonFingerprint,
			"unique_routing_attempts": signal.UniqueRoutes, "review_requested_count": signal.ReviewRequested,
			"review_dispatched_count": signal.ReviewDispatched, "review_completed_count": signal.ReviewCompleted,
			"routing_error_count": signal.RoutingErrors, "routing_unknown_count": signal.RoutingUnknown,
			"request_rate":      nullableEvalLabRate(signal.ReviewRequested, signal.UniqueRoutes),
			"dispatch_rate":     nullableEvalLabRate(signal.ReviewDispatched, signal.ReviewRequested),
			"completion_rate":   nullableEvalLabRate(signal.ReviewCompleted, signal.ReviewDispatched),
			"followup_coverage": signal.FollowupCoverage,
		})
	}
	return results
}

func nullableEvalLabRate(numerator, denominator int) *float64 {
	if denominator <= 0 {
		return nil
	}
	rate := float64(numerator) / float64(denominator)
	return &rate
}

var evalLabMCPPrivateFields = map[string]struct{}{
	"user_id": {}, "snapshot": {}, "source_snapshot": {}, "facts_snapshot": {}, "candidate_snapshot": {},
	"expected_reason": {}, "request_snapshot_ref": {}, "raw_response_ref": {}, "raw_response": {},
}

func sanitizeEvalLabDocuments(items []evaluationlab.Document) []evaluationlab.Document {
	if items == nil {
		return []evaluationlab.Document{}
	}
	out := make([]evaluationlab.Document, 0, len(items))
	for _, item := range items {
		out = append(out, sanitizeEvalLabDocument(item))
	}
	return out
}

func sanitizeEvalLabDocument(item evaluationlab.Document) evaluationlab.Document {
	out := make(evaluationlab.Document, len(item))
	for key, value := range item {
		if _, private := evalLabMCPPrivateFields[strings.ToLower(key)]; private {
			continue
		}
		out[key] = sanitizeEvalLabValue(value)
	}
	return out
}

func sanitizeEvalLabValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if _, private := evalLabMCPPrivateFields[strings.ToLower(key)]; private {
				continue
			}
			out[key] = sanitizeEvalLabValue(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, child := range typed {
			out[index] = sanitizeEvalLabValue(child)
		}
		return out
	default:
		return value
	}
}
