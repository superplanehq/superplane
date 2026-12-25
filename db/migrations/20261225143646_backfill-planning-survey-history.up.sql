INSERT INTO factory_planning_session_messages
  (id, session_id, role, text, delivered, in_reply_to_message_id, created_at)
SELECT survey_id, id, 'survey', survey::text, true,
  (survey->>'in_reply_to_message_id')::uuid, updated_at
FROM factory_planning_sessions
WHERE kind = 'work_order_analysis'
  AND survey_id IS NOT NULL
  AND jsonb_typeof(survey->'questions') = 'array'
  AND survey->'questions' <> '[]'::jsonb
ON CONFLICT (id) DO NOTHING;
