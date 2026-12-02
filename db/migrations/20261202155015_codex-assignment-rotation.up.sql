ALTER TABLE factories
    ADD COLUMN codex_assignment_cursor BIGINT NOT NULL DEFAULT 0;

ALTER TABLE workflow_runs
    ADD COLUMN codex_owner_user_id UUID,
    ADD COLUMN codex_owner_first_task_used BOOLEAN NOT NULL DEFAULT false;
