DROP TABLE workspace_setup_paths;

DELETE FROM workspace_setups WHERE factory_id IS NULL;

UPDATE workspace_setups
SET plan = jsonb_set(plan, '{files}', COALESCE((
    SELECT jsonb_agg(jsonb_build_object('path', file->>'path', 'content', COALESCE(file->>'after', '')))
    FROM jsonb_array_elements(plan->'files') AS file
), '[]'::jsonb))
WHERE plan ? 'files';

ALTER TABLE workspace_setups DROP COLUMN pr_finished;

ALTER TABLE organizations ADD COLUMN workspace_setup_bootstrapped boolean NOT NULL DEFAULT false;
