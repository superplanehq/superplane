ALTER TABLE workspace_usage_events ADD COLUMN unattributed_cursor_compute boolean NOT NULL DEFAULT false;

-- The frozen component takes precedence after a model-source switch.
CREATE FUNCTION public.is_cursor_usage_execution(run_id uuid, execution_id uuid, node_id text) RETURNS boolean
    LANGUAGE sql STABLE
AS $$
    SELECT COALESCE((
        SELECT CASE
            WHEN NULLIF(btrim(execution.metadata->>'frozenComponent'), '') IS NOT NULL
                THEN btrim(execution.metadata->>'frozenComponent') = 'runnerCursor'
            ELSE version.nodes @> jsonb_build_array(jsonb_build_object(
                'id', $3, 'type', 'component', 'ref', jsonb_build_object('component', jsonb_build_object('name', 'runnerCursor'))
            ))
        END
        FROM public.workflow_runs AS run
        JOIN public.workflow_versions AS version ON version.id = run.version_id AND version.workflow_id = run.workflow_id
        LEFT JOIN public.workflow_node_executions AS execution
          ON execution.id = $2 AND execution.run_id = run.id AND execution.node_id = $3
        WHERE run.id = $1
    ), false);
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

    IF NEW.usage_kind = 'compute' AND NEW.funding_member_id IS NULL THEN
        NEW.unattributed_cursor_compute := public.is_cursor_usage_execution(NEW.canvas_run_id, NEW.node_execution_id, NEW.node_id);
    END IF;
    RETURN NEW;
END;
$$;
