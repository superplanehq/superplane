ALTER TABLE cursor_connections ADD COLUMN IF NOT EXISTS model_usage_observed_at timestamp with time zone;
