-- Copy known members while their execution metadata still exists.
UPDATE workspace_usage_events AS usage
SET funding_member_id = (execution.metadata->>'cursorFundingOwnerId')::uuid
FROM workflow_node_executions AS execution
WHERE execution.id = usage.node_execution_id
  AND execution.run_id = usage.canvas_run_id
  AND execution.metadata->>'cursorFundingOwnerId' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
  AND execution.metadata->>'cursorFundingOwnerId' <> '00000000-0000-0000-0000-000000000000'
  AND (usage.provider = 'cursor' OR usage.usage_kind = 'compute')
  AND usage.funding_member_id IS NULL;
