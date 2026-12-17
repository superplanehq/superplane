ALTER TABLE cursor_connections
    DROP COLUMN IF EXISTS grok_models_used_percent,
    DROP COLUMN IF EXISTS other_models_used_percent;
