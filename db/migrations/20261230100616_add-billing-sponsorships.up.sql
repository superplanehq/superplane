CREATE TABLE sponsorships (
    id uuid PRIMARY KEY,
    project text NOT NULL,
    plan_id uuid NOT NULL,
    months integer NOT NULL CHECK (months > 0),
    token_hash text NOT NULL UNIQUE,
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    revoked_at timestamptz,
    organization_id uuid,
    redeemed_by uuid,
    redeemed_at timestamptz,
    ends_at timestamptz,
    ended_at timestamptz,
    next_grant_at timestamptz,
    CHECK (num_nonnulls(organization_id, redeemed_by, redeemed_at, ends_at, next_grant_at) IN (0, 5)),
    CHECK (revoked_at IS NULL OR redeemed_at IS NULL),
    CHECK (ended_at IS NULL OR redeemed_at IS NOT NULL),
    CHECK (ends_at > redeemed_at)
);

CREATE INDEX sponsorships_by_organization ON sponsorships (organization_id, ends_at) WHERE ended_at IS NULL;
CREATE INDEX sponsorships_due ON sponsorships (next_grant_at) WHERE ended_at IS NULL AND next_grant_at < ends_at;
