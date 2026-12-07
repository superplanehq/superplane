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
    base.maximum_sequence + numbered.position,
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
JOIN LATERAL (
    SELECT COALESCE(MAX(existing.sequence), 0) AS maximum_sequence
    FROM task_chat_messages AS existing
    WHERE existing.chat_id = chat.id
      AND existing.source_message_id IS NULL
) AS base ON true
ON CONFLICT (chat_id, source_message_id) WHERE source_message_id IS NOT NULL DO NOTHING;
