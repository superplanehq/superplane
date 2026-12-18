-- Wait for in-flight legacy inserts and install the forwarding trigger before
-- releasing writers. Older API instances can still accept messages at rollout.
LOCK TABLE factory_planning_session_messages IN SHARE ROW EXCLUSIVE MODE;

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

-- Keep native writers out of the chats whose sequences this migration rewrites.
SELECT chat.id
FROM task_chats AS chat
WHERE EXISTS (
    SELECT 1 FROM factory_planning_sessions AS session
    WHERE session.draft_work_order_id = chat.work_order_id
      AND session.kind = 'work_order_analysis'
) OR EXISTS (
    SELECT 1 FROM task_chat_messages AS message
    WHERE message.chat_id = chat.id AND message.data->>'source' = 'planning_session'
)
ORDER BY chat.id
FOR UPDATE OF chat;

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
    COALESCE((SELECT LEAST(0, MIN(sequence)) FROM task_chat_messages WHERE chat_id = chat.id), 0) - numbered.position,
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
    LEAST(0, MIN(message.sequence) OVER (PARTITION BY message.chat_id)) AS temporary_floor,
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
SET sequence = plan.temporary_floor - plan.next_sequence
FROM task_chat_sequence_plan AS plan
WHERE message.id = plan.id;

CREATE OR REPLACE FUNCTION public.forward_legacy_planning_message_to_task_chat()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    planning_session public.factory_planning_sessions%ROWTYPE;
    target_chat_id uuid;
BEGIN
    IF NEW.role NOT IN ('user', 'agent', 'plan') THEN
        RETURN NEW;
    END IF;

    SELECT * INTO planning_session FROM public.factory_planning_sessions
    WHERE id = NEW.session_id AND kind = 'work_order_analysis' AND draft_work_order_id IS NOT NULL;
    IF NOT FOUND THEN
        RETURN NEW;
    END IF;

    INSERT INTO public.task_chats (organization_id, factory_id, work_order_id, state, created_at, updated_at)
    VALUES (planning_session.organization_id, planning_session.factory_id, planning_session.draft_work_order_id,
        'idle', planning_session.created_at, planning_session.updated_at)
    ON CONFLICT (work_order_id) DO NOTHING;

    -- The regular chat writer also locks the chat before allocating a sequence.
    SELECT id INTO target_chat_id FROM public.task_chats
    WHERE work_order_id = planning_session.draft_work_order_id FOR UPDATE;

    INSERT INTO public.task_chat_messages (chat_id, sequence, kind, author_user_id, text, data, delivered, source_message_id, created_at)
    SELECT target_chat_id, COALESCE(MAX(sequence), 0) + 1, CASE NEW.role WHEN 'user' THEN 'user' ELSE 'assistant' END,
        NEW.user_id, NEW.text, jsonb_build_object('source', 'planning_session', 'role', NEW.role), true, NEW.id, NEW.created_at
    FROM public.task_chat_messages WHERE chat_id = target_chat_id
    ON CONFLICT (chat_id, source_message_id) WHERE source_message_id IS NOT NULL AND data->>'source' = 'planning_session' DO NOTHING;

    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS forward_legacy_planning_message_to_task_chat ON factory_planning_session_messages;
CREATE TRIGGER forward_legacy_planning_message_to_task_chat
AFTER INSERT ON factory_planning_session_messages
FOR EACH ROW EXECUTE FUNCTION public.forward_legacy_planning_message_to_task_chat();

UPDATE task_chat_messages AS message
SET sequence = plan.next_sequence
FROM task_chat_sequence_plan AS plan
WHERE message.id = plan.id;
