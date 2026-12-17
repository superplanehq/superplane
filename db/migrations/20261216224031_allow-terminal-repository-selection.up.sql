-- A ready CLI request can return to the terminal for repository selection.
ALTER TABLE cli_workspace_onboardings
    DROP CONSTRAINT cli_workspace_onboardings_check,
    ADD CONSTRAINT cli_workspace_onboardings_check
        CHECK (status <> 'ready' OR organization_id IS NOT NULL);
