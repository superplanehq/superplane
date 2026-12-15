ALTER TABLE runner_tasks ADD COLUMN log_contains_secrets boolean;
ALTER TABLE runner_task_log_lifecycles ADD COLUMN redaction_ciphertext bytea;
