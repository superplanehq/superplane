ALTER TABLE factory_velocity_syncs
    ADD COLUMN pr_synced_at timestamptz,
    ADD COLUMN pr_next_page integer NOT NULL DEFAULT 0;

CREATE TABLE factory_velocity_pull_requests (
    factory_id uuid NOT NULL,
    repository text NOT NULL,
    number bigint NOT NULL CHECK (number > 0),
    opened_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    merged_at timestamptz,
    closed_at timestamptz,
    created_by_app boolean NOT NULL,
    PRIMARY KEY (factory_id, repository, number),
    FOREIGN KEY (factory_id, repository)
        REFERENCES factory_velocity_syncs (factory_id, scope_repository) ON DELETE CASCADE
);
