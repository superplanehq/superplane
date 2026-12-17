BEGIN;

LOCK TABLE cursor_connections IN EXCLUSIVE MODE;
LOCK TABLE cursor_login_attempt_ids IN ACCESS EXCLUSIVE MODE;

DO $migration$
BEGIN
IF EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'cursor_login_attempt_ids'::regclass
           AND tgname = 'mirror_legacy_cursor_login_reservation') THEN
    RETURN;
END IF;

-- Keep permanent UUIDv4 reservations out of the table counted by older APIs.
CREATE TABLE IF NOT EXISTS cursor_legacy_login_attempt_ids (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    attempt_id uuid NOT NULL,
    reserved_at timestamptz,
    PRIMARY KEY (organization_id, owner_user_id, attempt_id)
);

CREATE INDEX IF NOT EXISTS cursor_legacy_login_attempt_ids_owner_idx
    ON cursor_legacy_login_attempt_ids (owner_user_id);
CREATE INDEX IF NOT EXISTS cursor_legacy_login_attempt_ids_recent_idx
    ON cursor_legacy_login_attempt_ids (organization_id, owner_user_id, reserved_at)
    WHERE reserved_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS cursor_login_attempt_ids_expiry_idx
    ON cursor_login_attempt_ids (organization_id, owner_user_id, expires_at);

WITH moved AS (
    DELETE FROM cursor_login_attempt_ids
    WHERE substring(attempt_id::text, 15, 1) = '4'
    RETURNING organization_id, owner_user_id, attempt_id, legacy_reserved_at
)
INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id, reserved_at)
SELECT organization_id, owner_user_id, attempt_id, legacy_reserved_at FROM moved
ON CONFLICT DO NOTHING;

ALTER TABLE cursor_login_attempt_ids ALTER COLUMN expires_at SET DEFAULT '-infinity';

CREATE OR REPLACE FUNCTION reserve_legacy_cursor_login_attempt_id() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id)
    VALUES (NEW.organization_id, NEW.owner_user_id, NEW.attempt_id)
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$;

-- Older UUIDv4 writers rely on INSERT's row count to detect a replay.
CREATE OR REPLACE FUNCTION mirror_legacy_cursor_login_reservation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id, reserved_at)
    VALUES (NEW.organization_id, NEW.owner_user_id, NEW.attempt_id, NEW.legacy_reserved_at)
    ON CONFLICT DO NOTHING;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    NEW.expires_at := '-infinity';
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER mirror_legacy_cursor_login_reservation
BEFORE INSERT ON cursor_login_attempt_ids
FOR EACH ROW WHEN (substring(NEW.attempt_id::text, 15, 1) = '4')
EXECUTE FUNCTION mirror_legacy_cursor_login_reservation();
END;
$migration$;

COMMIT;
