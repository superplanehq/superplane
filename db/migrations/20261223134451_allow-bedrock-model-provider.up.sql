BEGIN;

ALTER TABLE organization_byok_model_allowlists
  DROP CONSTRAINT organization_byok_model_allowlists_known_provider,
  ADD CONSTRAINT organization_byok_model_allowlists_known_provider
    CHECK (provider IN ('anthropic', 'openai', 'openrouter', 'custom', 'bedrock'));

ALTER TABLE factory_llm_model_allowlists
  DROP CONSTRAINT factory_llm_model_allowlists_known_provider,
  ADD CONSTRAINT factory_llm_model_allowlists_known_provider CHECK (
    (funding_source = 'subscription' AND provider IN ('anthropic', 'openai', 'cursor')) OR
    (funding_source <> 'subscription' AND provider IN ('anthropic', 'openai', 'openrouter', 'custom')) OR
    (funding_source = 'byok' AND provider = 'bedrock')
  );

INSERT INTO plan_feature_definitions (key, label, gated)
  VALUES ('bedrock', 'Amazon Bedrock', true);

COMMIT;
