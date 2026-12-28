CREATE TABLE gitlab_oauth_attempts (
    integration_id uuid PRIMARY KEY REFERENCES app_installations(id) ON DELETE CASCADE,
    organization_id uuid NOT NULL,
    account_id uuid NOT NULL,
    session_id uuid NOT NULL,
    state_hash text NOT NULL,
    configuration_hash text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    claimed boolean NOT NULL DEFAULT false
);
