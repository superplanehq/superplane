INSERT INTO task_chats (
    id, organization_id, factory_id, work_order_id, state, created_at, updated_at
)
SELECT
    public.uuid_generate_v4(),
    session.organization_id,
    session.factory_id,
    session.draft_work_order_id,
    'idle',
    session.created_at,
    session.updated_at
FROM factory_planning_sessions AS session
WHERE session.draft_work_order_id IS NOT NULL
  AND session.kind = 'work_order_analysis'
ON CONFLICT (work_order_id) DO NOTHING;

INSERT INTO task_chat_messages (
    id,
    chat_id,
    sequence,
    kind,
    author_user_id,
    text,
    data,
    delivered,
    source_message_id,
    created_at
)
SELECT
    public.uuid_generate_v4(),
    chat.id,
    -numbered.position,
    CASE numbered.role WHEN 'user' THEN 'user' ELSE 'assistant' END,
    numbered.user_id,
    numbered.text,
    jsonb_build_object('source', 'planning_session', 'role', numbered.role),
    true,
    numbered.id,
    numbered.created_at
FROM (
    SELECT
        message.id,
        message.session_id,
        message.role,
        message.text,
        message.user_id,
        message.created_at,
        session.draft_work_order_id,
        ROW_NUMBER() OVER (
            PARTITION BY session.draft_work_order_id
            ORDER BY message.created_at, message.id
        ) AS position
    FROM factory_planning_session_messages AS message
    JOIN factory_planning_sessions AS session ON session.id = message.session_id
    WHERE session.draft_work_order_id IS NOT NULL
      AND session.kind = 'work_order_analysis'
      AND message.role IN ('user', 'agent', 'plan')
) AS numbered
JOIN task_chats AS chat ON chat.work_order_id = numbered.draft_work_order_id
ON CONFLICT (chat_id, source_message_id) WHERE source_message_id IS NOT NULL AND data->>'source' = 'planning_session' DO NOTHING;

CREATE TEMP TABLE task_chat_sequence_plan ON COMMIT DROP AS
SELECT
    message.id,
    ROW_NUMBER() OVER (
        PARTITION BY message.chat_id
        ORDER BY
            CASE WHEN message.data->>'source' = 'planning_session' THEN 0 ELSE 1 END,
            CASE WHEN message.data->>'source' = 'planning_session' THEN message.created_at END,
            CASE WHEN message.data->>'source' = 'planning_session' THEN message.source_message_id END,
            message.sequence,
            message.id
    ) AS next_sequence
FROM task_chat_messages AS message
WHERE message.chat_id IN (
    SELECT chat_id FROM task_chat_messages WHERE data->>'source' = 'planning_session'
);

UPDATE task_chat_messages AS message
SET sequence = -plan.next_sequence
FROM task_chat_sequence_plan AS plan
WHERE message.id = plan.id;

UPDATE task_chat_messages AS message
SET sequence = plan.next_sequence
FROM task_chat_sequence_plan AS plan
WHERE message.id = plan.id;
