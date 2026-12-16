ALTER TABLE factory_cursor_run_leases
    ADD COLUMN grant_expires_at timestamptz,
    ADD COLUMN stream_id uuid UNIQUE,
    ADD COLUMN upstream_id uuid,
    ADD COLUMN next_sequence bigint NOT NULL DEFAULT 0;
