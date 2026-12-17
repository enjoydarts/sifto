CREATE TABLE otari_model_snapshots (
  user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  credential_fingerprint TEXT NOT NULL,
  models JSONB NOT NULL CHECK (jsonb_typeof(models) = 'array'),
  fetched_at TIMESTAMPTZ NOT NULL,
  recent_changes JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(recent_changes) = 'array'),
  changes_detected_at TIMESTAMPTZ
);

CREATE TABLE otari_model_notifications (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  credential_fingerprint TEXT NOT NULL,
  changes JSONB NOT NULL CHECK (jsonb_typeof(changes) = 'array'),
  detected_at TIMESTAMPTZ NOT NULL,
  push_sent_at TIMESTAMPTZ,
  email_sent_at TIMESTAMPTZ
);

CREATE INDEX otari_model_notifications_pending_idx
  ON otari_model_notifications(user_id, detected_at)
  WHERE push_sent_at IS NULL OR email_sent_at IS NULL;
