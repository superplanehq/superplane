ALTER TABLE billing_plans
    ADD COLUMN polar_price_id text,
    ADD COLUMN polar_product_revision timestamptz,
    ADD COLUMN polar_checkout_unavailable boolean DEFAULT false NOT NULL;

ALTER TABLE organization_billing_plans
    ADD COLUMN polar_price_id text,
    ADD COLUMN polar_seat_price_cents bigint;

ALTER TABLE organization_billing_checkouts
    ADD COLUMN confirmed_price_id text,
    ADD COLUMN confirmed_price_cents bigint;
