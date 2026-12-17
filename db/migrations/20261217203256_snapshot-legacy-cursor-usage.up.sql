-- Install this before the data backfill so old workers can keep writing usage.
CREATE OR REPLACE FUNCTION public.snapshot_cursor_usage_funding_member() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    SELECT (execution.metadata->>'cursorFundingOwnerId')::uuid
    INTO NEW.funding_member_id
    FROM public.workflow_node_executions AS execution
    WHERE execution.id = NEW.node_execution_id
      AND execution.run_id = NEW.canvas_run_id
      AND execution.metadata->>'cursorFundingOwnerId' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
      AND execution.metadata->>'cursorFundingOwnerId' <> '00000000-0000-0000-0000-000000000000';
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER snapshot_cursor_usage_funding_member
BEFORE INSERT ON public.workspace_usage_events
FOR EACH ROW
WHEN (NEW.funding_member_id IS NULL AND (NEW.provider = 'cursor' OR NEW.usage_kind = 'compute'))
EXECUTE FUNCTION public.snapshot_cursor_usage_funding_member();
