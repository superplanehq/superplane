BEGIN;

INSERT INTO plan_feature_definitions (key, label, gated) VALUES
  ('budgets', 'Workspace budgets', true),
  ('own_machines', 'Organization machines', true),
  ('custom_roles', 'Custom roles', true),
  ('groups', 'User groups', true)
ON CONFLICT (key) DO NOTHING;

-- Budgets and organization machines were available before the new catalog.
-- Keep those capabilities on existing plans other than Pay-as-you-go.
UPDATE billing_plans SET features = (
  SELECT jsonb_agg(DISTINCT feature ORDER BY feature)
  FROM jsonb_array_elements_text(features || '["budgets","own_machines"]'::jsonb) AS f(feature)
)
WHERE key <> 'pay_as_you_go';

-- An installation can already gate API keys. Keep those existing grants;
-- carry forward previously universal access on other existing plans.
UPDATE billing_plans SET features = features || '["byo_key"]'::jsonb
WHERE key <> 'pay_as_you_go' AND NOT (features ? 'byo_key')
  AND EXISTS (SELECT 1 FROM plan_feature_definitions WHERE key = 'byo_key' AND NOT gated);
UPDATE plan_feature_definitions SET gated = true WHERE key = 'byo_key';

UPDATE billing_plans SET visibility = 'public', seat_limit = 10, parallel_task_limit = 5,
  require_payment_method = true, features = features - 'byo_key' - 'budgets' - 'own_machines' - 'custom_roles' - 'groups'
WHERE key = 'pay_as_you_go' AND price_cents = 0 AND NOT per_seat AND polar_product_id IS NULL;

UPDATE billing_plans SET features = (
  SELECT jsonb_agg(DISTINCT feature ORDER BY feature)
  FROM jsonb_array_elements_text(features || '["byo_subscription","byo_key","budgets","own_machines","custom_roles","groups"]'::jsonb) AS f(feature)
)
WHERE key = 'team' AND per_seat;

UPDATE billing_plans SET visibility = 'private'
WHERE key = 'starter';

COMMIT;
