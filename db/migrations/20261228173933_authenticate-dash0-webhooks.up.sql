-- Old workers only lease requests in the generic pending state.
INSERT INTO app_installation_requests
    (id, app_installation_id, state, type, spec, run_at, created_at, updated_at)
SELECT uuid_generate_v5(integration.id, 'dash0-webhook-backfill'), integration.id,
       'pending-dash0-sync', 'dash0-webhook-backfill', '{}', NOW(), NOW(), NOW()
FROM app_installations AS integration
WHERE integration.app_name = 'dash0'
  AND integration.deleted_at IS NULL
  AND integration.metadata->>'authenticatedWebhook' IS DISTINCT FROM 'true'
  AND NOT EXISTS (
      SELECT 1 FROM app_installation_requests AS request
      WHERE request.app_installation_id = integration.id
        AND (request.type = 'dash0-sync-retry' OR (request.type = 'sync' AND request.state IN ('pending', 'failed')))
  )
ON CONFLICT (id) DO NOTHING;
