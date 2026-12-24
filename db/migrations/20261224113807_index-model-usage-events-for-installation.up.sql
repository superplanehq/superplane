CREATE INDEX CONCURRENTLY idx_workspace_usage_events_model_occurred
    ON workspace_usage_events (occurred_at DESC, id DESC)
    WHERE usage_kind = 'model';
