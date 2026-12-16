BEGIN;

UPDATE billing_plans SET visibility = 'public'
WHERE key = 'pay_as_you_go' AND category = 'paid' AND price_cents = 0
  AND NOT per_seat AND polar_product_id IS NULL AND visibility = 'private';

UPDATE billing_plans SET visibility = 'private'
WHERE key = 'starter' AND visibility = 'public';

COMMIT;
