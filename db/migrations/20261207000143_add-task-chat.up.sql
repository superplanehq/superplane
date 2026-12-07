CREATE TABLE IF NOT EXISTS task_chats (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    state text DEFAULT 'idle' NOT NULL,
    canvas_id uuid,
    canvas_run_id uuid,
    wait_state text DEFAULT '' NOT NULL,
    wait_kind text DEFAULT '' NOT NULL,
    wait_message_id uuid,
    heartbeat_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT task_chats_pkey PRIMARY KEY (id)
);

ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS organization_id uuid;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS factory_id uuid;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS work_order_id uuid;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS state text DEFAULT 'idle';
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS canvas_id uuid;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS canvas_run_id uuid;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS wait_state text DEFAULT '';
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS wait_kind text DEFAULT '';
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS wait_message_id uuid;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS heartbeat_at timestamp with time zone;
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS created_at timestamp with time zone DEFAULT now();
ALTER TABLE task_chats ADD COLUMN IF NOT EXISTS updated_at timestamp with time zone DEFAULT now();

CREATE UNIQUE INDEX IF NOT EXISTS task_chats_work_order_id_key ON task_chats (work_order_id);
CREATE INDEX IF NOT EXISTS task_chats_factory_id_idx ON task_chats (factory_id);

CREATE TABLE IF NOT EXISTS task_chat_messages (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    chat_id uuid NOT NULL,
    sequence bigint NOT NULL,
    kind text NOT NULL,
    author_user_id uuid,
    author_run_id uuid,
    text text DEFAULT '' NOT NULL,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    delivered boolean DEFAULT false NOT NULL,
    source_message_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT task_chat_messages_pkey PRIMARY KEY (id)
);

ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS chat_id uuid;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS sequence bigint;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS kind text;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS author_user_id uuid;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS author_run_id uuid;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS text text DEFAULT '';
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS data jsonb DEFAULT '{}'::jsonb;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS delivered boolean DEFAULT false;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS source_message_id uuid;
ALTER TABLE task_chat_messages ADD COLUMN IF NOT EXISTS created_at timestamp with time zone DEFAULT now();

CREATE UNIQUE INDEX IF NOT EXISTS task_chat_messages_chat_sequence_key ON task_chat_messages (chat_id, sequence);
CREATE UNIQUE INDEX IF NOT EXISTS task_chat_messages_source_key ON task_chat_messages (chat_id, source_message_id) WHERE source_message_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS task_chat_messages_chat_created_idx ON task_chat_messages (chat_id, created_at, id);

CREATE TABLE IF NOT EXISTS task_chat_attachments (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    message_id uuid NOT NULL,
    file_id uuid NOT NULL,
    filename text DEFAULT '' NOT NULL,
    content_type text DEFAULT '' NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT task_chat_attachments_pkey PRIMARY KEY (id)
);

ALTER TABLE task_chat_attachments ADD COLUMN IF NOT EXISTS message_id uuid;
ALTER TABLE task_chat_attachments ADD COLUMN IF NOT EXISTS file_id uuid;
ALTER TABLE task_chat_attachments ADD COLUMN IF NOT EXISTS filename text DEFAULT '';
ALTER TABLE task_chat_attachments ADD COLUMN IF NOT EXISTS content_type text DEFAULT '';
ALTER TABLE task_chat_attachments ADD COLUMN IF NOT EXISTS created_at timestamp with time zone DEFAULT now();

CREATE INDEX IF NOT EXISTS task_chat_attachments_message_id_idx ON task_chat_attachments (message_id);

CREATE TABLE IF NOT EXISTS task_chat_run_requests (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    chat_id uuid NOT NULL,
    request_id text NOT NULL,
    payload_hash text NOT NULL,
    automation_id text DEFAULT '' NOT NULL,
    canvas_id uuid,
    run_id uuid,
    instructions text DEFAULT '' NOT NULL,
    revision jsonb,
    acting_user_id uuid,
    origin_message_id uuid,
    action_message_id uuid,
    status text DEFAULT '' NOT NULL,
    result jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT task_chat_run_requests_pkey PRIMARY KEY (id)
);

ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS chat_id uuid;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS request_id text;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS payload_hash text;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS automation_id text DEFAULT '';
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS canvas_id uuid;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS run_id uuid;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS instructions text DEFAULT '';
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS revision jsonb;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS acting_user_id uuid;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS origin_message_id uuid;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS action_message_id uuid;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS status text DEFAULT '';
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS result jsonb DEFAULT '{}'::jsonb;
ALTER TABLE task_chat_run_requests ADD COLUMN IF NOT EXISTS created_at timestamp with time zone DEFAULT now();

CREATE UNIQUE INDEX IF NOT EXISTS task_chat_run_requests_chat_request_key ON task_chat_run_requests (chat_id, request_id);
CREATE INDEX IF NOT EXISTS task_chat_run_requests_run_id_idx ON task_chat_run_requests (run_id) WHERE run_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS factory_work_order_artifact_versions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    artifact_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    version bigint NOT NULL,
    run_id uuid,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT factory_work_order_artifact_versions_pkey PRIMARY KEY (id)
);

ALTER TABLE factory_work_order_artifact_versions ADD COLUMN IF NOT EXISTS artifact_id uuid;
ALTER TABLE factory_work_order_artifact_versions ADD COLUMN IF NOT EXISTS work_order_id uuid;
ALTER TABLE factory_work_order_artifact_versions ADD COLUMN IF NOT EXISTS version bigint;
ALTER TABLE factory_work_order_artifact_versions ADD COLUMN IF NOT EXISTS run_id uuid;
ALTER TABLE factory_work_order_artifact_versions ADD COLUMN IF NOT EXISTS data jsonb DEFAULT '{}'::jsonb;
ALTER TABLE factory_work_order_artifact_versions ADD COLUMN IF NOT EXISTS created_at timestamp with time zone DEFAULT now();

CREATE UNIQUE INDEX IF NOT EXISTS factory_work_order_artifact_versions_artifact_version_key
    ON factory_work_order_artifact_versions (artifact_id, version);
CREATE INDEX IF NOT EXISTS factory_work_order_artifact_versions_run_id_idx
    ON factory_work_order_artifact_versions (run_id) WHERE run_id IS NOT NULL;

ALTER TABLE factories ADD COLUMN IF NOT EXISTS assistant jsonb;
ALTER TABLE factories ADD COLUMN IF NOT EXISTS assistant_canvas_id uuid;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'task_chats_pkey' AND conrelid = 'task_chats'::regclass
    ) THEN
        ALTER TABLE task_chats ADD CONSTRAINT task_chats_pkey PRIMARY KEY (id);
    END IF;
END $$;
