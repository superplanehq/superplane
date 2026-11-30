-- Pause configuration writes until normalization, the next index migration,
-- and the application deployment finish. Export again if a public ID changes.
DO $$
DECLARE
    conflict RECORD;
    mapping RECORD;
    candidate TEXT;
    suffix INTEGER;
BEGIN
    LOCK TABLE factory_configuration_automations IN SHARE ROW EXCLUSIVE MODE;

    SELECT owner.factory_id, owner.canvas_id, item.key
    INTO conflict
    FROM factory_configuration_automations owner
    JOIN workflows canvas ON canvas.id = owner.canvas_id
    CROSS JOIN LATERAL jsonb_each(owner.binding) item
    WHERE canvas.deleted_at IS NULL
    GROUP BY owner.factory_id, owner.canvas_id, item.key
    HAVING count(DISTINCT item.value) > 1
    ORDER BY owner.factory_id, owner.canvas_id, item.key
    LIMIT 1;

    IF FOUND THEN
        RAISE EXCEPTION 'Cannot normalize automation mappings: workspace %, automation %, binding % has conflicting values',
            conflict.factory_id, conflict.canvas_id, conflict.key;
    END IF;

    CREATE TEMP TABLE normalized_factory_automations ON COMMIT DROP AS
    SELECT DISTINCT ON (owner.factory_id, owner.canvas_id)
        owner.organization_id, owner.factory_id, owner.line_id, owner.stage_key,
        owner.manifest_id, owner.canvas_id,
        COALESCE((
            SELECT jsonb_object_agg(item.key, item.value)
            FROM factory_configuration_automations sibling
            CROSS JOIN LATERAL jsonb_each(sibling.binding) item
            WHERE sibling.factory_id = owner.factory_id AND sibling.canvas_id = owner.canvas_id
        ), '{}'::jsonb) AS binding
    FROM factory_configuration_automations owner
    JOIN workflows canvas ON canvas.id = owner.canvas_id
    WHERE canvas.deleted_at IS NULL
    ORDER BY owner.factory_id, owner.canvas_id, owner.line_id, owner.stage_key, owner.manifest_id;

    -- Reserve all live legacy IDs before assigning suffixes, including IDs
    -- carried by a redundant mapping that normalization removes.
    CREATE TEMP TABLE reserved_factory_automation_ids ON COMMIT DROP AS
    SELECT DISTINCT owner.factory_id, owner.manifest_id
    FROM factory_configuration_automations owner
    JOIN workflows canvas ON canvas.id = owner.canvas_id
    WHERE canvas.deleted_at IS NULL;

    CREATE UNIQUE INDEX ON reserved_factory_automation_ids (factory_id, manifest_id);

    FOR mapping IN
        SELECT * FROM (
            SELECT normalized.*, row_number() OVER (
                PARTITION BY factory_id, manifest_id
                ORDER BY line_id, stage_key, canvas_id
            ) AS ordinal
            FROM normalized_factory_automations normalized
        ) duplicates
        WHERE ordinal > 1
        ORDER BY factory_id, line_id, stage_key, manifest_id, canvas_id
    LOOP
        suffix := 2;
        LOOP
            candidate := mapping.manifest_id || '-' || suffix;
            EXIT WHEN NOT EXISTS (
                SELECT 1 FROM reserved_factory_automation_ids reserved
                WHERE reserved.factory_id = mapping.factory_id AND reserved.manifest_id = candidate
            );
            suffix := suffix + 1;
        END LOOP;

        UPDATE normalized_factory_automations
        SET manifest_id = candidate
        WHERE factory_id = mapping.factory_id AND canvas_id = mapping.canvas_id;
        INSERT INTO reserved_factory_automation_ids VALUES (mapping.factory_id, candidate);
    END LOOP;

    DELETE FROM factory_configuration_automations;
    INSERT INTO factory_configuration_automations (
        organization_id, factory_id, line_id, stage_key, manifest_id, canvas_id, binding
    )
    SELECT organization_id, factory_id, line_id, stage_key, manifest_id, canvas_id, binding
    FROM normalized_factory_automations;

    -- Copied manifests can give separate workspaces the same display name.
    ALTER TABLE factories DROP CONSTRAINT factories_organization_id_name_key;
END $$;
