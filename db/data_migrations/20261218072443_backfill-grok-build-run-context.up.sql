UPDATE factory_work_order_executions AS execution
SET requested_cursor_choices = run.factory_context->'cursorChoices'
FROM workflow_runs AS run
WHERE execution.run_id = run.id
  AND execution.requested_cursor_choices IS NULL
  AND jsonb_typeof(run.factory_context->'cursorChoices') = 'object';

-- Analysis sessions have a lasting refinement link. Older Grok Build analysis
-- runs also saved the requested models, even if the session has moved on.
UPDATE factory_work_order_refinement_runs AS refinement
SET planning_session = true
FROM workflow_runs AS run
WHERE refinement.run_id = run.id
  AND (jsonb_typeof(run.factory_context->'cursorChoices') = 'object'
       OR EXISTS (
           SELECT 1 FROM factory_planning_sessions AS session
           WHERE session.canvas_run_id = run.id AND session.kind = 'work_order_analysis'
       ));
