-- One Claude subscription connection per member and organization. The token
-- from `claude setup-token` is encrypted with the connection ID as AAD. Usage
-- windows and available models are the last snapshot read from Anthropic.
CREATE TABLE factory_claude_connections (
    id uuid DEFAULT uuid_generate_v4() NOT NULL PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status character varying(32) NOT NULL,
    resume_status character varying(32) DEFAULT '' NOT NULL,
    login_generation bigint DEFAULT 0 NOT NULL,
    login_task_id uuid,
    login_started_at timestamp with time zone,
    authorize_url text DEFAULT '' NOT NULL,
    login_error text DEFAULT '' NOT NULL,
    code_ciphertext bytea,
    code_submitted_at timestamp with time zone,
    token_ciphertext bytea,
    credential_version bigint DEFAULT 0 NOT NULL,
    account_label text DEFAULT '' NOT NULL,
    connected_at timestamp with time zone,
    expires_at timestamp with time zone,
    usage_windows jsonb DEFAULT '[]'::jsonb NOT NULL,
    usage_observed_at timestamp with time zone,
    available_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT factory_claude_connections_organization_owner_key UNIQUE (organization_id, owner_user_id),
    CONSTRAINT factory_claude_connections_status_check CHECK (status IN ('pending', 'ready', 'reconnect_required', 'disconnected')),
    CONSTRAINT factory_claude_connections_version_check CHECK (login_generation >= 0 AND credential_version >= 0)
);

CREATE INDEX factory_claude_connections_owner_idx ON factory_claude_connections (owner_user_id);
