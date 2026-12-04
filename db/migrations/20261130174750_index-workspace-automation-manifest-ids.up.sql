CREATE UNIQUE INDEX CONCURRENTLY factory_configuration_automations_manifest_id_key
    ON factory_configuration_automations (factory_id, manifest_id);
