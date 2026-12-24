-- Per-check evidence. Aggregate job observations cannot prove that each
-- eligible detector ran, especially when a successful check emits no alert.
CREATE TABLE eval_detector_check_receipts (
  id bigserial PRIMARY KEY,
  receipt_key text NOT NULL UNIQUE,
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  target_day date NOT NULL,
  detector_kind text NOT NULL,
  series_key text NOT NULL,
  signal_day_id uuid REFERENCES eval_daily_signals(id) ON DELETE SET NULL,
  signal_revision integer NOT NULL DEFAULT 0,
  baseline_id uuid,
  rule_version text NOT NULL,
  status text NOT NULL CHECK (status IN ('success','skipped','failed')),
  reason text,
  alert_emitted boolean NOT NULL DEFAULT false,
  attempt integer NOT NULL DEFAULT 1 CHECK (attempt > 0),
  started_at timestamptz NOT NULL,
  completed_at timestamptz NOT NULL,
  first_success_at timestamptz,
  first_alert_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX eval_detector_check_receipts_lookup_idx
  ON eval_detector_check_receipts(user_id,target_day,detector_kind,status);
CREATE INDEX eval_detector_check_receipts_retention_idx
  ON eval_detector_check_receipts(completed_at);
