ALTER TABLE runner_tasks
    ADD COLUMN cursor_authorization jsonb,
    ADD COLUMN cursor_admitted_runner_id uuid;
