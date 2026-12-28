ALTER TABLE runner_tasks ADD COLUMN IF NOT EXISTS log_contains_secrets boolean;
ALTER TABLE runner_task_log_lifecycles ADD COLUMN IF NOT EXISTS redaction_ciphertext bytea;
