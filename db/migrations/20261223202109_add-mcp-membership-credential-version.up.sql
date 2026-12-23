ALTER TABLE users ADD COLUMN mcp_credentials_version bigint NOT NULL DEFAULT 0;
ALTER TABLE mcp_oauth_refresh_tokens ADD COLUMN mcp_credentials_version bigint NOT NULL DEFAULT 0;
