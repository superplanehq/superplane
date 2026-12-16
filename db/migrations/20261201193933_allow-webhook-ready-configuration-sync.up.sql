ALTER TABLE factory_configuration_sources
    DROP CONSTRAINT factory_configuration_sources_trigger,
    ADD CONSTRAINT factory_configuration_sources_trigger
        CHECK (trigger IN ('configure', 'push', 'manual', 'retry', 'webhook_ready'));
