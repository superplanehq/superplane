ALTER TABLE cursor_connections
    ADD COLUMN grok_models_used_percent double precision CHECK (grok_models_used_percent BETWEEN 0 AND 100),
    ADD COLUMN other_models_used_percent double precision CHECK (other_models_used_percent BETWEEN 0 AND 100);
