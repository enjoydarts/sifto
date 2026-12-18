package inngest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/enjoydarts/sifto/api/internal/repository"
	"github.com/enjoydarts/sifto/api/internal/service"
	"github.com/inngest/inngestgo"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type evalLabAlertDeliveryStore interface {
	DiscoverEvalLabAlertDeliveries(context.Context, time.Time, int) (int, error)
	ClaimEvalLabAlertDeliveries(context.Context, time.Time, time.Duration, int) ([]repository.EvalLabAlertDelivery, error)
	EvalLabAlertDeliveryRecipient(context.Context, string, string) (string, error)
	FinalizeEvalLabAlertDelivery(context.Context, string, string, repository.EvalLabDeliveryOutcome) error
}

type evalLabAlertMailer interface {
	SendEvalLabAlert(context.Context, string, string, string, string) (string, error)
}

type evalLabAlertPusher interface {
	SendEvalLabAlert(context.Context, string, string, string, string, string) (*service.OneSignalSendResult, error)
}

type evalLabAlertDispatcher struct {
	store  evalLabAlertDeliveryStore
	mail   evalLabAlertMailer
	push   evalLabAlertPusher
	admins *service.PromptAdminAuthService
	url    string
}

type evalLabAlertDeliverySummary struct {
	Queued   int `json:"queued"`
	Accepted int `json:"accepted"`
	Retried  int `json:"retried"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

func deliverEvalLabAlertsFn(client inngestgo.Client, db *pgxpool.Pool, resend *service.ResendClient, oneSignal *service.OneSignalClient) (inngestgo.ServableFunction, error) {
	store := repository.NewEvalLabAlertDeliveryRepo(db)
	observations := repository.NewEvalLabJobObservationRepo(db)
	dispatcher := evalLabAlertDispatcher{
		store: store, mail: resend, push: oneSignal,
		admins: service.NewPromptAdminAuthServiceFromEnv(), url: evalLabAlertPageURL(),
	}
	if dispatcher.url == "" {
		slog.Warn("Evaluation Lab notification URL unavailable",
			"reason", "app_url_unavailable", "configuration", "NEXT_PUBLIC_APP_URL or NEXTAUTH_URL")
	}
	options, err := functionOptsWithStepConcurrency(inngestgo.FunctionOpts{
		ID: "deliver-evaluation-lab-alerts", Name: "Deliver Evaluation Lab Alerts",
	}, []inngestgo.ConfigStepConcurrency{{Limit: 1}})
	if err != nil {
		return nil, err
	}
	return inngestgo.CreateFunction(client, options, inngestgo.CronTrigger("*/5 * * * *"),
		func(ctx context.Context, input inngestgo.Input[any]) (any, error) {
			if !observations.Enabled() {
				return dispatcher.run(ctx, time.Now())
			}
			invocation := evalLabJobInvocation(input.InputCtx, "deliver-evaluation-lab-alerts", "dispatch", input.Event.Timestamp, 5*time.Minute)
			return dispatcher.runObserved(ctx, time.Now(), store, observations, invocation)
		},
	)
}

func evalLabAlertPageURL() string {
	for _, key := range []string{"NEXT_PUBLIC_APP_URL", "NEXTAUTH_URL"} {
		if base := parseEvalLabAlertURL(strings.TrimSpace(os.Getenv(key))); base != nil {
			return base.ResolveReference(&url.URL{Path: "/eval-lab"}).String()
		}
	}
	return ""
}

func parseEvalLabAlertURL(raw string) *url.URL {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil {
		return nil
	}
	return target
}

func (d evalLabAlertDispatcher) run(ctx context.Context, now time.Time) (evalLabAlertDeliverySummary, error) {
	var summary evalLabAlertDeliverySummary
	queued, err := d.store.DiscoverEvalLabAlertDeliveries(ctx, now, 100)
	if err != nil {
		return summary, err
	}
	summary.Queued = queued
	deliveries, err := d.store.ClaimEvalLabAlertDeliveries(ctx, now, 2*time.Minute, 8)
	if err != nil {
		return summary, err
	}
	return d.dispatch(ctx, deliveries, summary, nil)
}

func (d evalLabAlertDispatcher) runObserved(ctx context.Context, now time.Time, store *repository.EvalLabAlertDeliveryRepo, observations *repository.EvalLabJobObservationRepo, invocation repository.EvalLabJobInvocation) (evalLabAlertDeliverySummary, error) {
	var summary evalLabAlertDeliverySummary
	discovery := invocation
	discovery.Segment = "discover"
	discovery.StartedAt = now
	found, err := store.DiscoverEvalLabAlertDeliveriesByUser(ctx, now, 100)
	if err != nil {
		return summary, err
	}
	for userID, count := range found {
		summary.Queued += count
		observations.Start(ctx, userID, discovery, count)("succeeded", count, count, 0)
	}
	cleaned := make(map[string]int)
	exhausted := make(map[string][]string)
	cleanup := invocation
	cleanup.Segment = "cleanup"
	cleanup.StartedAt = time.Now()
	deliveries, err := store.ClaimEvalLabAlertDeliveriesObserved(ctx, now, 2*time.Minute, 8, func(counts map[string]int, code string) {
		for userID, count := range counts {
			cleaned[userID] += count
			if code != "" {
				for range count {
					exhausted[userID] = append(exhausted[userID], code)
				}
			}
		}
	})
	for userID, count := range cleaned {
		finish := observations.Start(ctx, userID, cleanup, count)
		if codes := exhausted[userID]; len(codes) > 0 {
			finish("failed", count, 0, len(codes), codes...)
		} else {
			finish("noop", count, 0, 0)
		}
	}
	if err != nil {
		return summary, err
	}
	if len(deliveries) == 0 && len(found) == 0 && len(cleaned) == 0 {
		observations.ObserveIdle(ctx, invocation)
	}
	counts := make(map[string]int)
	for _, delivery := range deliveries {
		counts[delivery.UserID]++
	}
	batch := make(map[string]*deliveryJobObservation, len(counts))
	for userID, count := range counts {
		batch[userID] = &deliveryJobObservation{planned: count, complete: observations.Start(ctx, userID, invocation, count)}
	}
	defer func() {
		for _, entry := range batch {
			entry.finish()
		}
	}()
	return d.dispatch(ctx, deliveries, summary, batch)
}

type deliveryJobObservation struct {
	planned, processed, accepted int
	codes                        []string
	complete                     func(string, int, int, int, ...string)
}

func (o *deliveryJobObservation) record(accepted bool, code string) {
	if o == nil {
		return
	}
	o.processed++
	if accepted {
		o.accepted++
	}
	if code != "" {
		o.codes = append(o.codes, code)
	}
}

func (o *deliveryJobObservation) finish() {
	status := "noop"
	switch {
	case len(o.codes) > 0 && o.accepted > 0:
		status = "partial"
	case len(o.codes) > 0:
		status = "failed"
	case o.processed < o.planned:
		// Execution stopped before all leases could be processed.
		return
	case o.accepted > 0:
		status = "succeeded"
	}
	o.complete(status, o.processed, o.accepted, len(o.codes), o.codes...)
}

func (d evalLabAlertDispatcher) dispatch(ctx context.Context, deliveries []repository.EvalLabAlertDelivery, summary evalLabAlertDeliverySummary, batch map[string]*deliveryJobObservation) (evalLabAlertDeliverySummary, error) {
	var finalizeErr error
	for _, delivery := range deliveries {
		if ctx.Err() != nil {
			return summary, errors.Join(finalizeErr, ctx.Err())
		}
		outcome := d.deliver(ctx, delivery)
		observation := batch[delivery.UserID]
		if !outcome.Accepted && !outcome.Skipped {
			outcome.FailureCode, _ = repository.SafeEvalLabDeliveryFailure(outcome.FailureCode)
			slog.WarnContext(ctx, "Evaluation Lab notification delivery attempt failed",
				"channel", delivery.Channel, "attempt", delivery.AttemptCount,
				"reason", outcome.FailureCode, "retryable", outcome.Retry)
		}
		if err := d.store.FinalizeEvalLabAlertDelivery(ctx, delivery.ID, delivery.LeaseToken, outcome); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				summary.Skipped++
				observation.record(false, "")
				continue
			}
			observation.record(false, "delivery_finalize_failed")
			finalizeErr = errors.Join(finalizeErr, err)
			continue
		}
		switch {
		case outcome.Accepted:
			summary.Accepted++
			observation.record(true, "")
		case outcome.Skipped:
			summary.Skipped++
			observation.record(false, "")
		case outcome.Retry && delivery.AttemptCount < 4 && (delivery.FirstClaimedAt == nil || time.Now().Add(max(4*time.Minute, outcome.RetryAfter)).Before(delivery.FirstClaimedAt.Add(23*time.Hour))):
			summary.Retried++
			observation.record(false, outcome.FailureCode)
		default:
			summary.Failed++
			observation.record(false, outcome.FailureCode)
		}
	}
	return summary, finalizeErr
}

func (d evalLabAlertDispatcher) deliver(ctx context.Context, delivery repository.EvalLabAlertDelivery) repository.EvalLabDeliveryOutcome {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	recipient, err := d.store.EvalLabAlertDeliveryRecipient(ctx, delivery.ID, delivery.LeaseToken)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && recipient == "") {
		return repository.EvalLabDeliveryOutcome{Skipped: true, FailureCode: "recipient_unavailable"}
	}
	if err != nil {
		return repository.EvalLabDeliveryOutcome{Retry: true, FailureCode: "recipient_lookup_failed"}
	}
	if !d.admins.CanManagePrompts(recipient) {
		return repository.EvalLabDeliveryOutcome{Skipped: true, FailureCode: "administrator_access_required"}
	}
	target := parseEvalLabAlertURL(d.url)
	if target == nil {
		return repository.EvalLabDeliveryOutcome{Retry: true, FailureCode: "app_url_unavailable"}
	}
	query := target.Query()
	query.Set("alert", delivery.AlertID)
	target.RawQuery = query.Encode()
	title, emailText, pushText, err := evalLabAlertMessage(delivery.Snapshot, target.String())
	if err != nil {
		return repository.EvalLabDeliveryOutcome{FailureCode: "invalid_delivery"}
	}

	var reference string
	switch delivery.Channel {
	case "email":
		if d.mail == nil {
			return repository.EvalLabDeliveryOutcome{Retry: true, FailureCode: "channel_unavailable"}
		}
		reference, err = d.mail.SendEvalLabAlert(ctx, recipient, title, emailText, delivery.ProviderIdempotencyKey)
	case "push":
		if d.push == nil {
			return repository.EvalLabDeliveryOutcome{Retry: true, FailureCode: "channel_unavailable"}
		}
		var response *service.OneSignalSendResult
		response, err = d.push.SendEvalLabAlert(ctx, recipient, title, pushText, target.String(), delivery.ProviderIdempotencyKey)
		if err == nil && response != nil {
			reference = response.ID
			if reference == "" {
				return repository.EvalLabDeliveryOutcome{Skipped: true, FailureCode: "push_subscription_missing"}
			}
		}
	default:
		return repository.EvalLabDeliveryOutcome{FailureCode: "invalid_delivery"}
	}
	var transportErr *service.EvalLabDeliveryError
	if errors.As(err, &transportErr) {
		return repository.EvalLabDeliveryOutcome{Retry: transportErr.Retry, RetryAfter: transportErr.RetryAfter, FailureCode: transportErr.Code, ProviderHTTPStatus: transportErr.HTTPStatus}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return repository.EvalLabDeliveryOutcome{Retry: true, FailureCode: "provider_timeout"}
	}
	if err != nil || reference == "" {
		return repository.EvalLabDeliveryOutcome{Retry: true, FailureCode: "provider_unavailable"}
	}
	return repository.EvalLabDeliveryOutcome{Accepted: true, ProviderReference: reference}
}

func evalLabAlertMessage(snapshot []byte, target string) (string, string, string, error) {
	var alert struct {
		Severity      string   `json:"severity"`
		Metric        string   `json:"metric"`
		MetricUnit    string   `json:"metric_unit"`
		Reason        string   `json:"reason_code"`
		Date          string   `json:"observed_date"`
		BaselineStart string   `json:"baseline_start"`
		BaselineEnd   string   `json:"baseline_end"`
		Provider      string   `json:"provider"`
		Model         string   `json:"model"`
		Observed      *float64 `json:"observed_value"`
		Baseline      *float64 `json:"baseline_value"`
		Delta         *float64 `json:"delta"`
		Sample        *float64 `json:"sample_count"`
	}
	if err := json.Unmarshal(snapshot, &alert); err != nil {
		return "", "", "", err
	}
	level := "警告"
	if alert.Severity == "critical" {
		level = "重大"
	}
	title := "Sifto Evaluation Lab · " + level
	push := "評価指標の変化が検出されました。詳細はEvaluation Labで確認できます。"
	lines := []string{push}
	if alert.Metric != "" {
		lines = append(lines, "対象指標  "+alert.Metric)
	}
	if alert.MetricUnit == "logs_per_100_articles" {
		lines = append(lines, "単位  要約記事100件あたりの詳細検証ログ件数")
	}
	if alert.Provider != "" || alert.Model != "" {
		lines = append(lines, "評価器  "+strings.TrimSpace(alert.Provider+" "+alert.Model))
	}
	if alert.Reason != "" {
		lines = append(lines, "検出ルール  "+alert.Reason)
	}
	if alert.Date != "" {
		lines = append(lines, "観測日  "+alert.Date+" (JST)")
	}
	if alert.BaselineStart != "" && alert.BaselineEnd != "" {
		lines = append(lines, "基準期間  "+alert.BaselineStart+" ～ "+alert.BaselineEnd+" (JST)")
	}
	for _, entry := range []struct {
		name  string
		value *float64
	}{{"観測値", alert.Observed}, {"基準値", alert.Baseline}, {"差分", alert.Delta}, {"件数", alert.Sample}} {
		if entry.value != nil {
			lines = append(lines, fmt.Sprintf("%s  %.6g", entry.name, *entry.value))
		}
	}
	return title, strings.Join(append(lines, "", target), "\n"), push, nil
}
