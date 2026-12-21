ALTER TABLE public.factory_agent_resources
  ADD COLUMN oauth_pending_account_id uuid,
  ADD COLUMN oauth_pending_session_id uuid;
