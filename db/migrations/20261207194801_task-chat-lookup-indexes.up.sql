DROP INDEX IF EXISTS task_chat_messages_source_key;
CREATE UNIQUE INDEX IF NOT EXISTS task_chat_messages_source_key
    ON task_chat_messages (chat_id, source_message_id)
    WHERE source_message_id IS NOT NULL AND data->>'source' = 'planning_session';

CREATE INDEX IF NOT EXISTS task_chat_messages_author_run_id_idx
    ON task_chat_messages (author_run_id)
    WHERE author_run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS task_chat_messages_action_run_idx
    ON task_chat_messages ((data->>'run_id'))
    WHERE kind = 'action';
CREATE INDEX IF NOT EXISTS task_chats_canvas_run_id_idx
    ON task_chats (canvas_run_id)
    WHERE canvas_run_id IS NOT NULL;
