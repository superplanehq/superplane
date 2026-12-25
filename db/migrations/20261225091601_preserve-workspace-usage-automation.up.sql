-- Keep historical attribution after run and automation cleanup.
ALTER TABLE workspace_usage_events ADD COLUMN automation_id uuid;
