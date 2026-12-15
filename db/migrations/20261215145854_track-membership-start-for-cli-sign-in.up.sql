ALTER TABLE users ADD COLUMN membership_started_at timestamptz;
ALTER TABLE users ALTER COLUMN membership_started_at SET DEFAULT clock_timestamp();
