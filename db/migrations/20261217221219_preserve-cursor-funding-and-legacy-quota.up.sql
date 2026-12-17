-- A worker can replace metadata with a copy from before lease cleanup.
CREATE FUNCTION public.keep_cursor_execution_funding_member() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    NEW.metadata := jsonb_set(
        CASE WHEN jsonb_typeof(NEW.metadata) = 'object' THEN NEW.metadata ELSE '{}'::jsonb END,
        '{cursorFundingOwnerId}', OLD.metadata->'cursorFundingOwnerId');
    RETURN NEW;
END;
$$;

CREATE TRIGGER keep_cursor_execution_funding_member
BEFORE UPDATE OF metadata ON public.workflow_node_executions
FOR EACH ROW
WHEN ((OLD.metadata->>'cursorFundingOwnerId' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
       AND OLD.metadata->>'cursorFundingOwnerId' <> '00000000-0000-0000-0000-000000000000')
  AND ((NEW.metadata->>'cursorFundingOwnerId' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
        AND NEW.metadata->>'cursorFundingOwnerId' <> '00000000-0000-0000-0000-000000000000') IS NOT TRUE))
EXECUTE FUNCTION public.keep_cursor_execution_funding_member();

-- Mirror only fresh writes into the old quota window. Keep replay history separately.
CREATE OR REPLACE FUNCTION public.mirror_legacy_cursor_login_reservation() RETURNS trigger
    LANGUAGE plpgsql
AS $$
BEGIN
    NEW.legacy_reserved_at := clock_timestamp();
    INSERT INTO public.cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id, reserved_at)
    VALUES (NEW.organization_id, NEW.owner_user_id, NEW.attempt_id, NEW.legacy_reserved_at)
    ON CONFLICT DO NOTHING;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    NEW.expires_at := NEW.legacy_reserved_at + interval '5 minutes';
    RETURN NEW;
END;
$$;
