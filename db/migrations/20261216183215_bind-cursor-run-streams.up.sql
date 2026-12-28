CREATE TABLE IF NOT EXISTS factory_cursor_run_leases (
    task_id uuid PRIMARY KEY REFERENCES runner_tasks(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
    connection_id uuid NOT NULL REFERENCES cursor_connections(id) ON DELETE CASCADE,
    factory_id uuid NOT NULL,
    execution_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    assigned_at timestamptz NOT NULL,
    credential_version bytea NOT NULL CHECK (octet_length(credential_version) = 32),
    model text NOT NULL,
    runner_version text NOT NULL,
    admitted_runner_id uuid
);

CREATE INDEX IF NOT EXISTS factory_cursor_run_leases_connection_idx ON factory_cursor_run_leases (connection_id);

ALTER TABLE factory_cursor_run_leases
    ADD COLUMN grant_expires_at timestamptz,
    ADD COLUMN stream_id uuid UNIQUE,
    ADD COLUMN upstream_id uuid,
    ADD COLUMN next_sequence bigint NOT NULL DEFAULT 0;
