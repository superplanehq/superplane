CREATE INDEX CONCURRENTLY IF NOT EXISTS index_mcp_oauth_clients_on_provisional_expiry
    ON mcp_oauth_clients (provisional_expires_at, id)
    WHERE provisional_expires_at IS NOT NULL;
