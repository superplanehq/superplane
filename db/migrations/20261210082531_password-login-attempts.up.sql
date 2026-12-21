CREATE TABLE password_login_attempts (
  id text PRIMARY KEY,
  generation uuid NOT NULL,
  expires_at timestamptz NOT NULL,
  attempt_count integer NOT NULL CHECK (attempt_count BETWEEN 0 AND 5)
);

CREATE INDEX password_login_attempts_expires_at_idx ON password_login_attempts (expires_at);
