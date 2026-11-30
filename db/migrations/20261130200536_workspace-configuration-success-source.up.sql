ALTER TABLE factory_configuration_sources
    ADD COLUMN successful_source_snapshot jsonb NOT NULL DEFAULT '{}';
