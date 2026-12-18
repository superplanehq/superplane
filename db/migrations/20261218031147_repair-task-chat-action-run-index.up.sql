-- A retry of the original concurrent build can skip an invalid index.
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
