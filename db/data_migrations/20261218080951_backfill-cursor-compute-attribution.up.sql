-- Identify compute-only Cursor usage even when lease cleanup removed the member.
-- Preserve the classification before retention deletes the run's component evidence.
UPDATE public.workspace_usage_events AS usage
SET unattributed_cursor_compute = true
WHERE usage.usage_kind = 'compute'
  AND usage.funding_member_id IS NULL
  AND NOT usage.unattributed_cursor_compute
  AND public.is_cursor_usage_execution(usage.canvas_run_id, usage.node_execution_id, usage.node_id);
