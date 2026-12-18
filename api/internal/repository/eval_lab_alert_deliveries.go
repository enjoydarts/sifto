package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EvalLabAlertChannelSettings records opt-in time per channel. A nil timestamp
// means disabled; setting a channel back to enabled establishes a new cutoff.
type EvalLabAlertChannelSettings struct {
	UserID         string     `json:"user_id"`
	EmailEnabledAt *time.Time `json:"email_enabled_at,omitempty"`
	PushEnabledAt  *time.Time `json:"push_enabled_at,omitempty"`
}

// EvalLabAlertDelivery contains only a typed, redacted alert snapshot. Recipient
// addresses are resolved in a separate just-in-time method and never persisted.
type EvalLabAlertDelivery struct {
	ID                     string          `json:"id"`
	UserID                 string          `json:"user_id"`
	Scope                  string          `json:"scope"`
	AlertID                string          `json:"alert_id"`
	Channel                string          `json:"channel"`
	ProviderIdempotencyKey string          `json:"-"`
	Snapshot               json.RawMessage `json:"snapshot"`
	AttemptCount           int             `json:"attempt_count"`
	FirstClaimedAt         *time.Time      `json:"first_claimed_at,omitempty"`
	LeaseToken             string          `json:"-"`
	LeaseUntil             time.Time       `json:"-"`
	Status                 string          `json:"status"`
	FailureCode            *string         `json:"failure_code,omitempty"`
	AcceptedAt             *time.Time      `json:"accepted_at,omitempty"`
	LastFailureCode        *string         `json:"last_failure_code"`
	TerminalReason         *string         `json:"terminal_reason"`
	FirstFailureAt         *time.Time      `json:"first_failure_at"`
	LastFailureAt          *time.Time      `json:"last_failure_at"`
	Retryable              *bool           `json:"retryable"`
	FailureStage           *string         `json:"failure_stage"`
	ProviderHTTPStatus     *int            `json:"provider_http_status"`
}

type EvalLabDeliveryOutcome struct {
	Accepted           bool
	Retry              bool
	ProviderReference  string
	FailureCode        string // fixed safe codes only
	RetryAfter         time.Duration
	ProviderHTTPStatus *int
	Skipped            bool
}

// SafeEvalLabDeliveryFailure ensures unknown provider error strings cannot reach
// the log, outbox or job observation. Stage is derived from a closed vocabulary.
func SafeEvalLabDeliveryFailure(code string) (string, string) {
	switch code {
	case "app_url_unavailable", "channel_unavailable":
		return code, "configuration"
	case "recipient_lookup_failed":
		return code, "recipient"
	case "invalid_delivery":
		return code, "payload"
	case "provider_rate_limited", "provider_unavailable", "provider_authentication", "provider_rejected", "provider_timeout", "invalid_provider_response":
		return code, "provider"
	default:
		return "unknown", "unknown"
	}
}

type EvalLabAlertDeliveryRepo struct{ db *pgxpool.Pool }

func NewEvalLabAlertDeliveryRepo(db *pgxpool.Pool) *EvalLabAlertDeliveryRepo {
	return &EvalLabAlertDeliveryRepo{db: db}
}

func (r *EvalLabAlertDeliveryRepo) GetEvalLabAlertChannelSettings(ctx context.Context, userID string) (EvalLabAlertChannelSettings, error) {
	var s EvalLabAlertChannelSettings
	s.UserID = userID
	err := r.db.QueryRow(ctx, `SELECT email_enabled_at,push_enabled_at FROM eval_lab_alert_channel_settings WHERE user_id=$1::uuid`, userID).Scan(&s.EmailEnabledAt, &s.PushEnabledAt)
	if err == pgx.ErrNoRows {
		return s, nil
	}
	return s, err
}

// SetEvalLabAlertChannel enables/disables exactly one channel. Disabling also
// suppresses queued work. Re-enabling uses now() as a fresh history cutoff.
func (r *EvalLabAlertDeliveryRepo) SetEvalLabAlertChannel(ctx context.Context, userID, channel string, enabled bool) (EvalLabAlertChannelSettings, error) {
	if channel != "email" && channel != "push" {
		return EvalLabAlertChannelSettings{}, pgx.ErrNoRows
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return EvalLabAlertChannelSettings{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO eval_lab_alert_channel_settings(user_id) VALUES($1::uuid) ON CONFLICT DO NOTHING`, userID); err != nil {
		return EvalLabAlertChannelSettings{}, err
	}
	col := "email_enabled_at"
	if channel == "push" {
		col = "push_enabled_at"
	}
	// The column name is selected from a closed allowlist above. DB time and
	// COALESCE make repeated opt-in writes idempotent under concurrent requests.
	if _, err = tx.Exec(ctx, `UPDATE eval_lab_alert_channel_settings SET `+col+`=CASE WHEN $2 THEN COALESCE(`+col+`,now()) ELSE NULL END,updated_at=now() WHERE user_id=$1::uuid`, userID, enabled); err != nil {
		return EvalLabAlertChannelSettings{}, err
	}
	if !enabled {
		if _, err = tx.Exec(ctx, `UPDATE eval_lab_alert_deliveries SET status='suppressed',lease_token=NULL,lease_until=NULL,failure_code='disabled',terminal_reason='disabled',updated_at=now() WHERE user_id=$1::uuid AND channel=$2 AND status IN ('pending','leased')`, userID, channel); err != nil {
			return EvalLabAlertChannelSettings{}, err
		}
	}
	var s EvalLabAlertChannelSettings
	s.UserID = userID
	if err = tx.QueryRow(ctx, `SELECT email_enabled_at,push_enabled_at FROM eval_lab_alert_channel_settings WHERE user_id=$1::uuid`, userID).Scan(&s.EmailEnabledAt, &s.PushEnabledAt); err != nil {
		return s, err
	}
	return s, tx.Commit(ctx)
}

// Both discovery and audit use the same active-incident, severity and opt-in rules.
// $2 is the observation cutoff.
const evalLabDeliveryCandidates = `sources AS (
 SELECT a.user_id,'golden_drift'::text scope,a.id alert_id,a.first_detected_at observed_at,
        jsonb_build_object('severity',a.severity,'metric',a.metric_key,'reason_code',a.reason_code,
          'provider',r.plan->'manifest'->>'provider','model',r.plan->'manifest'->>'requested_model',
          'observed_date',r.scheduled_for,'observed_value',CASE WHEN jsonb_typeof(a.evidence->'observed_value')='number' THEN a.evidence->'observed_value' END,
          'baseline_value',a.evidence->'baseline_value','delta',a.evidence->'delta',
          'sample_count',a.evidence->'sample_count','baseline_start',a.evidence->'baseline_start',
          'baseline_end',a.evidence->'baseline_end','baseline_id',a.baseline_id) snapshot
 FROM eval_drift_alerts a JOIN eval_runs r ON r.id=a.run_id WHERE a.status IN ('open','acknowledged') AND a.severity IN ('warning','critical')
 UNION ALL
 SELECT c.user_id,'production_change_point',c.id,c.detected_at,
        jsonb_build_object('severity',COALESCE(c.evidence_snapshot->>'severity',CASE WHEN abs(c.delta_pp)>=20 THEN 'critical' ELSE 'warning' END),
          'metric',c.metric_key,'reason_code',COALESCE(c.evidence_snapshot->>'reason_code',c.metric_key),
          'provider',d.provider,'model',d.model_id,
          'observed_date',COALESCE((c.evidence_snapshot->>'observed_local_date')::date,c.suspected_start_day),
          'metric_unit',c.evidence_snapshot->'metric_unit',
          'observed_value',COALESCE(to_jsonb(c.post_rate),c.evidence_snapshot->'current_logs_per_100_articles'),
          'baseline_value',COALESCE(to_jsonb(c.pre_rate),c.evidence_snapshot->'baseline_logs_per_100_articles'),
          'delta',COALESCE(to_jsonb(c.delta_pp),c.evidence_snapshot->'delta_logs_per_100_articles'),'sample_count',c.sample_count,
          'baseline_start',b.period_start,'baseline_end',b.period_end,'series_key',c.series_key)
 FROM eval_change_points c LEFT JOIN eval_daily_signals d ON d.id=c.signal_day_id AND d.user_id=c.user_id
 LEFT JOIN eval_production_baselines b ON b.id=c.baseline_id AND b.user_id=c.user_id
 WHERE c.state IN ('open','acknowledged') AND COALESCE(c.evidence_snapshot->>'severity',CASE WHEN abs(c.delta_pp)>=20 THEN 'critical' ELSE 'warning' END) IN ('warning','critical')
 UNION ALL
 SELECT a.user_id,'article_task_cost',a.id,a.created_at,
        jsonb_build_object('severity',a.severity,'metric',a.purpose||' · '||a.metric_key,'reason_code',a.reason_code,
          'observed_date',COALESCE((a.evidence->>'observed_day')::date,a.last_seen_day),'observed_value',a.evidence->'value',
          'baseline_value',a.evidence->'baseline_value','delta',a.evidence->'delta_pct',
          'sample_count',a.evidence->'articles','baseline_start',b.period_start,
          'baseline_end',b.period_end,'purpose',a.purpose)
 FROM eval_article_task_cost_alerts a JOIN eval_article_task_cost_baselines b ON b.id=a.baseline_id WHERE a.status='open' AND a.severity IN ('warning','critical')
), candidates AS (
 SELECT s.*,ch.channel FROM sources s JOIN eval_lab_alert_channel_settings st ON st.user_id=s.user_id
 CROSS JOIN LATERAL (VALUES ('email'::text,st.email_enabled_at),('push'::text,st.push_enabled_at)) ch(channel,enabled_at)
 WHERE ch.enabled_at IS NOT NULL AND s.observed_at BETWEEN ch.enabled_at AND $2::timestamptz
)`

const discoverEvalLabAlertDeliveriesSQL = `WITH ` + evalLabDeliveryCandidates + `, eligible AS (
 SELECT s.* FROM candidates s
 WHERE NOT EXISTS (SELECT 1 FROM eval_lab_alert_deliveries d WHERE d.user_id=s.user_id AND d.scope=s.scope AND d.alert_id=s.alert_id AND d.channel=s.channel)
 ORDER BY (s.snapshot->>'severity'='critical') DESC,s.observed_at,s.alert_id LIMIT $1
)
INSERT INTO eval_lab_alert_deliveries(user_id,scope,alert_id,channel,snapshot,next_attempt_at)
SELECT user_id,scope,alert_id,channel,snapshot,$2 FROM eligible
ON CONFLICT(user_id,scope,alert_id,channel) DO NOTHING`

// DiscoverEvalLabAlertDeliveries inserts one delivery per enabled channel and
// fresh active incident. Immutable snapshots prevent content drift across retries.
func (r *EvalLabAlertDeliveryRepo) DiscoverEvalLabAlertDeliveries(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	res, err := r.db.Exec(ctx, discoverEvalLabAlertDeliveriesSQL, limit, now)
	if err != nil {
		return 0, err
	}
	return int(res.RowsAffected()), nil
}

// DiscoverEvalLabAlertDeliveriesByUser counts only inserts, excluding rows
// already queued by another invocation.
func (r *EvalLabAlertDeliveryRepo) DiscoverEvalLabAlertDeliveriesByUser(ctx context.Context, now time.Time, limit int) (map[string]int, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := r.db.Query(ctx, discoverEvalLabAlertDeliveriesSQL+" RETURNING user_id::text", limit, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			return nil, err
		}
		counts[userID]++
	}
	return counts, rows.Err()
}

const evalLabDeliveryAlertActive = `(
 (d.scope='golden_drift' AND EXISTS(SELECT 1 FROM eval_drift_alerts a WHERE a.id=d.alert_id AND a.user_id=d.user_id AND a.status IN ('open','acknowledged') AND a.severity IN ('warning','critical'))) OR
 (d.scope='production_change_point' AND EXISTS(SELECT 1 FROM eval_change_points a WHERE a.id=d.alert_id AND a.user_id=d.user_id AND a.state IN ('open','acknowledged'))) OR
 (d.scope='article_task_cost' AND EXISTS(SELECT 1 FROM eval_article_task_cost_alerts a WHERE a.id=d.alert_id AND a.user_id=d.user_id AND a.status='open' AND a.severity IN ('warning','critical'))))`

// ClaimEvalLabAlertDeliveries uses SKIP LOCKED for parallel workers and reclaims
// expired leases. Delivery payload data is immutable and contains no PII.
func (r *EvalLabAlertDeliveryRepo) ClaimEvalLabAlertDeliveries(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]EvalLabAlertDelivery, error) {
	return r.ClaimEvalLabAlertDeliveriesObserved(ctx, now, lease, limit, nil)
}

// ClaimEvalLabAlertDeliveriesObserved optionally reports rows changed by the
// outbox cleanup that precedes a claim, after each write completes.
func (r *EvalLabAlertDeliveryRepo) ClaimEvalLabAlertDeliveriesObserved(ctx context.Context, now time.Time, lease time.Duration, limit int, cleanup func(map[string]int, string)) ([]EvalLabAlertDelivery, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if lease <= 0 || lease > 5*time.Minute {
		lease = 2 * time.Minute
	}
	update := func(sql string, failed bool) error {
		if cleanup == nil {
			_, err := r.db.Exec(ctx, sql, now)
			return err
		}
		rows, err := r.db.Query(ctx, "WITH updated AS ("+sql+" RETURNING d.user_id,d.last_failure_code) SELECT user_id::text,COALESCE(last_failure_code,'unknown'),count(*) FROM updated GROUP BY user_id,last_failure_code", now)
		if err != nil {
			return err
		}
		defer rows.Close()
		byCode := make(map[string]map[string]int)
		for rows.Next() {
			var userID, code string
			var count int
			if err := rows.Scan(&userID, &code, &count); err != nil {
				return err
			}
			if !failed {
				code = ""
			}
			if byCode[code] == nil {
				byCode[code] = make(map[string]int)
			}
			byCode[code][userID] += count
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for code, counts := range byCode {
			cleanup(counts, code)
		}
		return nil
	}
	if err := update(`UPDATE eval_lab_alert_deliveries d SET status='failed',lease_token=NULL,lease_until=NULL,failure_code='attempts_exhausted',terminal_reason='attempts_exhausted',last_failure_code=COALESCE(last_failure_code,'unknown'),failure_stage=COALESCE(failure_stage,'unknown'),updated_at=now() WHERE (status='pending' OR (status='leased' AND lease_until<=$1)) AND (attempt_count>=4 OR first_claimed_at <= $1-interval '23 hours')`, true); err != nil {
		return nil, err
	}
	if err := update(`UPDATE eval_lab_alert_deliveries d SET status='suppressed',lease_token=NULL,lease_until=NULL,failure_code='disabled',terminal_reason='alert_inactive',updated_at=now()
	WHERE (status='pending' OR (status='leased' AND lease_until<=$1)) AND NOT `+evalLabDeliveryAlertActive, false); err != nil {
		return nil, err
	}
	if err := update(`UPDATE eval_lab_alert_deliveries d SET status='suppressed',lease_token=NULL,lease_until=NULL,failure_code='recipient_unavailable',terminal_reason='recipient_unavailable',updated_at=now()
		FROM users u WHERE u.id=d.user_id AND (d.status='pending' OR (d.status='leased' AND d.lease_until<=$1))
		AND (btrim(u.email)='' OR (u.email_verified_at IS NULL AND NOT EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id=u.id AND i.provider='clerk' AND lower(i.email)=lower(u.email)))
		OR (d.recipient_fingerprint IS NOT NULL AND d.recipient_fingerprint<>encode(digest(lower(btrim(u.email)),'sha256'),'hex')))`, false); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `WITH locked AS (
 SELECT d.id,d.user_id,d.channel,d.next_attempt_at,d.created_at,(d.snapshot->>'severity'='critical') AS critical,
   quota.reserved
 FROM eval_lab_alert_deliveries d
 JOIN eval_lab_alert_channel_settings st ON st.user_id=d.user_id
 JOIN users u ON u.id=d.user_id
 CROSS JOIN LATERAL (
   SELECT count(*) AS reserved FROM eval_lab_alert_deliveries sent WHERE sent.user_id=d.user_id AND sent.channel=d.channel
   AND ((sent.status='accepted' AND (sent.accepted_at AT TIME ZONE 'Asia/Tokyo')::date=($1::timestamptz AT TIME ZONE 'Asia/Tokyo')::date)
        OR (sent.status='leased' AND sent.lease_until>$1))
 ) quota
 WHERE ((d.status='pending' AND d.next_attempt_at<=$1) OR (d.status='leased' AND d.lease_until<=$1))
   AND d.attempt_count<4
   AND ((d.channel='email' AND st.email_enabled_at IS NOT NULL) OR (d.channel='push' AND st.push_enabled_at IS NOT NULL))
   AND u.email IS NOT NULL AND btrim(u.email)<>''
   AND (u.email_verified_at IS NOT NULL OR EXISTS (SELECT 1 FROM user_identities ui WHERE ui.user_id=u.id AND ui.provider='clerk' AND lower(ui.email)=lower(u.email)))
   AND (d.recipient_fingerprint IS NULL OR d.recipient_fingerprint=encode(digest(lower(btrim(u.email)),'sha256'),'hex'))
   AND `+evalLabDeliveryAlertActive+`
   AND quota.reserved<10
 ORDER BY critical DESC,d.next_attempt_at,d.created_at,d.id LIMIT $2 FOR UPDATE OF d,st SKIP LOCKED
), ranked AS (
 SELECT l.*,row_number() OVER (PARTITION BY l.user_id,l.channel ORDER BY l.critical DESC,l.next_attempt_at,l.created_at,l.id) AS batch_row
 FROM locked l
), candidate AS (
 SELECT r.id FROM ranked r WHERE r.batch_row+r.reserved<=10
), claimed AS (
 UPDATE eval_lab_alert_deliveries d SET status='leased',lease_token=gen_random_uuid(),lease_until=$1+($3 * interval '1 millisecond'),
   attempt_count=attempt_count+1,first_claimed_at=COALESCE(first_claimed_at,$1),
   recipient_fingerprint=COALESCE(d.recipient_fingerprint,(SELECT encode(digest(lower(btrim(u.email)),'sha256'),'hex') FROM users u WHERE u.id=d.user_id)),updated_at=now()
 FROM candidate c WHERE d.id=c.id RETURNING d.*
) SELECT c.id::text,c.user_id::text,c.scope,c.alert_id::text,c.channel,c.provider_idempotency_key::text,c.snapshot,
 c.attempt_count,c.first_claimed_at,c.lease_token::text,c.lease_until
 FROM claimed c JOIN users u ON u.id=c.user_id`, now, limit, int64(lease/time.Millisecond))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EvalLabAlertDelivery{}
	for rows.Next() {
		var d EvalLabAlertDelivery
		if err = rows.Scan(&d.ID, &d.UserID, &d.Scope, &d.AlertID, &d.Channel, &d.ProviderIdempotencyKey, &d.Snapshot, &d.AttemptCount, &d.FirstClaimedAt, &d.LeaseToken, &d.LeaseUntil); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// FinalizeEvalLabAlertDelivery is lease-token guarded so a stale worker cannot
// overwrite the result of a later lease. Transient failures use capped retries.
func (r *EvalLabAlertDeliveryRepo) FinalizeEvalLabAlertDelivery(ctx context.Context, id, token string, o EvalLabDeliveryOutcome) error {
	status := "failed"
	next := time.Now().UTC()
	legacyCode, terminalReason := "", ""
	cause, stage := "", ""
	var retryable *bool
	var httpStatus *int
	switch {
	case o.Skipped:
		status = "suppressed"
		switch o.FailureCode {
		case "recipient_unavailable", "administrator_access_required", "push_subscription_missing", "disabled":
			legacyCode, terminalReason = o.FailureCode, o.FailureCode
		default:
			legacyCode, terminalReason = "disabled", "unknown"
		}
	case o.Accepted:
		status = "accepted"
	default:
		cause, stage = SafeEvalLabDeliveryFailure(o.FailureCode)
		retryable = &o.Retry
		if o.ProviderHTTPStatus != nil && *o.ProviderHTTPStatus >= 100 && *o.ProviderHTTPStatus <= 599 && stage == "provider" {
			httpStatus = o.ProviderHTTPStatus
		}
		legacyCode, terminalReason = "provider_rejected", "provider_rejected"
		switch cause {
		case "provider_authentication", "channel_unavailable", "app_url_unavailable":
			terminalReason = "configuration_stop"
		case "invalid_delivery":
			terminalReason = "invalid_delivery"
		case "unknown":
			terminalReason = "unknown"
		}
		if o.Retry {
			status, legacyCode, terminalReason = "pending", "provider_transient", ""
			next = next.Add(max(4*time.Minute, o.RetryAfter))
		}
	}
	result, err := r.db.Exec(ctx, `UPDATE eval_lab_alert_deliveries SET
 status=CASE WHEN $3='pending' AND (attempt_count>=4 OR $6>=first_claimed_at+interval '23 hours') THEN 'failed' ELSE $3 END,
 lease_token=NULL,lease_until=NULL,
 provider_reference=CASE WHEN $3='accepted' THEN NULLIF($4,'') END,
 failure_code=CASE WHEN $3='pending' AND (attempt_count>=4 OR $6>=first_claimed_at+interval '23 hours') THEN 'attempts_exhausted' ELSE NULLIF($5,'') END,
 terminal_reason=CASE WHEN $3='pending' AND (attempt_count>=4 OR $6>=first_claimed_at+interval '23 hours') THEN 'attempts_exhausted' ELSE NULLIF($7,'') END,
 last_failure_code=COALESCE(NULLIF($8,''),last_failure_code),
 first_failure_at=CASE WHEN $8<>'' THEN COALESCE(first_failure_at,now()) ELSE first_failure_at END,
 last_failure_at=CASE WHEN $8<>'' THEN now() ELSE last_failure_at END,
 retryable=CASE WHEN $8<>'' THEN $9 ELSE retryable END,
 failure_stage=COALESCE(NULLIF($10,''),failure_stage),
 provider_http_status=CASE WHEN $8<>'' THEN $11 ELSE provider_http_status END,
 accepted_at=CASE WHEN $3='accepted' THEN now() ELSE accepted_at END,
 next_attempt_at=$6,updated_at=now() WHERE id=$1::uuid AND lease_token=$2::uuid AND status='leased'`, id, token, status, o.ProviderReference, legacyCode, next, terminalReason, cause, retryable, stage, httpStatus)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// EvalLabAlertDeliveryRecipient resolves the current verified address immediately
// before each send and enforces the email fingerprint captured on first claim.
// The returned verified address can be used by both Email and the Push alias
// provider. It is read immediately before sending and is never persisted.
func (r *EvalLabAlertDeliveryRepo) EvalLabAlertDeliveryRecipient(ctx context.Context, id, leaseToken string) (string, error) {
	var email *string
	err := r.db.QueryRow(ctx, `UPDATE eval_lab_alert_deliveries d
 SET recipient_fingerprint=COALESCE(d.recipient_fingerprint,encode(digest(lower(btrim(u.email)),'sha256'),'hex'))
 FROM users u,eval_lab_alert_channel_settings st
 WHERE d.id=$1::uuid AND d.lease_token=$2::uuid AND d.status='leased' AND d.lease_until>now() AND d.first_claimed_at>now()-interval '23 hours' AND u.id=d.user_id AND st.user_id=d.user_id
 AND ((d.channel='email' AND st.email_enabled_at IS NOT NULL AND u.email IS NOT NULL AND btrim(u.email)<>'' AND
      (u.email_verified_at IS NOT NULL OR EXISTS(SELECT 1 FROM user_identities ui WHERE ui.user_id=u.id AND ui.provider='clerk' AND lower(ui.email)=lower(u.email))) AND
      (d.recipient_fingerprint IS NULL OR d.recipient_fingerprint=encode(digest(lower(btrim(u.email)),'sha256'),'hex')))
   OR (d.channel='push' AND st.push_enabled_at IS NOT NULL AND u.email IS NOT NULL AND btrim(u.email)<>'' AND
       (u.email_verified_at IS NOT NULL OR EXISTS(SELECT 1 FROM user_identities ui WHERE ui.user_id=u.id AND ui.provider='clerk' AND lower(ui.email)=lower(u.email))) AND
       (d.recipient_fingerprint IS NULL OR d.recipient_fingerprint=encode(digest(lower(btrim(u.email)),'sha256'),'hex'))))
 AND (SELECT count(*) FROM eval_lab_alert_deliveries sent WHERE sent.user_id=d.user_id AND sent.channel=d.channel AND sent.status='accepted' AND (sent.accepted_at AT TIME ZONE 'Asia/Tokyo')::date=(now() AT TIME ZONE 'Asia/Tokyo')::date)<10
 AND `+evalLabDeliveryAlertActive+`
 RETURNING lower(btrim(u.email))`, id, leaseToken).Scan(&email)
	if err != nil {
		return "", err
	}
	if email == nil {
		return "", nil
	}
	return *email, nil
}

func (r *EvalLabAlertDeliveryRepo) ListEvalLabAlertDeliveries(ctx context.Context, userID string, limit int) ([]EvalLabAlertDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `SELECT id::text,user_id::text,scope,alert_id::text,channel,provider_idempotency_key::text,snapshot,attempt_count,first_claimed_at,status,failure_code,accepted_at,last_failure_code,terminal_reason,first_failure_at,last_failure_at,retryable,failure_stage,provider_http_status FROM eval_lab_alert_deliveries WHERE user_id=$1::uuid ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EvalLabAlertDelivery{}
	for rows.Next() {
		var d EvalLabAlertDelivery
		if err = rows.Scan(&d.ID, &d.UserID, &d.Scope, &d.AlertID, &d.Channel, &d.ProviderIdempotencyKey, &d.Snapshot, &d.AttemptCount, &d.FirstClaimedAt, &d.Status, &d.FailureCode, &d.AcceptedAt, &d.LastFailureCode, &d.TerminalReason, &d.FirstFailureAt, &d.LastFailureAt, &d.Retryable, &d.FailureStage, &d.ProviderHTTPStatus); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
