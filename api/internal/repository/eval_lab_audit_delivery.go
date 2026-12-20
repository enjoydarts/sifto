package repository

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type EvalLabAuditDeliveryFilter struct {
	Window         EvalLabAuditWindow
	Channel        string
	Scope          string
	Status         string
	AlertID        string
	Limit          int
	AfterCreatedAt time.Time
	AfterID        string
}

// EvalLabAuditDelivery is the auditor projection. ID is only used for the
// signed page cursor.
type EvalLabAuditDelivery struct {
	ID                 string     `json:"-"`
	AlertID            string     `json:"alert_id"`
	Scope              string     `json:"scope"`
	Channel            string     `json:"channel"`
	Status             string     `json:"status"`
	AttemptCount       int        `json:"attempt_count"`
	FirstClaimedAt     *time.Time `json:"first_claimed_at"`
	NextAttemptAt      time.Time  `json:"next_attempt_at"`
	LeaseUntil         *time.Time `json:"lease_until"`
	AcceptedAt         *time.Time `json:"accepted_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	FailureCode        *string    `json:"failure_code"`
	LastFailureCode    *string    `json:"last_failure_code"`
	TerminalReason     *string    `json:"terminal_reason"`
	FirstFailureAt     *time.Time `json:"first_failure_at"`
	LastFailureAt      *time.Time `json:"last_failure_at"`
	Retryable          *bool      `json:"retryable"`
	FailureStage       *string    `json:"failure_stage"`
	ProviderHTTPStatus *int       `json:"provider_http_status"`
}

type EvalLabAuditDeliveryReason struct {
	Status          string  `json:"status"`
	Code            *string `json:"failure_code"`
	LastFailureCode *string `json:"last_failure_code"`
	TerminalReason  *string `json:"terminal_reason"`
	Count           int     `json:"count"`
}

type EvalLabAuditDeliveryChannel struct {
	Channel                          string     `json:"channel"`
	EnabledAt                        *time.Time `json:"enabled_at"`
	Status                           string     `json:"status"`
	EligibleCount                    int        `json:"eligible_count"`
	MissingEligibleCount             int        `json:"missing_eligible_count"`
	PendingCount                     int        `json:"pending_count"`
	RetryPendingCount                int        `json:"retry_pending_count"`
	LeasedCount                      int        `json:"leased_count"`
	QuotaBlockedCount                int        `json:"quota_blocked_count"`
	AcceptedCount                    int        `json:"provider_accepted_count"`
	FailedCount                      int        `json:"failed_count"`
	ExhaustedCount                   int        `json:"exhausted_count"`
	ConfigurationStoppedCount        int        `json:"configuration_stopped_count"`
	SuppressedCount                  int        `json:"suppressed_count"`
	LastAcceptedAt                   *time.Time `json:"last_accepted_at"`
	AcceptedSinceFixCount            int        `json:"accepted_since_fix_count"`
	LastFailureAt                    *time.Time `json:"last_failure_at"`
	CurrentFailureCount              int        `json:"current_failure_count"`
	CurrentExhaustedCount            int        `json:"current_exhausted_count"`
	CurrentConfigurationStoppedCount int        `json:"current_configuration_stopped_count"`
	HistoricalFailureCount           int        `json:"historical_failure_count"`
	CurrentSuppressedCount           int        `json:"current_suppressed_count"`
	CurrentPendingCount              int        `json:"current_pending_count"`
	CurrentRetryPendingCount         int        `json:"current_retry_pending_count"`
	CurrentLeasedCount               int        `json:"current_leased_count"`
	CurrentQuotaBlockedCount         int        `json:"current_quota_blocked_count"`
	CurrentMissingEligibleCount      int        `json:"current_missing_eligible_count"`
	CurrentEligibleCount             int        `json:"current_eligible_count"`
	LifecycleDeliveryCount           int        `json:"lifecycle_delivery_count"`
	CurrentStatus                    string     `json:"current_status"`
}

type EvalLabAuditDeliverySummary struct {
	FailureEvidenceSince *time.Time                    `json:"failure_evidence_since"`
	Channels             []EvalLabAuditDeliveryChannel `json:"channels"`
	EmailEnabledAt       *time.Time                    `json:"email_enabled_at"`
	PushEnabledAt        *time.Time                    `json:"push_enabled_at"`
	OldestPendingAt      *time.Time                    `json:"oldest_pending_at"`
	Total                int                           `json:"total"`
	EligibleCount        int                           `json:"eligible_count"`
	MissingEligibleCount int                           `json:"missing_eligible_count"`
	OverdueMissingCount  int                           `json:"overdue_missing_count"`
	OverduePendingCount  int                           `json:"overdue_pending_count"`
	PendingCount         int                           `json:"pending_count"`
	LeasedCount          int                           `json:"leased_count"`
	DueRetryCount        int                           `json:"due_retry_count"`
	ExpiredLeaseCount    int                           `json:"expired_lease_count"`
	AcceptedCount        int                           `json:"provider_accepted_count"`
	FailedCount          int                           `json:"failed_count"`
	SuppressedCount      int                           `json:"suppressed_count"`
	QuotaBlockedCount    int                           `json:"quota_blocked_count"`
	Reasons              []EvalLabAuditDeliveryReason  `json:"reasons"`
}

type EvalLabAuditDeliveryReport struct {
	Summary   EvalLabAuditDeliverySummary `json:"summary"`
	Entries   []EvalLabAuditDelivery      `json:"entries"`
	Truncated bool                        `json:"truncated"`
}

const evalLabAuditDeliveryProjection = `d.id::text, d.alert_id::text, d.scope, d.channel,
 d.status, d.attempt_count, d.first_claimed_at, d.next_attempt_at, d.lease_until,
 d.accepted_at, d.created_at, d.updated_at, d.failure_code,
 COALESCE(d.last_failure_code,CASE WHEN d.status='failed' OR d.failure_code='provider_transient' THEN 'unknown' END),
 COALESCE(d.terminal_reason,CASE WHEN d.failure_code='attempts_exhausted' THEN 'attempts_exhausted' WHEN d.status='failed' THEN 'unknown' WHEN d.status='suppressed' THEN d.failure_code END),
 d.first_failure_at,d.last_failure_at,d.retryable,d.failure_stage,d.provider_http_status`

const evalLabAuditDeliveryFilter = `d.user_id=$3::uuid AND d.created_at>=$1 AND d.created_at<$4
 AND d.created_at<=$2::timestamptz
 AND ($5::text='' OR d.channel=$5) AND ($6::text='' OR d.scope=$6)
 AND ($7::text='' OR d.status=$7) AND (NULLIF($8::text,'') IS NULL OR d.alert_id=NULLIF($8,'')::uuid)`

// Match the dispatcher's daily reservation rule: JST-day provider acceptances
// and still-active leases reserve capacity for the channel.
const evalLabAuditDeliveryQuota = `quota AS (
 SELECT channel, count(*) AS reserved
 FROM eval_lab_alert_deliveries
 WHERE user_id=$3::uuid AND (
   (status='accepted' AND accepted_at<= $2::timestamptz
    AND (accepted_at AT TIME ZONE 'Asia/Tokyo')::date=($2::timestamptz AT TIME ZONE 'Asia/Tokyo')::date)
   OR (status='leased' AND lease_until>$2))
 GROUP BY channel
)`

// AuditDeliveries reads current outbox states for deliveries created in Window.
// Eligibility uses incident observation time, since eligible incidents may
// have no delivery creation timestamp. A status filter applies to outbox
// history and counts only. It cannot filter incidents with no outbox status.
func (r *EvalLabAlertDeliveryRepo) AuditDeliveries(ctx context.Context, user string, f EvalLabAuditDeliveryFilter) (EvalLabAuditDeliveryReport, error) {
	report := EvalLabAuditDeliveryReport{
		Summary: EvalLabAuditDeliverySummary{Reasons: []EvalLabAuditDeliveryReason{}, Channels: []EvalLabAuditDeliveryChannel{}},
		Entries: []EvalLabAuditDelivery{},
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return report, err
	}
	defer tx.Rollback(ctx)
	s := &report.Summary
	if err := tx.QueryRow(ctx, `SELECT email_enabled_at, push_enabled_at
 FROM eval_lab_alert_channel_settings WHERE user_id=$1::uuid`, user).
		Scan(&s.EmailEnabledAt, &s.PushEnabledAt); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return report, err
	}

	if err := tx.QueryRow(ctx, `SELECT installed_at FROM eval_lab_delivery_failure_policy WHERE id`).Scan(&s.FailureEvidenceSince); err != nil {
		return report, err
	}
	args := []any{f.Window.From, f.Window.AsOf, user, f.Window.Until, f.Channel, f.Scope, f.Status, f.AlertID}
	if err := tx.QueryRow(ctx, `WITH `+evalLabAuditDeliveryQuota+`
 SELECT count(*), min(d.created_at) FILTER (WHERE d.status='pending'),
        count(*) FILTER (WHERE d.status='pending'), count(*) FILTER (WHERE d.status='leased'),
        count(*) FILTER (WHERE d.status='pending' AND d.attempt_count>0 AND d.next_attempt_at<=$2),
        count(*) FILTER (WHERE d.status='leased' AND d.lease_until<=$2),
        count(*) FILTER (WHERE d.status='accepted'), count(*) FILTER (WHERE d.status='failed'),
        count(*) FILTER (WHERE d.status='suppressed'),
        count(*) FILTER (WHERE COALESCE(q.reserved,0)>=10
          AND ((d.status='pending' AND d.next_attempt_at<=$2) OR (d.status='leased' AND d.lease_until<=$2))),
        count(*) FILTER (WHERE d.status='pending' AND COALESCE(q.reserved,0)<10
          AND d.next_attempt_at<=$2::timestamptz-interval '15 minutes'
          AND ((d.channel='email' AND $9::boolean) OR (d.channel='push' AND $10::boolean))
          AND `+evalLabDeliveryAlertActive+`)
 FROM eval_lab_alert_deliveries d LEFT JOIN quota q ON d.channel=q.channel
 WHERE `+evalLabAuditDeliveryFilter, append(args, s.EmailEnabledAt != nil, s.PushEnabledAt != nil)...).
		Scan(&s.Total, &s.OldestPendingAt, &s.PendingCount, &s.LeasedCount, &s.DueRetryCount,
			&s.ExpiredLeaseCount, &s.AcceptedCount, &s.FailedCount, &s.SuppressedCount,
			&s.QuotaBlockedCount, &s.OverduePendingCount); err != nil {
		return report, err
	}

	if err := tx.QueryRow(ctx, `WITH `+evalLabDeliveryCandidates+`
 SELECT count(*), count(*) FILTER (WHERE d.id IS NULL),
        count(*) FILTER (WHERE d.id IS NULL AND c.observed_at <= $2::timestamptz-interval '15 minutes')
 FROM candidates c
 LEFT JOIN eval_lab_alert_deliveries d ON d.user_id=c.user_id AND d.scope=c.scope AND d.alert_id=c.alert_id
   AND d.channel=c.channel AND d.created_at<=$2
 WHERE c.user_id=$3::uuid AND c.observed_at>=$1 AND c.observed_at<$4
   AND ($5::text='' OR c.channel=$5) AND ($6::text='' OR c.scope=$6)
   AND (NULLIF($7::text,'') IS NULL OR c.alert_id=NULLIF($7,'')::uuid)`,
		f.Window.From, f.Window.AsOf, user, f.Window.Until, f.Channel, f.Scope, f.AlertID).
		Scan(&s.EligibleCount, &s.MissingEligibleCount, &s.OverdueMissingCount); err != nil {
		return report, err
	}

	// Channel evidence keeps window-specific work counts and acceptance since the
	// instrumentation migration. A successful provider response is the only
	// evidence of acceptance, including when the job has subsequently gone idle.
	for _, channel := range []EvalLabAuditDeliveryChannel{{Channel: "email", EnabledAt: s.EmailEnabledAt}, {Channel: "push", EnabledAt: s.PushEnabledAt}} {
		if f.Channel != "" && f.Channel != channel.Channel {
			continue
		}
		channelArgs := append([]any(nil), args...)
		channelArgs[4] = channel.Channel
		// A later provider acceptance supersedes historical terminal failures for
		// this channel. The instrumentation boundary preserves uncertainty about
		// older failures, and re-enabling begins a new delivery lifecycle.
		if err := tx.QueryRow(ctx, `SELECT max(accepted_at),count(*) FILTER (WHERE accepted_at >= $4) FROM eval_lab_alert_deliveries
   WHERE user_id=$1::uuid AND channel=$2 AND status='accepted' AND accepted_at<=$3`, user, channel.Channel, f.Window.AsOf, s.FailureEvidenceSince).Scan(&channel.LastAcceptedAt, &channel.AcceptedSinceFixCount); err != nil {
			return report, err
		}
		boundary := latestDeliveryTime(s.FailureEvidenceSince, channel.EnabledAt, channel.LastAcceptedAt)
		channelArgs = append(channelArgs, boundary)
		if err := tx.QueryRow(ctx, `WITH `+evalLabAuditDeliveryQuota+`
   SELECT count(*) FILTER (WHERE d.status='pending'),
    count(*) FILTER (WHERE d.status='pending' AND d.attempt_count>0),
    count(*) FILTER (WHERE d.status='leased'),
    count(*) FILTER (WHERE d.status='accepted'),
    count(*) FILTER (WHERE d.status='failed'),
    count(*) FILTER (WHERE d.status='failed' AND COALESCE(d.terminal_reason,d.failure_code)='attempts_exhausted'),
    count(*) FILTER (WHERE d.status='failed' AND d.terminal_reason='configuration_stop'),
    count(*) FILTER (WHERE d.status='suppressed'),
    count(*) FILTER (WHERE COALESCE(q.reserved,0)>=10 AND ((d.status='pending' AND d.next_attempt_at<=$2) OR (d.status='leased' AND d.lease_until<=$2))),
    count(*) FILTER (WHERE d.status='failed' AND COALESCE(d.last_failure_at,d.updated_at) < $9)
   FROM eval_lab_alert_deliveries d LEFT JOIN quota q ON d.channel=q.channel WHERE `+evalLabAuditDeliveryFilter, channelArgs...).Scan(
			&channel.PendingCount, &channel.RetryPendingCount, &channel.LeasedCount, &channel.AcceptedCount, &channel.FailedCount, &channel.ExhaustedCount,
			&channel.ConfigurationStoppedCount, &channel.SuppressedCount, &channel.QuotaBlockedCount, &channel.HistoricalFailureCount); err != nil {
			return report, err
		}
		// The current channel state is evaluated across its lifecycle, independent
		// of the requested history window and history filters.
		if err := tx.QueryRow(ctx, `WITH quota AS (
			SELECT count(*) AS reserved FROM eval_lab_alert_deliveries WHERE user_id=$1 AND channel=$2 AND
			((status='accepted' AND accepted_at<=$3 AND (accepted_at AT TIME ZONE 'Asia/Tokyo')::date=($3::timestamptz AT TIME ZONE 'Asia/Tokyo')::date)
			OR (status='leased' AND lease_until>$3))
		), current_work AS (
			SELECT d.*, COALESCE(d.last_failure_at,d.updated_at)>=$4 AND COALESCE(d.last_failure_at,d.updated_at)<=$3 AS recent_failure,
				(d.status IN ('pending','leased') AND d.created_at>=coalesce($5::timestamptz,d.created_at)) AS outstanding
			FROM eval_lab_alert_deliveries d WHERE d.user_id=$1 AND d.channel=$2 AND d.created_at<=$3
		)
		SELECT count(*) FILTER (WHERE status='failed' AND recent_failure),
			count(*) FILTER (WHERE status='failed' AND recent_failure AND COALESCE(terminal_reason,failure_code)='attempts_exhausted'),
			count(*) FILTER (WHERE status='failed' AND recent_failure AND terminal_reason='configuration_stop'),
			count(*) FILTER (WHERE status='suppressed' AND updated_at>=$4 AND updated_at<=$3),
			count(*) FILTER (WHERE outstanding AND status='pending'), count(*) FILTER (WHERE outstanding AND status='pending' AND attempt_count>0),
			count(*) FILTER (WHERE outstanding AND status='leased'),
			count(*) FILTER (WHERE outstanding AND (SELECT reserved FROM quota)>=10 AND ((status='pending' AND next_attempt_at<=$3) OR (status='leased' AND lease_until<=$3))),
			max(last_failure_at) FILTER (WHERE last_failure_at<=$3),
			count(*) FILTER (WHERE created_at>=coalesce($5::timestamptz,created_at))
		FROM current_work`, user, channel.Channel, f.Window.AsOf, boundary, channel.EnabledAt).Scan(&channel.CurrentFailureCount, &channel.CurrentExhaustedCount, &channel.CurrentConfigurationStoppedCount, &channel.CurrentSuppressedCount,
			&channel.CurrentPendingCount, &channel.CurrentRetryPendingCount, &channel.CurrentLeasedCount, &channel.CurrentQuotaBlockedCount, &channel.LastFailureAt, &channel.LifecycleDeliveryCount); err != nil {
			return report, err
		}
		if err := tx.QueryRow(ctx, `WITH `+evalLabDeliveryCandidates+`
   SELECT count(*),count(*) FILTER (WHERE d.id IS NULL) FROM candidates c
   LEFT JOIN eval_lab_alert_deliveries d ON d.user_id=c.user_id AND d.scope=c.scope AND d.alert_id=c.alert_id AND d.channel=c.channel AND d.created_at<=$2
   WHERE c.user_id=$3::uuid AND c.observed_at>=$1 AND c.observed_at<$4 AND c.channel=$5 AND ($6::text='' OR c.scope=$6)
   AND (NULLIF($7::text,'') IS NULL OR c.alert_id=NULLIF($7,'')::uuid)`,
			f.Window.From, f.Window.AsOf, user, f.Window.Until, channel.Channel, f.Scope, f.AlertID).Scan(&channel.EligibleCount, &channel.MissingEligibleCount); err != nil {
			return report, err
		}
		if err := tx.QueryRow(ctx, `WITH `+evalLabDeliveryCandidates+`
			SELECT count(*),count(*) FILTER (WHERE d.id IS NULL) FROM candidates c
			LEFT JOIN eval_lab_alert_deliveries d ON d.user_id=c.user_id AND d.scope=c.scope AND d.alert_id=c.alert_id AND d.channel=c.channel AND d.created_at<=$2
			WHERE c.user_id=$1::uuid AND c.channel=$3`, user, f.Window.AsOf, channel.Channel).Scan(&channel.CurrentEligibleCount, &channel.CurrentMissingEligibleCount); err != nil {
			return report, err
		}
		channel.CurrentStatus = evalLabDeliveryChannelStatus(channel)
		channel.Status = channel.CurrentStatus
		s.Channels = append(s.Channels, channel)
	}

	reasons, err := tx.Query(ctx, `SELECT d.status,d.failure_code,
 COALESCE(d.last_failure_code,CASE WHEN d.status='failed' OR d.failure_code='provider_transient' THEN 'unknown' END) cause,
 COALESCE(d.terminal_reason,CASE WHEN d.failure_code='attempts_exhausted' THEN 'attempts_exhausted' WHEN d.status='failed' THEN 'unknown' WHEN d.status='suppressed' THEN d.failure_code END) terminal,
 count(*) FROM eval_lab_alert_deliveries d
 WHERE `+evalLabAuditDeliveryFilter+` AND (d.status IN ('failed','suppressed') OR d.last_failure_code IS NOT NULL)
 GROUP BY d.status,d.failure_code,cause,terminal ORDER BY d.status,d.failure_code,cause,terminal`, args...)
	if err != nil {
		return report, err
	}
	s.Reasons, err = pgx.CollectRows(reasons, func(row pgx.CollectableRow) (reason EvalLabAuditDeliveryReason, err error) {
		err = row.Scan(&reason.Status, &reason.Code, &reason.LastFailureCode, &reason.TerminalReason, &reason.Count)
		return reason, err
	})
	if err != nil {
		return report, err
	}

	rows, err := tx.Query(ctx, `SELECT `+evalLabAuditDeliveryProjection+` FROM eval_lab_alert_deliveries d
 WHERE `+evalLabAuditDeliveryFilter+`
 AND (NULLIF($10::text,'') IS NULL OR (d.created_at,d.id)<($9::timestamptz,NULLIF($10,'')::uuid))
 ORDER BY d.created_at DESC,d.id DESC LIMIT $11`, append(args, f.AfterCreatedAt, f.AfterID, limit+1)...)
	if err != nil {
		return report, err
	}
	report.Entries, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry EvalLabAuditDelivery, err error) {
		err = row.Scan(&entry.ID, &entry.AlertID, &entry.Scope, &entry.Channel, &entry.Status,
			&entry.AttemptCount, &entry.FirstClaimedAt, &entry.NextAttemptAt, &entry.LeaseUntil,
			&entry.AcceptedAt, &entry.CreatedAt, &entry.UpdatedAt, &entry.FailureCode, &entry.LastFailureCode, &entry.TerminalReason, &entry.FirstFailureAt, &entry.LastFailureAt, &entry.Retryable, &entry.FailureStage, &entry.ProviderHTTPStatus)
		return entry, err
	})
	if err != nil {
		return report, err
	}
	if len(report.Entries) > limit {
		report.Entries = report.Entries[:limit]
		report.Truncated = true
	}
	return report, tx.Commit(ctx)
}

func evalLabDeliveryChannelStatus(c EvalLabAuditDeliveryChannel) string {
	switch {
	case c.EnabledAt == nil:
		return "disabled"
	case c.CurrentConfigurationStoppedCount > 0:
		return "configuration_stop"
	case c.CurrentExhaustedCount > 0:
		return "attempts_exhausted"
	case c.CurrentFailureCount > 0:
		return "failed"
	case c.CurrentQuotaBlockedCount > 0:
		return "daily_quota"
	case c.CurrentRetryPendingCount > 0:
		return "retry_pending"
	case c.CurrentPendingCount > 0 || c.CurrentMissingEligibleCount > 0 || c.CurrentLeasedCount > 0:
		return "pending"
	case c.CurrentSuppressedCount > 0:
		return "suppressed"
	case c.AcceptedSinceFixCount > 0 && c.LastAcceptedAt != nil && !c.LastAcceptedAt.Before(*c.EnabledAt):
		return "provider_accepted"
	case c.CurrentEligibleCount == 0 && c.LifecycleDeliveryCount == 0:
		return "no_target"
	default:
		return "no_success_since_fix"
	}
}

func latestDeliveryTime(times ...*time.Time) time.Time {
	var latest time.Time
	for _, candidate := range times {
		if candidate != nil && candidate.After(latest) {
			latest = *candidate
		}
	}
	return latest
}
