CREATE TABLE cursor_connections (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    attempt_id UUID NOT NULL,
    login_url TEXT NOT NULL DEFAULT '',
    key_ciphertext BYTEA,
    expires_at TIMESTAMPTZ NOT NULL
);
