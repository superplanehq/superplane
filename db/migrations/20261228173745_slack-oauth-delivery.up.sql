-- Keep the claim during soft deletion until Slack cleanup finishes.
CREATE UNIQUE INDEX slack_oauth_installation_workspace_idx
    ON app_installations ((metadata->>'oauthAppId'), (metadata->>'team_id'))
    WHERE app_name = 'slack' AND metadata->>'oauthAppId' IS NOT NULL
      AND metadata->>'team_id' IS NOT NULL;

CREATE INDEX slack_oauth_state_idx
    ON app_installations ((metadata->>'oauthStateHash'))
    WHERE app_name = 'slack' AND deleted_at IS NULL AND metadata->>'oauthStateHash' IS NOT NULL;

CREATE TABLE slack_event_receipts (
    app_id text NOT NULL,
    event_id text NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, event_id)
);

CREATE INDEX slack_event_receipts_received_at_idx ON slack_event_receipts (received_at);
