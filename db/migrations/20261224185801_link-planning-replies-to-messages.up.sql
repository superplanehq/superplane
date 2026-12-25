ALTER TABLE factory_planning_sessions
  ADD COLUMN wait_message_id uuid,
  ADD COLUMN turn_message_id uuid;

ALTER TABLE factory_planning_session_messages
  ADD COLUMN in_reply_to_message_id uuid;
