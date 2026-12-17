-- Databases from the earlier connection branch can skip the 20261217210409 schema migration.
CREATE OR REPLACE FUNCTION public.cursor_usage_funding_member(execution_id uuid, metadata jsonb) RETURNS uuid
    LANGUAGE sql STABLE
AS $$
    SELECT COALESCE(
        CASE WHEN $2->>'cursorFundingOwnerId' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
             THEN NULLIF(($2->>'cursorFundingOwnerId')::uuid, '00000000-0000-0000-0000-000000000000') END,
        (SELECT lease.owner_user_id
         FROM public.factory_cursor_run_leases AS lease
         WHERE lease.execution_id = $1
           AND lease.task_id = CASE WHEN $2->>'runner_broker_task_id' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
                                    THEN ($2->>'runner_broker_task_id')::uuid END)
    );
$$;

CREATE OR REPLACE FUNCTION public.snapshot_cursor_usage_funding_member() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    SELECT public.cursor_usage_funding_member(execution.id, execution.metadata)
    INTO NEW.funding_member_id
    FROM public.workflow_node_executions AS execution
    WHERE execution.id = NEW.node_execution_id
      AND execution.run_id = NEW.canvas_run_id;
    RETURN NEW;
END;
$$;

-- Cleanup can delete the lease before an old worker writes its usage.
CREATE OR REPLACE FUNCTION public.preserve_cursor_lease_funding_member() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    UPDATE public.workflow_node_executions
    SET metadata = jsonb_set(metadata, '{cursorFundingOwnerId}', to_jsonb(OLD.owner_user_id))
    WHERE id = OLD.execution_id
      AND metadata->>'runner_broker_task_id' = OLD.task_id::text
      AND ((metadata->>'cursorFundingOwnerId' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
            AND metadata->>'cursorFundingOwnerId' <> '00000000-0000-0000-0000-000000000000') IS NOT TRUE);
    RETURN OLD;
END;
$$;

CREATE OR REPLACE TRIGGER preserve_cursor_lease_funding_member
BEFORE DELETE ON public.factory_cursor_run_leases
FOR EACH ROW EXECUTE FUNCTION public.preserve_cursor_lease_funding_member();
