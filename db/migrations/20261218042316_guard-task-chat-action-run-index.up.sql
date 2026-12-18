-- Databases that already applied v2 must build the guarded expression separately.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_chat_messages_action_run_v3
    ON public.task_chat_messages ((CASE
        WHEN data->>'run_id' ~ '^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$'
        THEN (data->>'run_id')::uuid
    END))
    WHERE kind = 'action'
      AND data->>'state' IN ('running', 'queued');
