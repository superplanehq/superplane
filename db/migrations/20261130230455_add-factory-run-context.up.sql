ALTER TABLE workflow_runs ADD COLUMN IF NOT EXISTS factory_context jsonb;
CREATE INDEX IF NOT EXISTS workflow_runs_factory_stage_history_idx ON workflow_runs
  ((factory_context->>'factoryId'), (factory_context->>'stageKey'), created_at DESC, id DESC)
  WHERE factory_context IS NOT NULL;
CREATE INDEX IF NOT EXISTS workflow_runs_factory_active_idx ON workflow_runs
  ((factory_context->>'factoryId'), (factory_context->>'stageKey'), created_at, id)
  WHERE factory_context IS NOT NULL AND state IN ('pending', 'started', 'cancelling');

-- Dispatch steps retain their execution stage. Do not guess placement for other legacy runs.
UPDATE workflow_runs AS run
SET factory_context = jsonb_build_object(
  'factoryId', execution.factory_id::text,
  'lineId', execution.line_id::text,
  'stageKey', dispatch.steps->execution.step_index->>'stage_key',
  'stageName', COALESCE(dispatch.steps->execution.step_index->>'stage_name', dispatch.steps->execution.step_index->>'stage_key'),
  'automationName', execution.step_name,
  'trigger', 'Unknown'
)
FROM factory_work_order_executions AS execution
JOIN factory_work_order_line_dispatches AS dispatch ON dispatch.id = execution.line_dispatch_id
WHERE execution.run_id = run.id AND run.parent_run_id IS NULL
  AND run.factory_context IS NULL
  AND COALESCE(dispatch.steps->execution.step_index->>'stage_key', '') <> '';
