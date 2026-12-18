ALTER TABLE cursor_connections
    ADD COLUMN IF NOT EXISTS grok_models_used_percent double precision CHECK (grok_models_used_percent BETWEEN 0 AND 100),
    ADD COLUMN IF NOT EXISTS other_models_used_percent double precision CHECK (other_models_used_percent BETWEEN 0 AND 100);
