BEGIN;

LOCK TABLE cursor_connections IN EXCLUSIVE MODE;
LOCK TABLE cursor_login_attempt_ids, cursor_legacy_login_attempt_ids IN ACCESS EXCLUSIVE MODE;

-- Keep replay history permanent. Count fresh UUIDv4 IDs in the quota table only,
-- which is visible to both the one-table and two-table versions of the API.
DROP TRIGGER IF EXISTS share_legacy_cursor_login_quota ON cursor_legacy_login_attempt_ids;
ALTER TABLE cursor_login_attempt_ids DISABLE TRIGGER mirror_legacy_cursor_login_reservation;

INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id)
SELECT organization_id, owner_user_id, attempt_id
FROM cursor_login_attempt_ids
WHERE substring(attempt_id::text, 15, 1) = '4'
ON CONFLICT DO NOTHING;

INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id, legacy_reserved_at, expires_at)
SELECT organization_id, owner_user_id, attempt_id, reserved_at, reserved_at + interval '5 minutes'
FROM cursor_legacy_login_attempt_ids
WHERE reserved_at > clock_timestamp() - interval '5 minutes'
ON CONFLICT (organization_id, owner_user_id, attempt_id) DO UPDATE
SET legacy_reserved_at = EXCLUDED.legacy_reserved_at, expires_at = EXCLUDED.expires_at;

UPDATE cursor_legacy_login_attempt_ids SET reserved_at = NULL WHERE reserved_at IS NOT NULL;

DELETE FROM cursor_login_attempt_ids
WHERE substring(attempt_id::text, 15, 1) = '4'
  AND expires_at IN ('-infinity', 'infinity');

CREATE OR REPLACE FUNCTION public.mirror_legacy_cursor_login_reservation() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO public.cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id)
    VALUES (NEW.organization_id, NEW.owner_user_id, NEW.attempt_id)
    ON CONFLICT DO NOTHING;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    NEW.legacy_reserved_at := clock_timestamp();
    NEW.expires_at := NEW.legacy_reserved_at + interval '5 minutes';
    RETURN NEW;
END;
$$;

ALTER TABLE cursor_login_attempt_ids ENABLE TRIGGER mirror_legacy_cursor_login_reservation;

-- The previous API writes to replay history directly. Move its quota entry into
-- the shared table, bypassing the mirror for this nested insert only.
CREATE OR REPLACE FUNCTION public.share_legacy_cursor_login_quota() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO public.cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id, legacy_reserved_at, expires_at)
    VALUES (NEW.organization_id, NEW.owner_user_id, NEW.attempt_id, NEW.reserved_at, NEW.reserved_at + interval '5 minutes')
    ON CONFLICT DO NOTHING;
    UPDATE public.cursor_legacy_login_attempt_ids SET reserved_at = NULL
    WHERE organization_id = NEW.organization_id AND owner_user_id = NEW.owner_user_id AND attempt_id = NEW.attempt_id;
    RETURN NULL;
END;
$$;

CREATE OR REPLACE TRIGGER mirror_legacy_cursor_login_reservation
BEFORE INSERT ON cursor_login_attempt_ids
FOR EACH ROW WHEN (substring(NEW.attempt_id::text, 15, 1) = '4' AND pg_trigger_depth() = 0)
EXECUTE FUNCTION mirror_legacy_cursor_login_reservation();

CREATE TRIGGER share_legacy_cursor_login_quota
AFTER INSERT ON cursor_legacy_login_attempt_ids
FOR EACH ROW WHEN (NEW.reserved_at IS NOT NULL)
EXECUTE FUNCTION share_legacy_cursor_login_quota();

COMMIT;
