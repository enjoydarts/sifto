CREATE TABLE pixovue_integration_tokens (
  user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  last_four TEXT NOT NULL CHECK (length(last_four) = 4),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
