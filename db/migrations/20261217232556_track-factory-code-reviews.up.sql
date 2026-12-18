CREATE TABLE factory_code_reviews (
    run_id uuid PRIMARY KEY REFERENCES workflow_runs(id) ON DELETE CASCADE,
    pull_request_id uuid NOT NULL REFERENCES factory_pull_requests(id) ON DELETE CASCADE,
    head_sha text NOT NULL,
    report jsonb,
    fix_requested boolean NOT NULL DEFAULT false,
    fix_run_id uuid,
    fix_sha text
);

CREATE INDEX factory_code_reviews_pr ON factory_code_reviews (pull_request_id);
CREATE UNIQUE INDEX factory_code_reviews_one_fix ON factory_code_reviews (pull_request_id, head_sha) WHERE fix_requested;
