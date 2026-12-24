-- Build the replacement before taking the exclusive lock for the swap.
CREATE UNIQUE INDEX CONCURRENTLY unique_active_api_key_in_organization
  ON users (organization_id, name)
  WHERE type = 'api_key' AND deleted_at IS NULL;
