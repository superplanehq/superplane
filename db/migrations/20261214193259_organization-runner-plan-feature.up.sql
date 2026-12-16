INSERT INTO plan_feature_definitions (key, label, gated)
VALUES ('organization_runners', 'Self-hosted runners', true)
ON CONFLICT (key) DO NOTHING;
