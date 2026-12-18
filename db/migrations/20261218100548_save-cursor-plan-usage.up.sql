ALTER TABLE cursor_connections
    ADD COLUMN IF NOT EXISTS plan_used_percent double precision CHECK (plan_used_percent BETWEEN 0 AND 100),
    ADD COLUMN IF NOT EXISTS plan_period_end timestamptz,
    ADD COLUMN IF NOT EXISTS usage_observed_at timestamptz,
    ADD COLUMN IF NOT EXISTS usage_credential_version bytea;
