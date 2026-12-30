CREATE TABLE IF NOT EXISTS github_app_manifest_attempts (
  integration_id uuid PRIMARY KEY REFERENCES app_installations(id) ON DELETE CASCADE,
  account_id uuid NOT NULL,
  creation_state text NOT NULL,
  expires_at timestamptz NOT NULL,
  claim_token uuid,
  claim_until timestamptz
);
