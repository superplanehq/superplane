#!/bin/bash

set -euo pipefail
IFS=$'\n\t'

DB_NAME="${1:-superplane_dev}"

if [[ "$DB_NAME" != "superplane_dev" || "${DB_HOST:-db}" != "db" ]]; then
  echo "Local billing catalog setup only runs against superplane_dev on the Docker db service." >&2
  exit 1
fi

if [[ "${POLAR_ENVIRONMENT:-sandbox}" != "sandbox" ||
      "${POLAR_API_BASE_URL:-https://sandbox-api.polar.sh/v1}" != "https://sandbox-api.polar.sh/v1" ]]; then
  echo "Local billing catalog setup requires the Polar sandbox." >&2
  exit 1
fi

export PGPASSWORD="${DB_PASSWORD:-the-cake-is-a-lie}"

psql \
  -X \
  -v ON_ERROR_STOP=1 \
  -h db \
  -p "${DB_PORT:-5432}" \
  -U "${DB_USERNAME:-postgres}" \
  "$DB_NAME" <<'SQL'
BEGIN;

-- Seed a new local catalog with the existing sandbox product. On an existing
-- installation the administrator controls the price and product association.
INSERT INTO billing_plans
  (key, name, category, visibility, price_cents, per_seat, polar_product_id, seat_limit,
   require_payment_method, features)
VALUES ('team', 'Team', 'paid', 'public', 2000, true, '633e8026-988b-44de-8d65-31829948c975', 50,
        true, '["byo_subscription","byo_key","budgets","own_machines","custom_roles","groups"]'::jsonb)
ON CONFLICT (key) DO NOTHING;

UPDATE billing_plans
SET visibility = 'public', require_payment_method = true, seat_limit = 10,
    parallel_task_limit = 5, trial_credit_cents = 0,
    features = '["byo_subscription"]'::jsonb, updated_at = NOW()
WHERE key = 'pay_as_you_go' AND NOT per_seat AND price_cents = 0
  AND polar_product_id IS NULL;

COMMIT;
SQL
