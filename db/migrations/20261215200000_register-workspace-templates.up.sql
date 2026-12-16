CREATE TABLE workspace_templates (
    handle text PRIMARY KEY,
    description text NOT NULL,
    repository text NOT NULL,
    sha text NOT NULL,
    manifest_path text NOT NULL,
    files jsonb NOT NULL
);
CREATE INDEX workspace_templates_repository_index ON workspace_templates(repository);
