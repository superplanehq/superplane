CREATE INDEX CONCURRENTLY IF NOT EXISTS workspace_usage_events_hosted_model_time
    ON workspace_usage_events (occurred_at)
    WHERE usage_kind = 'model' AND funding_source = 'hosted';
