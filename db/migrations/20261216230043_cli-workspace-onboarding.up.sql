ALTER TABLE organizations ADD COLUMN cli_name_pending boolean NOT NULL DEFAULT false;

CREATE TABLE cli_workspace_onboardings (
    id uuid PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES cli_device_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    organization_id uuid REFERENCES organizations(id) ON DELETE CASCADE,
    repository text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN ('pending', 'ready', 'cancelled')),
    expires_at timestamptz NOT NULL,
    repository_host text NOT NULL DEFAULT '',
    CHECK (status <> 'ready' OR organization_id IS NOT NULL)
);
CREATE INDEX cli_workspace_onboardings_expiry ON cli_workspace_onboardings (expires_at, id);
CREATE INDEX cli_workspace_onboardings_session ON cli_workspace_onboardings (session_id);
CREATE INDEX cli_workspace_onboardings_account ON cli_workspace_onboardings (account_id);
CREATE INDEX cli_workspace_onboardings_organization ON cli_workspace_onboardings (organization_id);
