BEGIN;

ALTER TABLE mcp_oauth_codes
  ADD COLUMN all_workspaces boolean NOT NULL DEFAULT false;

ALTER TABLE mcp_oauth_refresh_tokens
  ADD COLUMN all_workspaces boolean NOT NULL DEFAULT false;

COMMIT;
