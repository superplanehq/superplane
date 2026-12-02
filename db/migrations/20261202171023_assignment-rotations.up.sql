BEGIN;

CREATE TABLE factory_assignment_rotations (
    factory_id UUID NOT NULL REFERENCES factories(id) ON DELETE CASCADE,
    purpose TEXT NOT NULL,
    member_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    cursor BIGINT NOT NULL DEFAULT 0 CHECK (cursor >= 0),
    PRIMARY KEY (factory_id, purpose),
    CHECK (jsonb_typeof(member_ids) = 'array')
);

CREATE TABLE factory_run_assignments (
    run_id UUID NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
    purpose TEXT NOT NULL,
    factory_id UUID NOT NULL REFERENCES factories(id) ON DELETE CASCADE,
    owner_user_id UUID NOT NULL,
    first_task_used BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (run_id, purpose)
);

CREATE INDEX factory_run_assignments_factory_id_idx ON factory_run_assignments(factory_id);

INSERT INTO factory_assignment_rotations (factory_id, purpose, member_ids, cursor)
SELECT id, 'codex_subscription',
       COALESCE(onboarding_config->'codex_assignment_member_ids', '[]'::jsonb),
       codex_assignment_cursor
FROM factories
WHERE onboarding_config ? 'codex_assignment_member_ids'
   OR onboarding_config->>'codex_assignment_mode' = 'round_robin'
   OR codex_assignment_cursor <> 0;

INSERT INTO factory_run_assignments (run_id, purpose, factory_id, owner_user_id, first_task_used)
SELECT r.id, 'codex_subscription', w.factory_id, r.codex_owner_user_id, r.codex_owner_first_task_used
FROM workflow_runs r
JOIN workflows w ON w.id = r.workflow_id
WHERE r.codex_owner_user_id IS NOT NULL;

ALTER TABLE factories DROP COLUMN codex_assignment_cursor;
ALTER TABLE workflow_runs
    DROP COLUMN codex_owner_user_id,
    DROP COLUMN codex_owner_first_task_used;

COMMIT;
