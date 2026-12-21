ALTER TABLE cursor_connections
    ADD COLUMN catalog_models jsonb,
    ADD COLUMN catalog_observed_at timestamptz,
    ADD COLUMN catalog_refresh_id uuid,
    ADD COLUMN catalog_refresh_until timestamptz,
    ADD COLUMN catalog_retry_at timestamptz;

ALTER TABLE factory_llm_model_allowlists
    DROP CONSTRAINT factory_llm_model_allowlists_known_provider,
    DROP CONSTRAINT factory_llm_model_allowlists_subscription_provider,
    ADD CONSTRAINT factory_llm_model_allowlists_known_provider CHECK (
        (funding_source = 'subscription' AND provider IN ('anthropic', 'openai', 'cursor')) OR
        (funding_source <> 'subscription' AND provider IN ('anthropic', 'openai', 'openrouter', 'custom'))
    );
