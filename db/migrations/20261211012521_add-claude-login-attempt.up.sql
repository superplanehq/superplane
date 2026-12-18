ALTER TABLE public.factory_claude_connections
    ADD COLUMN login_attempt integer DEFAULT 0 NOT NULL;
