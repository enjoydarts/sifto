package handler

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type EvalLabMCPHealthReader interface {
	AuditHealth(context.Context, string, repository.EvalLabAuditWindow, bool) (repository.EvalLabAuditHealthReport, error)
}

type EvalLabMCPDeliveryReader interface {
	AuditDeliveries(context.Context, string, repository.EvalLabAuditDeliveryFilter) (repository.EvalLabAuditDeliveryReport, error)
}

type EvalLabMCPJobHistoryReader interface {
	AuditJobs(context.Context, string, repository.EvalLabAuditJobFilter) (repository.EvalLabAuditJobReport, error)
}

type evalLabAuditDates struct {
	From string `json:"from,omitempty" jsonschema:"First inclusive JST date (YYYY-MM-DD). Supply both dates or neither. Default: seven complete days through yesterday."`
	To   string `json:"to,omitempty" jsonschema:"Last inclusive JST date (YYYY-MM-DD). Maximum 31 days. Today is provisional and future dates are invalid."`
}

type evalLabAuditPage struct {
	Limit  *int   `json:"limit,omitempty" jsonschema:"Page size from 1 to 100 (default 50)."`
	Cursor string `json:"cursor,omitempty" jsonschema:"Opaque next_cursor from the previous page, with the same dates and filters."`
}

type evalLabAuditHealthInput struct {
	evalLabAuditDates
	IncludeSeries *bool `json:"include_series,omitempty" jsonschema:"Include up to 100 series (default true)."`
}

type evalLabAuditDeliveryInput struct {
	evalLabAuditDates
	evalLabAuditPage
	Channel string `json:"channel,omitempty" jsonschema:"Delivery channel: email or push."`
	Scope   string `json:"scope,omitempty" jsonschema:"Alert scope: golden_drift, production_change_point or article_task_cost."`
	Status  string `json:"status,omitempty" jsonschema:"History status: pending, leased, accepted, suppressed or failed."`
	AlertID string `json:"alert_id,omitempty" jsonschema:"Alert UUID from the authenticated tenant."`
}

type evalLabAuditJobsInput struct {
	evalLabAuditDates
	evalLabAuditPage
	JobName string `json:"job_name,omitempty" jsonschema:"Optional function ID: queue-evaluation-lab-daily, process-evaluation-lab-queue, aggregate-production-leading-signals, deliver-evaluation-lab-alerts or evaluate-d1-shadow."`
	Status  string `json:"status,omitempty" jsonschema:"Direct execution status. The current derived-artifact source exposes unknown."`
}

type evalLabAuditMeta struct {
	SchemaVersion int                `json:"schema_version"`
	AsOf          time.Time          `json:"as_of"`
	Timezone      string             `json:"timezone"`
	Period        evalLabAuditPeriod `json:"period"`
}

type evalLabAuditPeriod struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Provisional bool   `json:"provisional"`
}

type evalLabAuditHealthResult struct {
	evalLabAuditMeta
	repository.EvalLabAuditHealthReport
	Status             string                          `json:"status"`
	DegradationReasons []evalLabAuditDegradationReason `json:"degradation_reasons"`
}

type evalLabAuditDegradationReason struct {
	Check       string   `json:"check"`
	Kind        string   `json:"kind"`
	ReasonCodes []string `json:"reason_codes"`
}

type evalLabAuditDeliveryResult struct {
	evalLabAuditMeta
	repository.EvalLabAuditDeliveryReport
	NextCursor string `json:"next_cursor,omitempty"`
}

type evalLabAuditJobsResult struct {
	evalLabAuditMeta
	repository.EvalLabAuditJobReport
	NextCursor string `json:"next_cursor,omitempty"`
}

func registerEvaluationLabAuditTools(server *mcp.Server, deps EvalLabMCPDependencies) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	cursorCipher := newEvalLabAuditCursorCipher()

	if deps.Health != nil {
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_lab_health", Description: "Read JST Evaluation Lab configuration, scheduling and coverage evidence, production freshness, baseline readiness, queue and budget, delivery, replay, integrity, and observed per-tenant job execution.", Annotations: readOnly},
			func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabAuditHealthInput) (*mcp.CallToolResult, *evalLabAuditHealthResult, error) {
				user, err := requireEvalLabMCPAdmin(ctx)
				if err != nil {
					return evalLabAuditError("not_authorized", "Prompt administrator access required."), nil, nil
				}
				window, err := evalLabAuditDateWindow(input.evalLabAuditDates, time.Now())
				if err != nil {
					return evalLabAuditError("invalid_range", err.Error()), nil, nil
				}
				includeSeries := input.IncludeSeries == nil || *input.IncludeSeries
				report, healthErr := deps.Health.AuditHealth(ctx, user, window, includeSeries)
				check, deliveryErr := evalLabAuditDeliveryHealth(ctx, deps.Delivery, user, window)
				if healthErr != nil && deliveryErr != nil {
					return evalLabAuditError("source_unavailable", "Evaluation Lab sources are unavailable."), nil, nil
				}
				if healthErr != nil {
					report = repository.EvalLabAuditHealthReport{Limitations: []string{"health_sources_unavailable"}}
					for _, source := range [][2]string{
						{"production_config", "get_eval_datasets"}, {"golden_execution", "get_eval_run_history"},
						{"golden_coverage", "get_eval_regression_metrics"}, {"production_freshness", "get_eval_leading_signals"},
						{"detector_readiness", "get_eval_baseline_transitions"}, {"queue_and_budget", "get_eval_run_history"},
						{"replay_readiness", "get_eval_backtests"}, {"data_integrity", "get_eval_lab_job_history"},
						{"job_execution", "get_eval_lab_job_history"},
					} {
						report.Checks = append(report.Checks, repository.EvalLabAuditCheck{Key: source[0], Status: "unknown",
							ReasonCodes: []string{"source_unavailable"}, DetailTool: source[1]})
					}
				}
				report.Checks = append(report.Checks, check)
				return nil, &evalLabAuditHealthResult{evalLabAuditMeta: auditMeta(window), EvalLabAuditHealthReport: report,
					Status: overallEvalLabAuditStatus(report.Checks), DegradationReasons: overallEvalLabAuditDegradationReasons(report.Checks)}, nil
			})
	}
	if deps.Delivery != nil {
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_alert_delivery_status", Description: "Read tenant alert delivery and eligible-alert summaries. History uses outbox created_at in JST. Current channel status and current counts reflect the channel lifecycle at as_of, independently of the history filters. Accepted means provider acceptance; final receipt is unknown.", Annotations: readOnly},
			func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabAuditDeliveryInput) (*mcp.CallToolResult, *evalLabAuditDeliveryResult, error) {
				user, err := requireEvalLabMCPAdmin(ctx)
				if err != nil {
					return evalLabAuditError("not_authorized", "Prompt administrator access required."), nil, nil
				}
				if !validAuditEnum(input.Channel, "email", "push") ||
					!validAuditEnum(input.Scope, "golden_drift", "production_change_point", "article_task_cost") ||
					!validAuditEnum(input.Status, "pending", "leased", "accepted", "suppressed", "failed") {
					return evalLabAuditError("invalid_filter", "Invalid channel, scope or delivery status."), nil, nil
				}
				if input.AlertID != "" {
					id, err := uuid.Parse(input.AlertID)
					if err != nil || id.String() != input.AlertID {
						return evalLabAuditError("invalid_filter", "alert_id must be a canonical UUID."), nil, nil
					}
				}
				binding := auditCursorBinding("delivery", user, input.From, input.To, input.Channel, input.Scope, input.Status, input.AlertID)
				window, page, failure := auditPageWindow(cursorCipher, binding, input.evalLabAuditDates, input.evalLabAuditPage)
				if failure != nil {
					return failure, nil, nil
				}
				report, err := deps.Delivery.AuditDeliveries(ctx, user, repository.EvalLabAuditDeliveryFilter{
					Window: window, Limit: page.Limit, AfterCreatedAt: page.Cursor.At, AfterID: page.Cursor.ID,
					Channel: input.Channel, Scope: input.Scope, Status: input.Status, AlertID: input.AlertID,
				})
				if err != nil {
					return evalLabAuditError("source_unavailable", "Alert delivery evidence is unavailable."), nil, nil
				}
				result := &evalLabAuditDeliveryResult{evalLabAuditMeta: auditMeta(window), EvalLabAuditDeliveryReport: report}
				if report.Truncated && len(report.Entries) > 0 {
					last := report.Entries[len(report.Entries)-1]
					result.NextCursor = sealAuditCursor(cursorCipher, evalLabAuditCursor{Binding: binding, AsOf: window.AsOf, At: last.CreatedAt, ID: last.ID})
				}
				return nil, result, nil
			})
	}
	if deps.Jobs != nil {
		mcp.AddTool(server, &mcp.Tool{Name: "get_eval_lab_job_history", Description: "Read tenant Evaluation Lab execution observations, retries, and related artifacts by JST day. Artifacts are indirect evidence when tenant execution observations are absent. `expired_runs` is a stale unfinished telemetry receipt, not proof that the Inngest run lease expired; `run_execution_status` remains unknown unless independently observed. Generic and detailed error codes can describe the same failed attempt; their counts overlap.", Annotations: readOnly},
			func(ctx context.Context, _ *mcp.CallToolRequest, input evalLabAuditJobsInput) (*mcp.CallToolResult, *evalLabAuditJobsResult, error) {
				user, err := requireEvalLabMCPAdmin(ctx)
				if err != nil {
					return evalLabAuditError("not_authorized", "Prompt administrator access required."), nil, nil
				}
				if !repository.ValidEvalLabAuditJobName(input.JobName) || !repository.ValidEvalLabAuditJobStatus(input.Status) {
					return evalLabAuditError("invalid_filter", "Invalid job_name or job status."), nil, nil
				}
				binding := auditCursorBinding("jobs", user, input.From, input.To, input.JobName, input.Status)
				window, page, failure := auditPageWindow(cursorCipher, binding, input.evalLabAuditDates, input.evalLabAuditPage)
				if failure != nil {
					return failure, nil, nil
				}
				report, err := deps.Jobs.AuditJobs(ctx, user, repository.EvalLabAuditJobFilter{
					Window: window, Limit: page.Limit, AfterExpectedAt: page.Cursor.At, AfterJobName: page.Cursor.ID,
					JobName: input.JobName, Status: input.Status,
				})
				if err != nil {
					return evalLabAuditError("source_unavailable", "Evaluation Lab job evidence is unavailable."), nil, nil
				}
				result := &evalLabAuditJobsResult{evalLabAuditMeta: auditMeta(window), EvalLabAuditJobReport: report}
				if report.Truncated && len(report.Entries) > 0 {
					last := report.Entries[len(report.Entries)-1]
					result.NextCursor = sealAuditCursor(cursorCipher, evalLabAuditCursor{Binding: binding, AsOf: window.AsOf, At: last.SortAt, ID: last.JobName})
				}
				return nil, result, nil
			})
	}
}

func evalLabAuditDateWindow(input evalLabAuditDates, asOf time.Time) (repository.EvalLabAuditWindow, error) {
	asOf = asOf.In(evalJST)
	today := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, evalJST)
	if input.From == "" && input.To == "" {
		return repository.EvalLabAuditWindow{From: today.AddDate(0, 0, -7), Until: today, AsOf: asOf}, nil
	}
	from, fromErr := time.ParseInLocation(time.DateOnly, input.From, evalJST)
	to, toErr := time.ParseInLocation(time.DateOnly, input.To, evalJST)
	if fromErr != nil || toErr != nil {
		return repository.EvalLabAuditWindow{}, errors.New("Provide both from and to as YYYY-MM-DD, or omit both.")
	}
	until := to.AddDate(0, 0, 1)
	if from.After(to) || to.After(today) || until.After(from.AddDate(0, 0, 31)) {
		return repository.EvalLabAuditWindow{}, errors.New("The inclusive JST range must be 1–31 days and cannot extend into the future.")
	}
	return repository.EvalLabAuditWindow{From: from, Until: until, AsOf: asOf}, nil
}

func auditMeta(w repository.EvalLabAuditWindow) evalLabAuditMeta {
	return evalLabAuditMeta{
		SchemaVersion: 1, Timezone: "Asia/Tokyo", AsOf: w.AsOf,
		Period: evalLabAuditPeriod{From: w.From.Format(time.DateOnly), To: w.Until.AddDate(0, 0, -1).Format(time.DateOnly),
			Provisional: w.AsOf.Before(w.Until)},
	}
}

func evalLabAuditError(code, message string) *mcp.CallToolResult {
	detail := struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{Code: code, Message: message}
	content, _ := json.Marshal(detail)
	return &mcp.CallToolResult{IsError: true, StructuredContent: detail,
		Content: []mcp.Content{&mcp.TextContent{Text: string(content)}}}
}

func validAuditEnum(value string, allowed ...string) bool {
	if value == "" {
		return true
	}
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

type evalLabAuditCursor struct {
	Binding string    `json:"binding"`
	AsOf    time.Time `json:"as_of"`
	At      time.Time `json:"at"`
	ID      string    `json:"id"`
}

type evalLabAuditPageState struct {
	Limit  int
	Cursor evalLabAuditCursor
}

// Bind the cursor to a tenant, tool and filter set without exposing any of them.
func auditCursorBinding(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	hash := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

func newEvalLabAuditCursorCipher() cipher.AEAD {
	var key [32]byte
	rand.Read(key[:])
	block, _ := aes.NewCipher(key[:])
	aead, _ := cipher.NewGCMWithRandomNonce(block)
	return aead
}

func sealAuditCursor(aead cipher.AEAD, cursor evalLabAuditCursor) string {
	payload, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nil, nil, payload, nil))
}

func readAuditCursor(aead cipher.AEAD, binding, token string, now time.Time) (evalLabAuditCursor, bool) {
	var cursor evalLabAuditCursor
	if len(token) > 1024 {
		return cursor, false
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return cursor, false
	}
	payload, err := aead.Open(nil, nil, sealed, nil)
	if err != nil || json.Unmarshal(payload, &cursor) != nil {
		return cursor, false
	}
	return cursor, cursor.Binding == binding && !cursor.AsOf.After(now) &&
		now.Sub(cursor.AsOf) <= 30*time.Minute && !cursor.At.IsZero() && cursor.ID != ""
}

func auditPageWindow(aead cipher.AEAD, binding string, dates evalLabAuditDates, input evalLabAuditPage) (repository.EvalLabAuditWindow, evalLabAuditPageState, *mcp.CallToolResult) {
	var page evalLabAuditPageState
	if input.Limit != nil && (*input.Limit < 1 || *input.Limit > 100) {
		return repository.EvalLabAuditWindow{}, page, evalLabAuditError("invalid_limit", "limit must be 1–100.")
	}
	page.Limit = 50
	if input.Limit != nil {
		page.Limit = *input.Limit
	}
	asOf := time.Now()
	if input.Cursor != "" {
		cursor, ok := readAuditCursor(aead, binding, input.Cursor, asOf)
		if !ok {
			return repository.EvalLabAuditWindow{}, page, evalLabAuditError("invalid_cursor", "Invalid or expired cursor. Restart from the first page with the same filters.")
		}
		page.Cursor, asOf = cursor, cursor.AsOf
	}
	window, err := evalLabAuditDateWindow(dates, asOf)
	if err != nil {
		return window, page, evalLabAuditError("invalid_range", err.Error())
	}
	return window, page, nil
}

func evalLabAuditDeliveryHealth(ctx context.Context, repo EvalLabMCPDeliveryReader, user string, window repository.EvalLabAuditWindow) (repository.EvalLabAuditCheck, error) {
	check := repository.EvalLabAuditCheck{Key: "alert_delivery", DetailTool: "get_eval_alert_delivery_status",
		Status: "unknown", ReasonCodes: []string{"source_unavailable"}}
	if repo == nil {
		return check, errors.New("delivery audit unavailable")
	}
	report, err := repo.AuditDeliveries(ctx, user, repository.EvalLabAuditDeliveryFilter{Window: window, Limit: 1})
	if err != nil {
		return check, err
	}
	s := report.Summary
	check.Evidence = s
	// Treat channels independently; a push acceptance cannot resolve an email
	// configuration failure or demonstrate acceptance since the policy fix.
	if len(s.Channels) > 0 {
		var channelChecks []repository.EvalLabAuditCheck
		for _, channel := range s.Channels {
			status := channel.CurrentStatus
			if status == "" {
				status = channel.Status
			}
			c := repository.EvalLabAuditCheck{Key: channel.Channel, Status: "unknown", ReasonCodes: []string{channel.Channel + "_" + status}}
			switch status {
			case "disabled":
				c.Status = "disabled"
			case "configuration_stop", "attempts_exhausted", "failed":
				c.Status = "warning"
			case "daily_quota", "retry_pending", "pending":
				c.Status = "not_due"
			case "suppressed":
				c.Status = "not_applicable"
			case "no_target":
				c.Status = "not_applicable"
			case "provider_accepted":
				c.Status = "healthy"
			case "no_success_since_fix":
				c.Status = "unknown"
			}
			channelChecks = append(channelChecks, c)
		}
		var enabledChecks []repository.EvalLabAuditCheck
		for _, c := range channelChecks {
			if c.Status != "disabled" {
				enabledChecks = append(enabledChecks, c)
			}
		}
		check.Status = "disabled"
		if len(enabledChecks) > 0 {
			check.Status = overallEvalLabAuditStatus(enabledChecks)
		}
		check.ReasonCodes = []string{}
		for _, c := range channelChecks {
			check.ReasonCodes = append(check.ReasonCodes, c.ReasonCodes...)
		}
		if s.ExpiredLeaseCount > 0 || s.OverdueMissingCount > 0 || s.OverduePendingCount > 0 {
			check.Status = "warning"
			check.ReasonCodes = append(check.ReasonCodes, "delivery_overdue")
		}
		if check.Status == "warning" || check.Status == "degraded" {
			check.DegradationKind = "operational_incident"
		}
		return check, nil
	}
	switch {
	case s.FailedCount > 0:
		check.Status, check.ReasonCodes = "warning", []string{"failed_deliveries"}
	case s.ExpiredLeaseCount > 0 || s.OverdueMissingCount > 0 || s.OverduePendingCount > 0:
		check.Status, check.ReasonCodes = "warning", []string{"delivery_overdue"}
	case s.EmailEnabledAt == nil && s.PushEnabledAt == nil:
		check.Status, check.ReasonCodes = "disabled", []string{"channels_disabled"}
	case s.EligibleCount == 0 && s.Total == 0:
		check.Status, check.ReasonCodes = "not_applicable", []string{"no_eligible_alerts"}
	case s.SuppressedCount > 0:
		check.Status, check.ReasonCodes = "degraded", []string{"deliveries_suppressed"}
	case s.PendingCount > 0 || s.LeasedCount > 0 || s.MissingEligibleCount > 0:
		check.Status, check.ReasonCodes = "not_due", []string{"waiting_for_delivery"}
	default:
		check.Status, check.ReasonCodes = "healthy", []string{"provider_acceptance_recorded"}
	}
	return check, nil
}

func overallEvalLabAuditStatus(checks []repository.EvalLabAuditCheck) string {
	priority := map[string]int{"not_applicable": 1, "not_due": 2, "healthy": 3, "disabled": 4,
		"unknown": 5, "provisional": 2, "collecting": 6, "warning": 7, "degraded": 7, "missing": 7, "critical": 8}
	status := "unknown"
	if len(checks) > 0 {
		status = "not_applicable"
	}
	disabled, active := false, false
	monitoringDisabled, deliveryDisabled := false, false
	for _, check := range checks {
		if check.Status == "disabled" {
			disabled = true
			monitoringDisabled = monitoringDisabled || check.Key == "production_config"
			deliveryDisabled = deliveryDisabled || check.Key == "alert_delivery"
			continue
		}
		if check.Status != "not_applicable" {
			active = true
		}
		if priority[check.Status] > priority[status] || (check.Status == "degraded" && status == "warning") {
			status = check.Status
		}
	}
	if status == "critical" || status == "degraded" || status == "warning" || status == "collecting" || status == "missing" {
		return status
	}
	if (monitoringDisabled && deliveryDisabled) || (disabled && !active) {
		return "disabled"
	}
	if disabled && status == "healthy" {
		return "degraded"
	}
	return status
}

func overallEvalLabAuditDegradationReasons(checks []repository.EvalLabAuditCheck) []evalLabAuditDegradationReason {
	reasons := []evalLabAuditDegradationReason{}
	for _, check := range checks {
		kind := check.DegradationKind
		if kind == "" {
			switch check.Status {
			case "collecting":
				kind = "initial_readiness"
			case "degraded", "warning", "missing", "critical":
				kind = "operational_incident"
			}
		}
		if kind != "" {
			reasons = append(reasons, evalLabAuditDegradationReason{Check: check.Key, Kind: kind, ReasonCodes: check.ReasonCodes})
		}
	}
	return reasons
}
