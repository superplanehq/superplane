-- If the replacement build was also interrupted, do not accept an invalid index.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('public.idx_task_chat_messages_action_run') AND indisvalid
    ) THEN
        RAISE EXCEPTION 'The task chat action run index is missing or invalid. Drop any invalid index and retry from migration 20261218031148.';
    END IF;
END;
$$;
