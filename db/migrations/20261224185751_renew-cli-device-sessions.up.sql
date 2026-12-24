ALTER TABLE cli_device_sessions
  ADD COLUMN renewable boolean NOT NULL DEFAULT false,
  ADD COLUMN refresh_token_hash text UNIQUE,
  ADD COLUMN refresh_token_expires_at timestamptz,
  ADD CONSTRAINT cli_device_sessions_refresh_pair CHECK ((refresh_token_hash IS NULL) = (refresh_token_expires_at IS NULL));

DROP INDEX idx_cli_device_sessions_expiry;
CREATE INDEX idx_cli_device_sessions_expiry ON cli_device_sessions
  (COALESCE(refresh_token_expires_at, session_expires_at, expires_at), id);

CREATE TABLE cli_refresh_tokens (
  hash text PRIMARY KEY,
  session_id uuid NOT NULL REFERENCES cli_device_sessions(id) ON DELETE CASCADE,
  access_hash text NOT NULL UNIQUE,
  retain_until timestamptz NOT NULL,
  retry_until timestamptz,
  next_access_hash text,
  next_refresh_hash text
);

CREATE INDEX idx_cli_refresh_tokens_session ON cli_refresh_tokens (session_id);
CREATE INDEX idx_cli_refresh_tokens_expiry ON cli_refresh_tokens (GREATEST(retain_until, retry_until), hash);
