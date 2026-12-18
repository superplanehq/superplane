-- Replace an invalid index left by a previous concurrent build. Build the
-- replacement in the same transaction so an interruption cannot leave it invalid.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('public.idx_task_chat_messages_action_run') AND NOT indisvalid
    ) THEN
        DROP INDEX public.idx_task_chat_messages_action_run;
    END IF;
END;
$$;

CREATE INDEX IF NOT EXISTS idx_task_chat_messages_action_run
    ON public.task_chat_messages (((data->>'run_id')::uuid))
    WHERE kind = 'action'
      AND data->>'state' IN ('running', 'queued')
      AND data->>'run_id' ~ '^[0-9a-fA-F-]{36}$';
