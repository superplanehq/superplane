CREATE TABLE workspace_setups (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repository_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    plan jsonb NOT NULL,
    factory_id uuid REFERENCES factories(id) ON DELETE CASCADE,
    pr_finished boolean NOT NULL DEFAULT false
);

CREATE TABLE workspace_setup_paths (
    repository_id bigint NOT NULL,
    path text NOT NULL,
    setup_id uuid NOT NULL REFERENCES workspace_setups(id) ON DELETE CASCADE,
    PRIMARY KEY (repository_id, path)
);
