ALTER TABLE accounts
    ADD COLUMN suspended_until timestamptz,
    ADD COLUMN banned_at timestamptz;

CREATE TABLE account_abuse_states (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    activity jsonb NOT NULL
);

CREATE TABLE account_abuse_events (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    action text NOT NULL,
    evidence text NOT NULL,
    created_at timestamptz NOT NULL,
    confirmed_by uuid,
    confirmed_at timestamptz,
    notify_after timestamptz
);

CREATE INDEX account_abuse_events_account ON account_abuse_events (account_id, created_at);
CREATE INDEX account_abuse_events_pending ON account_abuse_events (notify_after) WHERE notify_after IS NOT NULL;
