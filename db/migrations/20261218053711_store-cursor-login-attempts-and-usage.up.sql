ALTER TABLE cursor_connections
    ADD COLUMN grok_models_used_percent double precision CHECK (grok_models_used_percent BETWEEN 0 AND 100),
    ADD COLUMN other_models_used_percent double precision CHECK (other_models_used_percent BETWEEN 0 AND 100),
    ADD COLUMN model_usage_observed_at timestamp with time zone;

CREATE TABLE cursor_login_attempt_ids (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    attempt_id uuid NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (organization_id, owner_user_id, attempt_id)
);

CREATE INDEX cursor_login_attempt_ids_owner_idx ON cursor_login_attempt_ids (owner_user_id);
