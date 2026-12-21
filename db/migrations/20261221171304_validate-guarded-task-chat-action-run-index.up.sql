DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('public.idx_task_chat_messages_action_run_v3') AND indisvalid
    ) THEN
        RAISE EXCEPTION 'The guarded task chat action run index is missing or invalid.'
            USING HINT = 'Drop any invalid replacement with DROP INDEX CONCURRENTLY. Run migrate force 20261221171259, then migrate up.';
    END IF;
END;
$$;
