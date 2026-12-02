CREATE TABLE cursor_connections (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    owner_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential_ciphertext bytea,
    credential_expires_at timestamptz,
    attempt_id uuid,
    attempt_expires_at timestamptz,
    login_url text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT cursor_connections_member UNIQUE (organization_id, owner_user_id),
    CONSTRAINT cursor_connections_attempt CHECK ((attempt_id IS NULL) = (attempt_expires_at IS NULL)),
    CONSTRAINT cursor_connections_credential CHECK ((credential_ciphertext IS NULL) = (credential_expires_at IS NULL))
);
