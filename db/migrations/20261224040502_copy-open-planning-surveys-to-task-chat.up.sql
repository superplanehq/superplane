INSERT INTO task_chats (organization_id, factory_id, work_order_id, state, created_at, updated_at)
SELECT session.organization_id, session.factory_id, orders.id, 'idle', session.created_at, session.updated_at
FROM factory_planning_sessions AS session
JOIN factory_work_orders AS orders ON orders.id = session.draft_work_order_id
WHERE session.kind = 'work_order_analysis' AND session.state = 'running'
  AND orders.state = 'draft' AND session.survey_id IS NOT NULL
ON CONFLICT (work_order_id) DO NOTHING;

-- Use the same lock as the regular chat writer before allocating sequences.
SELECT chat.id FROM task_chats AS chat
JOIN factory_planning_sessions AS session ON session.draft_work_order_id = chat.work_order_id
WHERE session.kind = 'work_order_analysis' AND session.state = 'running' AND session.survey_id IS NOT NULL
ORDER BY chat.id FOR UPDATE OF chat;

INSERT INTO task_chat_messages (chat_id, sequence, kind, author_run_id, text, data, delivered, source_message_id, created_at)
SELECT chat.id,
       (SELECT COALESCE(MAX(sequence), 0) + 1 FROM task_chat_messages WHERE chat_id = chat.id),
       'question', session.canvas_run_id, session.survey->'questions'->0->>'prompt',
       jsonb_build_object('source', 'planning_session', 'state', 'open', 'automation_id', session.canvas_id,
                          'automation_name', 'Planning', 'questions', card.questions),
       true, session.survey_id, session.updated_at
FROM factory_planning_sessions AS session
JOIN factory_work_orders AS orders ON orders.id = session.draft_work_order_id
JOIN task_chats AS chat ON chat.work_order_id = orders.id
CROSS JOIN LATERAL (
    SELECT jsonb_agg((question.value - 'options') || jsonb_build_object('options', (
        SELECT jsonb_agg(jsonb_build_object('label', option.value) ORDER BY option.position)
        FROM jsonb_array_elements_text(question.value->'options') WITH ORDINALITY AS option(value, position)
    )) ORDER BY question.position) AS questions
    FROM jsonb_array_elements(session.survey->'questions') WITH ORDINALITY AS question(value, position)
) AS card
WHERE session.kind = 'work_order_analysis' AND session.state = 'running'
  AND orders.state = 'draft' AND session.survey_id IS NOT NULL AND card.questions IS NOT NULL
ON CONFLICT (chat_id, source_message_id) WHERE source_message_id IS NOT NULL AND data->>'source' = 'planning_session' DO NOTHING;
