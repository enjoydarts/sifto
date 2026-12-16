-- Opt-in timestamps are also the history cutoff: enabling a channel never replays
-- incidents that were already active before the user enabled it.
CREATE TABLE eval_lab_alert_channel_settings (
  user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  email_enabled_at timestamptz,
  push_enabled_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE eval_lab_alert_deliveries (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope text NOT NULL CHECK (scope IN ('golden_drift','production_change_point','article_task_cost')),
  alert_id uuid NOT NULL,
  channel text NOT NULL CHECK (channel IN ('email','push')),
  -- A deterministic provider idempotency value for retries of this delivery.
  provider_idempotency_key uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
  snapshot jsonb NOT NULL CHECK (jsonb_typeof(snapshot)='object'),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','leased','accepted','suppressed','failed')),
  attempt_count integer NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
  first_claimed_at timestamptz,
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  lease_token uuid,
  lease_until timestamptz,
  provider_reference text,
  -- SHA-256 of the normalized first verified email recipient (never the email itself).
  recipient_fingerprint text,
  failure_code text CHECK (failure_code IS NULL OR failure_code IN ('recipient_unavailable','provider_transient','provider_rejected','attempts_exhausted','disabled','push_subscription_missing','administrator_access_required')),
  accepted_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(user_id,scope,alert_id,channel),
  CHECK ((status='leased') = (lease_token IS NOT NULL AND lease_until IS NOT NULL))
);
CREATE INDEX eval_lab_alert_deliveries_claim_idx
  ON eval_lab_alert_deliveries(status,next_attempt_at,lease_until,created_at);
CREATE INDEX eval_lab_alert_deliveries_user_idx
  ON eval_lab_alert_deliveries(user_id,created_at DESC);
