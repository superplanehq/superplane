CREATE INDEX CONCURRENTLY IF NOT EXISTS index_mcp_oauth_clients_on_created_at
    ON mcp_oauth_clients (created_at);
