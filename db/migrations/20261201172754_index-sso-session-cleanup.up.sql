CREATE INDEX IF NOT EXISTS sso_identity_sessions_revoked
    ON sso_identity_sessions (revoked_at)
    WHERE revoked_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS sso_identity_sessions_created_at
    ON sso_identity_sessions (created_at);
