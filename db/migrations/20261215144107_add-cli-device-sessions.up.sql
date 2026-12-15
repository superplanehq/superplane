CREATE TABLE cli_device_sessions (
    id uuid PRIMARY KEY,
    device_hash text NOT NULL UNIQUE,
    user_code text NOT NULL,
    failed_code_attempts integer NOT NULL DEFAULT 0 CHECK (failed_code_attempts BETWEEN 0 AND 5),
    state text NOT NULL CHECK (state IN ('pending', 'approved', 'denied', 'cancelled', 'redeemed', 'revoked')),
    started_from text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    next_poll_at timestamp with time zone,
    poll_interval_seconds integer NOT NULL,
    account_id uuid REFERENCES accounts(id) ON DELETE CASCADE,
    user_id uuid REFERENCES users(id) ON DELETE CASCADE,
    organization_id uuid REFERENCES organizations(id) ON DELETE CASCADE,
    password_version text NOT NULL DEFAULT '',
    sso text NOT NULL DEFAULT '',
    token_hash text UNIQUE,
    session_started_at timestamp with time zone,
    session_expires_at timestamp with time zone,
    CHECK ((user_id IS NULL) = (organization_id IS NULL)),
    CHECK (state NOT IN ('approved', 'redeemed') OR (
        account_id IS NOT NULL AND user_id IS NOT NULL AND organization_id IS NOT NULL AND session_started_at IS NOT NULL
    ))
);

CREATE INDEX idx_cli_device_sessions_start_rate ON cli_device_sessions (started_from, created_at);
CREATE INDEX idx_cli_device_sessions_expiry ON cli_device_sessions (COALESCE(session_expires_at, expires_at), id);
CREATE INDEX idx_cli_device_sessions_account_id ON cli_device_sessions (account_id);
CREATE INDEX idx_cli_device_sessions_user_id ON cli_device_sessions (user_id);
CREATE INDEX idx_cli_device_sessions_organization_id ON cli_device_sessions (organization_id);
