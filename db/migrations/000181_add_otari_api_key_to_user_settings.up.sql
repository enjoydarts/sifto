ALTER TABLE user_settings
  ADD COLUMN IF NOT EXISTS otari_api_key_enc TEXT,
  ADD COLUMN IF NOT EXISTS otari_api_key_last4 TEXT;
