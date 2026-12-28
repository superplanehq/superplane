CREATE INDEX CONCURRENTLY IF NOT EXISTS runner_tasks_integrated_finish_time
    ON runner_tasks (finished_at)
    WHERE backend = 'integrated' AND started_at IS NOT NULL;
