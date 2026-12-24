BEGIN;

DROP INDEX unique_api_key_in_organization;

CREATE UNIQUE INDEX unique_api_key_in_organization
  ON users (organization_id, name)
  WHERE type = 'api_key' AND deleted_at IS NULL;

COMMIT;
