package handler

import (
	"context"
	"errors"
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
	Versions(context.Context, string, string) ([]evaluationlab.Document, error)
	Runs(context.Context, string, evaluationlab.RunFilter) ([]evaluationlab.Document, error)
	Alerts(context.Context, string, int) ([]evaluationlab.Document, error)
	Baselines(context.Context, string) ([]evaluationlab.Document, error)
	Compare(context.Context, string, string, string) (evaluationlab.Document, error)
	UpgradeReviews(context.Context, string, int) ([]evaluationlab.Document, error)
}

type EvalLabMCPProductionReader interface {
	ListSignals(context.Context, string, time.Time, time.Time) ([]repository.ProductionDailySignal, error)
	ListChangePoints(context.Context, string, time.Time, time.Time) ([]repository.ProductionChangePoint, error)
	ListEscalationWorkload(context.Context, string, time.Time, time.Time) ([]repository.ProductionWorkloadDay, error)
}

type EvalLabMCPUserLookup interface {
	GetByID(context.Context, string) (*model.User, error)
}

type EvalLabMCPDependencies struct {
	Store      EvalLabMCPStore
	Production EvalLabMCPProductionReader
	Users      EvalLabMCPUserLookup
	Auth       *service.PromptAdminAuthService
}

type evalLabAdminContextKey struct{}

type evalLabMCPListInput struct {
	Limit int `json:"limit,omitempty" jsonschema:"Maximum rows to return. Defaults to 20 and is capped at 100."`
}

type evalLabMCPHistoryInput struct {
	evalLabMCPDateRangeInput
	Limit            int    `json:"limit,omitempty"`
	DatasetVersionID string `json:"dataset_version_id,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
}

type evalLabMCPDatasetInput struct {
	DatasetID string `json:"dataset_id,omitempty"`
}

type evalLabMCPDateRangeInput struct {
	From string `json:"from,omitempty" jsonschema:"Inclusive date YYYY-MM-DD. Defaults to 30 days ago."`
	To   string `json:"to,omitempty" jsonschema:"Inclusive date YYYY-MM-DD. Defaults to today in JST."`
}

type evalLabMCPRegressionInput struct {
	evalLabMCPDateRangeInput
	Limit            int    `json:"limit,omitempty"`
	DatasetVersionID string `json:"dataset_version_id,omitempty"`
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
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
	OldRunID string `json:"old_run_id" jsonschema:"ID of the older run."`
	NewRunID string `json:"new_run_id" jsonschema:"ID of the newer run."`
}

type evalLabMCPListResult struct {
	Items []evaluationlab.Document `json:"items"`
}

type evalLabMCPCompareResult struct {
	Comparison evaluationlab.Document `json:"comparison"`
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
	Baselines       []evaluationlab.Document `json:"baselines"`
	Runs            []evaluationlab.Document `json:"runs"`
	ComparisonGroup string                   `json:"comparison_group"`
}
type evalLabMCPChangePointResult struct {
	Golden     []evaluationlab.Document           `json:"golden"`
	Production []repository.ProductionChangePoint `json:"production"`
}

func registerEvaluationLabMCPTools(server *mcp.Server, deps EvalLabMCPDependencies) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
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
		items, err := deps.Store.Runs(ctx, userID, filter)
		return nil, evalLabMCPListResult{Items: sanitizeEvalLabDocuments(items)}, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_regression_metrics", Description: "Read Golden Evaluation Lab runs and their baseline comparison metrics for a date range and comparison group.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPRegressionInput) (*mcp.CallToolResult, evalLabMCPRegressionResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		filter, err := evalLabRunFilter(input.evalLabMCPDateRangeInput, input.Limit, input.DatasetVersionID, input.Provider, input.Model)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		runs, err := deps.Store.Runs(ctx, userID, filter)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		baselines, err := deps.Store.Baselines(ctx, userID)
		if err != nil {
			return nil, evalLabMCPRegressionResult{}, err
		}
		fingerprints := make(map[string]bool)
		for _, run := range runs {
			if value, ok := run["comparison_fingerprint"].(string); ok {
				fingerprints[value] = true
			}
		}
		applicable := make([]evaluationlab.Document, 0)
		for _, baseline := range baselines {
			if key, ok := baseline["comparison_fingerprint"].(string); ok && fingerprints[key] {
				applicable = append(applicable, baseline)
			}
		}
		return nil, evalLabMCPRegressionResult{Baselines: sanitizeEvalLabDocuments(applicable), Runs: sanitizeEvalLabDocuments(runs), ComparisonGroup: strings.Join([]string{input.DatasetVersionID, input.Provider, input.Model}, ":")}, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_drift_alerts", Description: "Read recent Evaluation Lab drift alerts. Results include aggregate evidence, severity, and alert state.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPFilterInput) (*mcp.CallToolResult, evalLabMCPListResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		items, err := deps.Store.Alerts(ctx, userID, evalLabLimit(input.Limit))
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		from, until, err := evalLabDateRange(input.evalLabMCPDateRangeInput)
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		golden := filterEvalLabAlerts(sanitizeEvalLabDocuments(items), input, from, until)
		combined := append([]evaluationlab.Document{}, golden...)
		if deps.Production != nil {
			points, err := deps.Production.ListChangePoints(ctx, userID, from, until)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
			production := productionChangePointAlerts(points)
			combined = append(combined, filterEvalLabAlerts(production, input, from, until)...)
		}
		return nil, evalLabMCPListResult{Items: combined}, nil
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
		Name: "get_eval_escalation_metrics", Description: "Read actual detailed-review request, dispatch, completion, and follow-up coverage rates from production routing records.", Annotations: readOnly,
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
		items, err := deps.Store.Alerts(ctx, userID, evalLabLimit(input.Limit))
		if err != nil {
			return nil, evalLabMCPListResult{}, err
		}
		input.AlertType = "pass_rate_change_point"
		golden := filterEvalLabAlerts(sanitizeEvalLabDocuments(items), input, from, until)
		var production []repository.ProductionChangePoint
		if deps.Production != nil {
			production, err = deps.Production.ListChangePoints(ctx, userID, from, until)
			if err != nil {
				return nil, evalLabMCPListResult{}, err
			}
		}
		combined := make([]evaluationlab.Document, 0, len(golden)+len(production))
		combined = append(combined, golden...)
		combined = append(combined, productionChangePointAlerts(production)...)
		return nil, evalLabMCPListResult{Items: combined}, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_eval_criterion_distributions", Description: "Read criterion-level score distribution and tail metrics from Evaluation Lab run aggregates.", Annotations: readOnly,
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
		return nil, evalLabMCPListResult{Items: sanitizeEvalLabDocuments(runs)}, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "compare_eval_runs", Description: "Compare two Evaluation Lab runs by their run IDs, including common-case transitions, quality and cost deltas.", Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabMCPCompareInput) (*mcp.CallToolResult, evalLabMCPCompareResult, error) {
		userID, err := requireEvalLabMCPAdmin(ctx)
		if err != nil {
			return nil, evalLabMCPCompareResult{}, err
		}
		if strings.TrimSpace(input.OldRunID) == "" || strings.TrimSpace(input.NewRunID) == "" || input.OldRunID == input.NewRunID {
			return nil, evalLabMCPCompareResult{}, errors.New("old_run_id and new_run_id must identify different runs")
		}
		comparison, err := deps.Store.Compare(ctx, userID, input.OldRunID, input.NewRunID)
		return nil, evalLabMCPCompareResult{Comparison: sanitizeEvalLabDocument(comparison)}, err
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

func evalLabRunFilter(dates evalLabMCPDateRangeInput, limit int, datasetVersion, provider, modelID string) (evaluationlab.RunFilter, error) {
	from, to, err := evalLabDateRange(dates)
	if err != nil {
		return evaluationlab.RunFilter{}, err
	}
	return evaluationlab.RunFilter{DatasetVersionID: strings.TrimSpace(datasetVersion), Provider: strings.TrimSpace(provider), Model: strings.TrimSpace(modelID),
		From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Limit: evalLabLimit(limit)}, nil
}

func filterEvalLabAlerts(items []evaluationlab.Document, input evalLabMCPFilterInput, since, until time.Time) []evaluationlab.Document {
	filtered := make([]evaluationlab.Document, 0, len(items))
	for _, item := range items {
		alertDate := evalLabDocumentLocalDate(item)
		if alertDate != "" {
			if alertDate < since.Format(time.DateOnly) || alertDate > until.Format(time.DateOnly) {
				continue
			}
		}
		alertType := evalLabDocumentString(item, "alert_type")
		if alertType == "" {
			alertType = evalLabDocumentString(item, "reason_code")
		}
		if input.AlertType != "" && alertType != input.AlertType {
			continue
		}
		if input.Severity != "" && evalLabDocumentString(item, "severity") != input.Severity {
			continue
		}
		if input.Status != "" && evalLabDocumentString(item, "status") != input.Status {
			continue
		}
		if input.Model != "" && evalLabDocumentString(item, "model") != input.Model && evalLabDocumentString(item, "model_id") != input.Model {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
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
	value := evalLabDocumentString(item, "last_detected_at")
	if value == "" {
		value = evalLabDocumentString(item, "detected_at")
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed.In(time.FixedZone("JST", 9*60*60)).Format(time.DateOnly)
	}
	return ""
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
		alerts = append(alerts, evaluationlab.Document{
			"id": point.ID, "signal_source": "production", "alert_type": reason,
			"reason_code": reason, "severity": level, "status": point.State,
			"metric_key": point.MetricKey, "provider": evalLabAnyString(point.Evidence["provider"]),
			"model_id": evalLabAnyString(point.Evidence["model_id"]), "direction": point.Direction,
			"confidence_status": point.ConfidenceStatus, "local_date": point.SuspectedStartDay.Format(time.DateOnly),
			"suspected_start_day": point.SuspectedStartDay.Format(time.DateOnly), "last_normal_day": point.LastNormalDay,
			"detection_date_jst": point.DetectedAt.In(location).Format(time.DateOnly), "detected_at": point.DetectedAt,
			"observed_value": point.PostRate, "baseline_value": point.PreRate,
			"delta_pp": point.DeltaPP, "sample_count": point.SampleCount, "evidence": point.Evidence,
		})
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
