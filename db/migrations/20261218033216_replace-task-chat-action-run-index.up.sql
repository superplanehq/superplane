CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_chat_messages_action_run_v2
    ON public.task_chat_messages (((data->>'run_id')::uuid))
    WHERE kind = 'action'
      AND data->>'state' IN ('running', 'queued')
      AND data->>'run_id' ~ '^[0-9a-fA-F-]{36}$';
