BEGIN;

ALTER TABLE factory_planning_sessions DROP CONSTRAINT factory_planning_sessions_kind_check;
ALTER TABLE factory_planning_sessions ADD CONSTRAINT factory_planning_sessions_kind_check
  CHECK (kind IN ('task_creation', 'work_order_analysis', 'custom_automation', 'task_assistant'));

CREATE UNIQUE INDEX idx_factory_planning_sessions_task_assistant
  ON factory_planning_sessions (organization_id, factory_id, draft_work_order_id)
  WHERE kind = 'task_assistant';

COMMIT;
