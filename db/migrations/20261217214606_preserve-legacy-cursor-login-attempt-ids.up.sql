BEGIN;

-- Lock login writers before touching reservations, in the same order as Start.
LOCK TABLE cursor_connections IN EXCLUSIVE MODE;

ALTER TABLE cursor_login_attempt_ids
    ALTER COLUMN expires_at SET DEFAULT 'infinity',
    ADD COLUMN IF NOT EXISTS legacy_reserved_at timestamptz;

UPDATE cursor_login_attempt_ids SET expires_at = 'infinity' WHERE expires_at = '-infinity';

INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id)
SELECT organization_id, owner_user_id, attempt_id
FROM cursor_connections
WHERE substring(attempt_id::text, 15, 1) = '4'
ON CONFLICT DO NOTHING;

-- Capture attempts from older replicas that only write cursor_connections.
CREATE OR REPLACE FUNCTION reserve_legacy_cursor_login_attempt_id() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id)
    VALUES (NEW.organization_id, NEW.owner_user_id, NEW.attempt_id)
    ON CONFLICT DO NOTHING;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER reserve_legacy_cursor_login_attempt_id
AFTER INSERT OR UPDATE OF attempt_id ON cursor_connections
FOR EACH ROW WHEN (substring(NEW.attempt_id::text, 15, 1) = '4')
EXECUTE FUNCTION reserve_legacy_cursor_login_attempt_id();

COMMIT;
