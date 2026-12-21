ALTER TABLE sso_logout_replays
    ADD COLUMN namespace text NOT NULL DEFAULT 'universal_logout',
    DROP CONSTRAINT sso_logout_replays_pkey,
    ADD PRIMARY KEY (connection_id, namespace, jti);
