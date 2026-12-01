CREATE TABLE factory_configuration_sources (
    factory_id uuid PRIMARY KEY REFERENCES factories(id) ON DELETE CASCADE,
    organization_id uuid NOT NULL,
    line_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    repository text NOT NULL,
    branch text NOT NULL,
    manifest_path text NOT NULL,
    service_actor_id uuid NOT NULL UNIQUE,
    generation bigint NOT NULL DEFAULT 1,
    enabled boolean NOT NULL DEFAULT false,
    status text NOT NULL DEFAULT 'disabled',
    latest_attempt_id uuid,
    last_attempt_at timestamptz,
    attempted_commit text NOT NULL DEFAULT '',
    successful_commit text NOT NULL DEFAULT '',
    successful_at timestamptz,
    diagnostics jsonb NOT NULL DEFAULT '[]',
    queued boolean NOT NULL DEFAULT false,
    run_at timestamptz,
    trigger text NOT NULL DEFAULT 'configure',
    initiating_user_id uuid,
    queue_version bigint NOT NULL DEFAULT 0,
    claimed_at timestamptz,
    claim_expires_at timestamptz,
    claim_id uuid,
    claimed_queue_version bigint NOT NULL DEFAULT 0,
    retry_count integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT factory_configuration_sources_status CHECK (status IN ('disabled', 'pending', 'syncing', 'successful', 'failed')),
    CONSTRAINT factory_configuration_sources_trigger CHECK (trigger IN ('configure', 'push', 'manual', 'retry'))
);

CREATE INDEX factory_configuration_sources_work ON factory_configuration_sources (run_at) WHERE enabled;
CREATE INDEX factory_configuration_sources_push ON factory_configuration_sources (installation_id, repository_id, branch) WHERE enabled;

CREATE TABLE factory_configuration_sync_attempts (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL REFERENCES factories(id) ON DELETE CASCADE,
    generation bigint NOT NULL,
    source_snapshot jsonb NOT NULL,
    trigger text NOT NULL,
    initiating_user_id uuid,
    commit text NOT NULL DEFAULT '',
    outcome text NOT NULL,
    diagnostics jsonb NOT NULL DEFAULT '[]',
    changes jsonb NOT NULL DEFAULT '[]',
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    CONSTRAINT factory_configuration_sync_attempts_outcome CHECK (outcome IN ('syncing', 'successful', 'failed'))
);

CREATE INDEX factory_configuration_sync_attempts_workspace ON factory_configuration_sync_attempts (factory_id, started_at DESC);
ALTER TABLE factory_configuration_sources
    ADD COLUMN successful_source_snapshot jsonb NOT NULL DEFAULT '{}';
ALTER TABLE factory_configuration_sources
    ADD COLUMN configured_by_user_id uuid;
