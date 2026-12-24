package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

func evalDetectorRuleVersion(kind string, allowance, threshold float64) string {
	return fmt.Sprintf("%s:%g:%g", kind, allowance, threshold)
}

// upsertEvalDetectorCheckReceipt records one completed detector check. Missing
// rows intentionally remain unknown; callers must not synthesize receipts for
// historical data or for checks they did not execute.
func upsertEvalDetectorCheckReceipt(ctx context.Context, tx pgx.Tx, user, day, kind, series string, signalID *string, revision int, baselineID *string, ruleVersion, status, reason string, alert bool, started time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO eval_detector_check_receipts
	 (receipt_key,user_id,target_day,detector_kind,series_key,signal_day_id,signal_revision,baseline_id,rule_version,status,reason,alert_emitted,attempt,started_at,completed_at,first_success_at,first_alert_at)
	 VALUES (md5(jsonb_build_array($1::uuid::text,$2::date::text,$3::text,$4::text,coalesce($5::uuid::text,'-'),$6::int::text,coalesce($7::uuid::text,'-'),$8::text)::text),
	 $1::uuid,$2::date,$3::text,$4::text,$5::uuid,$6::int,$7::uuid,$8::text,$9::text,nullif($10::text,''),$11::boolean,1,$12::timestamptz,now(),CASE WHEN $9::text='success' THEN now() END,CASE WHEN $11::boolean THEN now() END)
	 ON CONFLICT(receipt_key) DO UPDATE SET
	 status=CASE WHEN excluded.status='success' OR eval_detector_check_receipts.status='success' THEN 'success' ELSE excluded.status END,
	 reason=CASE WHEN excluded.status='success' OR eval_detector_check_receipts.status='success' THEN NULL ELSE excluded.reason END,
	 alert_emitted=eval_detector_check_receipts.alert_emitted OR excluded.alert_emitted,
	 first_success_at=coalesce(eval_detector_check_receipts.first_success_at,excluded.first_success_at),
	 first_alert_at=coalesce(eval_detector_check_receipts.first_alert_at,excluded.first_alert_at),
	 attempt=eval_detector_check_receipts.attempt+1,started_at=excluded.started_at,completed_at=excluded.completed_at`,
		user, day, kind, series, signalID, revision, baselineID, ruleVersion, status, reason, alert, started)
	return err
}
