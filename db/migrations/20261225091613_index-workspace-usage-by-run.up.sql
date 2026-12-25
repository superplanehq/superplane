CREATE INDEX CONCURRENTLY idx_workspace_usage_events_canvas_run
    ON workspace_usage_events (canvas_run_id) WHERE factory_id IS NOT NULL;
