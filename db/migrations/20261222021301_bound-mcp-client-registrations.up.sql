ALTER TABLE mcp_oauth_clients ADD COLUMN provisional_expires_at timestamptz;

CREATE INDEX index_mcp_oauth_clients_on_created_at ON mcp_oauth_clients (created_at);

CREATE INDEX index_mcp_oauth_clients_on_provisional_expiry
    ON mcp_oauth_clients (provisional_expires_at, id)
    WHERE provisional_expires_at IS NOT NULL;
