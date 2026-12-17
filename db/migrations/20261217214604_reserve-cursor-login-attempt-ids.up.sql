CREATE TABLE IF NOT EXISTS cursor_login_attempt_ids (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    attempt_id uuid NOT NULL,
    PRIMARY KEY (organization_id, owner_user_id, attempt_id)
);

CREATE INDEX IF NOT EXISTS cursor_login_attempt_ids_owner_idx ON cursor_login_attempt_ids (owner_user_id);
