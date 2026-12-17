ALTER TABLE user_settings
  DROP COLUMN IF EXISTS otari_api_key_last4,
  DROP COLUMN IF EXISTS otari_api_key_enc;
