ALTER TABLE factory_configuration_sources
    ADD COLUMN provider text NOT NULL DEFAULT 'github',
    ADD COLUMN installation_external_id text NOT NULL DEFAULT '',
    ADD COLUMN repository_external_id text NOT NULL DEFAULT '',
    ADD CONSTRAINT factory_configuration_sources_provider CHECK (provider IN ('github', 'bitbucket')),
    ADD CONSTRAINT factory_configuration_sources_identity CHECK (
        (provider = 'github' AND installation_id > 0 AND repository_id > 0 AND installation_external_id = '' AND repository_external_id = '') OR
        (provider = 'bitbucket' AND installation_id = 0 AND repository_id = 0 AND installation_external_id <> '' AND repository_external_id <> '')
    );

CREATE INDEX factory_configuration_sources_bitbucket_push
    ON factory_configuration_sources (installation_external_id, repository_external_id, branch)
    WHERE enabled AND provider = 'bitbucket';

CREATE TABLE factory_configuration_webhook_deliveries (
    webhook_id uuid NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    delivery text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (webhook_id, delivery)
);
