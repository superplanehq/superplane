# Verify Grok Build subscriptions locally

Use the standard development stack and the installation runner fleet.
For a new checkout, prepare both databases and start the local server.

```sh
make dev.up
DEV_SETUP_DBS="superplane_dev superplane_test" make dev.setup
make dev.server
```

Open [SuperPlane](http://localhost:8000). Use a test organization with two
members, two workspaces and a test repository. If the installation has a
hosted default model, enable the `cursor` feature for the organization and
select Grok Build in workspace settings. Workspace onboarding offers
subscriptions when the installation has no hosted default model. Live
prompts use the selected member's Grok Build account.

## Connect and activate

1. Open **Settings → Subscriptions → Grok Build**. Start sign-in, cancel it, then
   sign in again. Confirm that the workspace still uses its original source.
2. Select **Refresh models**. Check that the model picker updates without a
   second sign-in. Only the account owner can refresh the catalog.
3. In **Settings → Models**, select Grok Build. Review the affected automations
   and select a connected owner. Cancel the preview. Check that no automation
   version changed.
4. Confirm the same selection. Check the default intake owner and verify that
   the second workspace still uses its original source.
5. In a new workspace, select Grok Build during onboarding. Resume setup after
   leaving the page. Check the saved owner and complete setup.

## Check personal usage

1. Open **Settings → Subscriptions → Grok Build**. Select **Refresh usage**.
   This check does not start a task.
2. Compare **Grok Models** and **Other Models** with the same account in
   Grok Build. Each row shows the percentage used. If the provider reports
   only the plan total, check the remaining percentage and period end.
3. If the provider reports no current usage, check that SuperPlane shows
   **Plan usage unavailable**. Select **View plan usage in Grok Build**
   to check the account directly.
4. Leave the sidebar open until the credential expires. Check that the
   sidebar hides the saved usage.

## Start, retry and inspect a task

1. Assign a task to a member whose catalog differs from yours. Open **Start**
   on desktop and at mobile width. Verify the model list against that
   member's catalog and the workspace policy.
2. Select a nondefault model. Select a variant if the provider lists one.
   Queue the task behind another run. Change the automation default, retry
   the queued step, then release the queue.
3. Verify that the task summary shows the same spend and token totals on
   desktop and mobile. Check the requested model and variant for each
   attempt in the task API response. Only Grok Build can confirm the executed
   model. Check for unknown or partial measurements if a run stops early.
4. Check the usage report. Grok Build model usage costs zero SuperPlane credits.
   Runner compute uses the normal rate. Reassignment must preserve the
   original funding member.
5. Save a custom automation with the selected model and variant. Export and
   reimport the definition. Check that an admin reset preserves supported
   built-in settings and instructions.
6. Resume an implementation handoff from a different board line. Check
   that Start offers the models from the saved workflow line.
7. Resume a Verify handoff with an unavailable board catalog. Check that
   SuperPlane records the passed stage without a model selection.

## Verify round robin

1. Connect both members to Grok Build. Select a model that both members can
   use in this workspace.
2. Open **Settings → Models** and enable **Round robin**. Select both
   members in order, then select **Save assignment**.
3. Run a webhook automation that creates a task. Then run a scheduled
   intake. Check that the two runs use different members in the saved
   order. Each run and its first task must use the same member.
4. Disconnect one member. Check that the next run skips that member.
   Reconnect the member and turn off **Round robin**. Select **Save assignment**.

## Verify unattended runs and rollback

1. Run a scheduled intake with a saved default owner. Open a pull request
   and send a webhook as a different member. Check that the intake uses its
   saved owner. The standalone pull request and webhook automations must use
   the confirmed workspace owner. Remove the owner before the runner claims
   the work and confirm that it cannot obtain a grant.
2. On an installation with a hosted default model, disable the organization
   feature while one task is queued and another has a runner grant.
   The queued task must receive no grant. The admitted task can finish while
   the original owner and connection remain valid.
3. Check that sign-in and activation are unavailable. Disconnect the account,
   switch back to the previous model source and inspect the earlier attempts.

## Run the automated checks without a Grok Build account

Use a migrated `superplane_test` database. Run the test commands in sequence
because the backend suites share that database.

```sh
make test PKG_TEST_PACKAGES='-run=Cursor ./pkg/grpc/actions/factories ./pkg/grpc/actions/organizations ./pkg/grpc/actions/me ./pkg/models ./ee/billing/models ./pkg/workers/contexts ./pkg/runners/agent'
make test PKG_TEST_PACKAGES='./pkg/cursor ./pkg/workers/internal/cursor ./pkg/components/runner ./pkg/public/runnerapi ./pkg/authorization'
make check.test.ui FILES='src/pages/factories/pages/settings/FactorySettingsAccountCursorPage.spec.tsx src/pages/factories/pages/settings/FactorySettingsOrganizationLLMModelsPage.spec.tsx src/pages/factories/pages/onboarding/FirstRunSetup.claudeSubscription.spec.tsx src/pages/factories/pages/work-order-split-run/SplitRunReview.draftModel.spec.tsx src/pages/factories/pages/work-order-split-run/redesign/AutomationsConsoleVariant.footer.spec.tsx src/pages/factories/mobile/MobileTaskDetailPage.spec.tsx'
```
