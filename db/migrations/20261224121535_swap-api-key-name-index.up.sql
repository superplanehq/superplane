BEGIN;

DROP INDEX unique_api_key_in_organization;

-- Keep the index name that the API uses to identify duplicate key names.
ALTER INDEX unique_active_api_key_in_organization RENAME TO unique_api_key_in_organization;

COMMIT;
