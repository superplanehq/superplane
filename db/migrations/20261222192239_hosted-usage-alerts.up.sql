CREATE TABLE hosted_usage_alerts (
    organization_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
    observed_at timestamptz NOT NULL,
    model_cost_micros bigint NOT NULL,
    model_tokens bigint NOT NULL,
    runner_seconds bigint NOT NULL,
    running_tasks bigint NOT NULL,
    notify_after timestamptz
);

CREATE INDEX hosted_usage_alerts_pending ON hosted_usage_alerts (notify_after) WHERE notify_after IS NOT NULL;
