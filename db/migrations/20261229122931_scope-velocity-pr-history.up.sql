ALTER TABLE factory_velocity_syncs
    ADD COLUMN pr_host text,
    ADD COLUMN pr_resume_from timestamptz;

CREATE INDEX factory_velocity_prs_by_opened_at
    ON factory_velocity_pull_requests (factory_id, repository, opened_at);

CREATE INDEX factory_velocity_prs_by_merged_at
    ON factory_velocity_pull_requests (factory_id, repository, merged_at) WHERE merged_at IS NOT NULL;
