DO $migration$
BEGIN
    -- Qualify the indexed table consistently in pg_get_indexdef.
    SET LOCAL search_path TO pg_catalog;

    IF to_regclass('public.idx_task_chat_messages_action_run_v3') IS NULL AND EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('public.idx_task_chat_messages_action_run_v2')
          AND indisvalid
          AND pg_get_indexdef(indexrelid) = $definition$CREATE INDEX idx_task_chat_messages_action_run_v2 ON public.task_chat_messages USING btree ((
CASE
    WHEN ((data ->> 'run_id'::text) ~ '^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$'::text) THEN ((data ->> 'run_id'::text))::uuid
    ELSE NULL::uuid
END)) WHERE ((kind = 'action'::text) AND ((data ->> 'state'::text) = ANY (ARRAY['running'::text, 'queued'::text])))$definition$
    ) THEN
        ALTER INDEX public.idx_task_chat_messages_action_run_v2 RENAME TO idx_task_chat_messages_action_run_v3;
    END IF;
END;
$migration$;
