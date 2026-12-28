DROP INDEX sso_identity_sessions_active_session;

CREATE INDEX sso_identity_sessions_active_session
    ON sso_identity_sessions (connection_id, idp_session_id, created_at DESC)
    WHERE revoked_at IS NULL;
