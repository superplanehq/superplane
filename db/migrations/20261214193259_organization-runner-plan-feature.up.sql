INSERT INTO plan_feature_definitions (key, label, gated)
VALUES ('organization_runners', 'Self-hosted runners', true)
ON CONFLICT (key) DO NOTHING;

INSERT INTO organization_feature_grants (organization_id, feature_key, enabled)
SELECT id, 'organization_runners', true
FROM organizations
WHERE enabled_experimental_features @> '["organization_runners"]'::jsonb
ON CONFLICT (organization_id, feature_key) DO UPDATE SET enabled = true;
