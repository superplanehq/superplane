ALTER TABLE factory_configuration_automations
    ADD COLUMN supplied_inputs jsonb NOT NULL DEFAULT '{}'::jsonb;
