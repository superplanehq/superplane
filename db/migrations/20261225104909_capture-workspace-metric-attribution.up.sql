-- Keep report attribution separate from the billing and task rollups.
ALTER TABLE workspace_usage_events
    ADD COLUMN metric_automation_id uuid,
    ADD COLUMN metric_task_id uuid;
