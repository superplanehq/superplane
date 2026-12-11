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

COMMIT;
