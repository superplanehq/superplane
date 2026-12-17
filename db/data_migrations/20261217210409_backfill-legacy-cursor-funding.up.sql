-- Revisit usage written before the insert trigger, including rows skipped
-- by the original backfill because only the lease recorded the member.
-- If lease cleanup already removed that evidence, leave the member unknown.
WITH known AS MATERIALIZED (
    SELECT usage.id, public.cursor_usage_funding_member(execution.id, execution.metadata) AS member_id
    FROM public.workspace_usage_events AS usage
    JOIN public.workflow_node_executions AS execution
      ON execution.id = usage.node_execution_id AND execution.run_id = usage.canvas_run_id
    WHERE usage.funding_member_id IS NULL
      AND (usage.provider = 'cursor' OR usage.usage_kind = 'compute')
      AND execution.metadata ?| ARRAY['cursorFundingOwnerId', 'runner_broker_task_id']
)
UPDATE public.workspace_usage_events AS usage
SET funding_member_id = known.member_id
FROM known
WHERE usage.id = known.id
  AND usage.funding_member_id IS NULL
  AND known.member_id IS NOT NULL;
