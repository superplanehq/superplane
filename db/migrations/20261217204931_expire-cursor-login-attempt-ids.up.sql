-- Start no longer accepts the UUIDv4 IDs reserved by earlier versions.
ALTER TABLE cursor_login_attempt_ids
    ADD COLUMN IF NOT EXISTS expires_at timestamptz NOT NULL DEFAULT '-infinity';
