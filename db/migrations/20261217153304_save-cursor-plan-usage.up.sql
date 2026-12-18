ALTER TABLE cursor_connections
    ADD COLUMN plan_used_percent double precision CHECK (plan_used_percent BETWEEN 0 AND 100),
    ADD COLUMN plan_period_end timestamptz,
    ADD COLUMN usage_observed_at timestamptz,
    ADD COLUMN usage_credential_version bytea;
