ALTER TABLE factory_work_order_executions ADD COLUMN requested_cursor_choices jsonb;
ALTER TABLE factory_work_order_refinement_runs ADD COLUMN planning_session boolean NOT NULL DEFAULT false;
ALTER TABLE workspace_usage_events ADD COLUMN funding_member_id uuid;
