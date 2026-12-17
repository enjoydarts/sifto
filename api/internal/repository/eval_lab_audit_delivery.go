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
	ID             string     `json:"-"`
	AlertID        string     `json:"alert_id"`
	Scope          string     `json:"scope"`
	Channel        string     `json:"channel"`
	Status         string     `json:"status"`
	AttemptCount   int        `json:"attempt_count"`
	FirstClaimedAt *time.Time `json:"first_claimed_at"`
	NextAttemptAt  time.Time  `json:"next_attempt_at"`
	LeaseUntil     *time.Time `json:"lease_until"`
	AcceptedAt     *time.Time `json:"accepted_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	FailureCode    *string    `json:"failure_code"`
}

type EvalLabAuditDeliveryReason struct {
	Status string  `json:"status"`
	Code   *string `json:"failure_code"`
	Count  int     `json:"count"`
}

type EvalLabAuditDeliverySummary struct {
	EmailEnabledAt       *time.Time                   `json:"email_enabled_at"`
	PushEnabledAt        *time.Time                   `json:"push_enabled_at"`
	OldestPendingAt      *time.Time                   `json:"oldest_pending_at"`
	Total                int                          `json:"total"`
	EligibleCount        int                          `json:"eligible_count"`
	MissingEligibleCount int                          `json:"missing_eligible_count"`
	OverdueMissingCount  int                          `json:"overdue_missing_count"`
	OverduePendingCount  int                          `json:"overdue_pending_count"`
	PendingCount         int                          `json:"pending_count"`
	LeasedCount          int                          `json:"leased_count"`
	DueRetryCount        int                          `json:"due_retry_count"`
	ExpiredLeaseCount    int                          `json:"expired_lease_count"`
	AcceptedCount        int                          `json:"provider_accepted_count"`
	FailedCount          int                          `json:"failed_count"`
	SuppressedCount      int                          `json:"suppressed_count"`
	QuotaBlockedCount    int                          `json:"quota_blocked_count"`
	Reasons              []EvalLabAuditDeliveryReason `json:"reasons"`
}

type EvalLabAuditDeliveryReport struct {
	Summary   EvalLabAuditDeliverySummary `json:"summary"`
	Entries   []EvalLabAuditDelivery      `json:"entries"`
	Truncated bool                        `json:"truncated"`
}

const evalLabAuditDeliveryProjection = `d.id::text, d.alert_id::text, d.scope, d.channel,
 d.status, d.attempt_count, d.first_claimed_at, d.next_attempt_at, d.lease_until,
 d.accepted_at, d.created_at, d.updated_at, d.failure_code`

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
		Summary: EvalLabAuditDeliverySummary{Reasons: []EvalLabAuditDeliveryReason{}},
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

	reasons, err := tx.Query(ctx, `SELECT d.status, d.failure_code, count(*) FROM eval_lab_alert_deliveries d
 WHERE `+evalLabAuditDeliveryFilter+` AND d.status IN ('failed','suppressed')
 GROUP BY d.status,d.failure_code ORDER BY d.status,d.failure_code`, args...)
	if err != nil {
		return report, err
	}
	s.Reasons, err = pgx.CollectRows(reasons, func(row pgx.CollectableRow) (reason EvalLabAuditDeliveryReason, err error) {
		err = row.Scan(&reason.Status, &reason.Code, &reason.Count)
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
			&entry.AcceptedAt, &entry.CreatedAt, &entry.UpdatedAt, &entry.FailureCode)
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
