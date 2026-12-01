# Sync workspace configuration from GitHub

GitHub sync applies an existing workspace manifest after matching branch pushes.
The Factory-as-Code experimental feature must be enabled for the organization.
The source repository can differ from the workspace task repositories.

## Set up sync in workspace settings

1. Configure the destination workspace repositories through the existing workspace settings.
2. Export the workspace with `superplane workspace export --workspace <key> --output-dir <directory>`.
3. Commit the exported manifest and its referenced automation files to an authorized GitHub repository.
4. Open **Agent**. In **GitHub sync**, select **Configure sync**.
5. Select the source repository, watched branch, and repository-relative manifest path.
6. Select **Enable sync**.

Any YAML filename is valid, including `.superplane/workspace-1.yml` or `workspaces/delivery.yaml`.
The manifest must use `apiVersion: v2` and `kind: Factory`.
Enabling sync immediately queues the selected configuration for application.
There is no initial diff confirmation.
Authorized editors can still save workspace changes through the UI, API, and CLI while sync is enabled.
A later successful sync can overwrite manual changes to fields declared in YAML.
Manual changes stay in SuperPlane; sync does not write them to GitHub.

Only workspace editors with verified write access to the source repository can enable sync or change its source.
The source does not need to be a workspace task repository.
SuperPlane reads files through the selected GitHub App installation.
Editors can retry or disable sync when GitHub access is unavailable.

### Stable IDs and shared files

Keep the exported stage and automation IDs when changing display names.
Stage IDs are unique within a workspace.
Automation IDs are unique across all stages in a workspace.
An ID identifies configuration; changing a name does not generate a new ID.
The selected destination determines the workspace ID and key.
A YAML name change changes only the display name.

For example, add this automation entry to an existing stage's `automations` list:

```yaml
- id: shared-review
  name: Shared review
  uses: ./automations/review.yml
```

The referenced `.superplane/automations/review.yml` can contain:

```yaml
apiVersion: v2
kind: Automation
name: Shared review
run_context: task
triggers:
  - uses: manual
steps:
  - name: Review
    prompt: Review the task.
```

References resolve from the manifest's directory.
Parent-directory references, such as `../automations/review.yml`, are valid within the same repository.
Two manifests can reference the same automation file.
Each destination receives its own automation record and runtime state.
A push that changes only the shared file updates both configured workspaces.

## Status and recovery

The settings page shows the repository, branch, source file, latest attempted commit, and last successful commit and time.
Last-success details remain available after a source change or failed attempt.
Diagnostics identify the actual file and field, with line and column when available.

| State | Meaning |
| --- | --- |
| Disabled | Sync does not apply configuration. |
| Pending | SuperPlane queued a check of the watched branch. |
| Syncing | SuperPlane is checking or applying the selected configuration. |
| Successful | The last checked commit passed validation and application, including a no-op. |
| Failed | The latest attempt failed. The workspace retains its configuration from before the attempt. |

A failure before the first success keeps the original workspace configuration.
A later failure keeps the configuration from before that attempt, including intervening manual edits.
The workspace error indicator remains visible outside settings until a successful attempt clears it.
An API error does not confirm that sync was disabled or that configuration changed.

Use **Sync now** to check the current branch head after a missed webhook or source repair.
There is no periodic backend reconciliation.
A successful status describes the last checked commit, not continuous verification of GitHub.
Configuration application can finish before external provisioning completes.
Check existing automation provisioning errors when an applied automation is not ready.

Use **Edit source** to change the repository, branch, or file path.
Saving the source queues an immediate check and preserves the recorded last success.
If a file or branch was deleted, restore it or select another source.
If access was revoked, restore connection authorization or disable sync.
Invalid YAML, deleted sources, and lost access do not automatically disable sync.

Use **Disable sync** to keep the current configuration and stop future sync attempts.
Wait for the server to confirm that sync is disabled.
Disable does not delete stages or automations.

### Recover after repository changes

YAML does not change workspace repositories.
Primary, Backlog, and additional repository settings remain editable in the existing settings flow.
The optional `repositories` section describes those settings and must match the destination.
A stale section fails sync validation without reverting manual repository changes.

After a manual repository change, export the workspace again and update that section in GitHub.
Alternatively, remove the optional `repositories` section.
Push the correction or select **Sync now**.

## Source API

All routes use `/api/v1/factories/{factory_id}/configuration` as their prefix.
The workspace reference accepts its key or UUID.

| Method and suffix | RPC | Result |
| --- | --- | --- |
| `GET /source` | `DescribeFactoryConfigurationSource` | Return source, status, latest attempt, and last success. |
| `PUT /source` | `ConfigureFactoryConfigurationSource` | Save the selection and queue an immediate attempt. |
| `POST /source:sync` | `SyncFactoryConfigurationNow` | Queue another attempt against the current branch head. |
| `POST /source:disable` | `DisableFactoryConfigurationSource` | Keep configuration and history, and invalidate old work. |

Configure accepts `repositoryId`, the exact `branch`, optional `lineId`, and `manifestPath`.
The manifest path defaults to `.superplane/main.yml`.
Without `lineId`, the existing apply rules select the onboarding line or the only line.
An ambiguous destination fails configuration.
Configure returns `pending` without an initial diff confirmation.
The enable transaction initializes missing public IDs and preserves existing IDs and automation revisions.

Enable and source changes require workspace update permission and verified repository write access.
This requirement also applies to self-hosted installations.
Select the repository from the existing GitHub catalog using a linked GitHub account.
Retry and disable require workspace update permission and do not require working GitHub access.

Normal workspace responses include `configurationSource` so screens can show the active source and status.
This summary does not restrict editing.
The states are `disabled`, `pending`, `syncing`, `successful`, and `failed`.
Source control responses also include the latest attempt with its immutable source snapshot.
The snapshot retains the configuring user separately from each attempt's initiating user.
`successfulSource` identifies the repository and branch of the last successful commit after a source change.
Diagnostics use a file path and one-based line and column when available.
Zero means that a location is unavailable.

Representative API responses are in
[`responses.json`](../../test/fixtures/workspace-configuration-sync/responses.json).
Generated Go and TypeScript clients come from `make pb.gen` and remain ignored by Git.

## Editing while sync is enabled

Workspace editors can save names, stages, automations, settings, and canvas drafts under the existing permissions.
Manual changes remain visible until another successful write changes them.
A matching push or **Sync now** plans against the current workspace and applies the values declared in GitHub.
This includes a manual retry that reads the same Git commit again.

A failed attempt rolls back its configuration changes and preserves intervening manual edits.
Failures remain visible through retries and worker restarts until an attempt succeeds.
Disabling sync preserves the current configuration and invalidates queued or active work for that source.

Revision checks protect editors and the worker when saves overlap.
A stale sync replans against the current workspace.
An editor saving a stale draft receives a conflict and retains the draft input.
Automation YAML clients can send `expected_revision` from their last read to reject a stale update.
Existing API and CLI updates that omit this optional field keep their existing behavior.
Canvas draft and commit permissions remain distinct.

Task repositories, operational settings, runs, approvals, secrets, and connection authorization use their existing permissions.
The optional YAML repository declarations remain informational and must match the destination.
A stale declaration fails validation without reverting a manual repository change.

## Delivery and execution

The signed GitHub App webhook queues matching installation, repository, and branch pushes before it acknowledges delivery.
Tag pushes and unrelated branches or repositories do not queue work.
Every matching branch push is evaluated, including changes only to shared files.
The worker resolves the current head once per attempt and reads regular files from that immutable commit.
It loads only the selected manifest and its referenced files.
Each YAML file is limited to 1 MiB.
A bundle is limited to 8 MiB and 256 unique referenced automation files.
Traversal, symbolic links, submodules, missing files, and incomplete trees fail without configuration changes.

Database claims serialize work per workspace and survive worker restarts.
Queued pushes coalesce toward the current head.
Transient failures use capped backoff.
Invalid YAML and unavailable source errors remain visible until another push or manual retry.
Source changes and disable invalidate old claims before obsolete work can commit.
Configuration, provisioning requests, successful status, and committed changes share one transaction.
Notifications follow commit; failures are recorded after rollback.
A successful no-op records the checked commit without new automation revisions.
Applied configuration does not mean external provisioning has completed.
There is no periodic branch reconciliation.

The worker uses a dedicated tokenless service actor for its workspace.
The actor has no organization role, group, account, or API credential.
The current source generation and database claim provide internal execution authority.
The enabling user's later removal does not remove the workspace's source grant.
Existing grant reconciliation counts enabled sources independently of task repository settings.

## Link the configuring GitHub account

Source setup verifies current GitHub write access against the linked account's GitHub identity.
A cached collaborator record does not authorize setup.
Routine sync reads through the GitHub App installation and does not use a personal OAuth token.

Self-hosted installations need the GitHub OAuth account-linking flow before an editor can select a source.
Configure `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` on the API with the OAuth callback `{BASE_URL}/auth/github/callback`.
Use **Connect GitHub** in workspace repository setup to link the editor's account.
The GitHub App installation and the linked user identity are separate requirements.
See [local third-party setup](connecting-to-3rdparty-services-from-development.md#4-configure-the-github-oauth-app).
The worker does not need these OAuth login keys.

## Deployment

Set `START_FACTORY_CONFIGURATION_SYNC_WORKER=yes` on regular worker processes.
Local development and both Helm charts provide this startup flag.
The charts expose `workers.startFactoryConfigurationSyncWorker` to disable startup.
No runner configuration is required for sync.

Both API and worker processes need the database, messaging, encryption, and GitHub App configuration.
The API receives signed pushes; the worker reads repository content and applies configuration.
Required App keys are `SUPERPLANE_GITHUB_APP_ID`, `SUPERPLANE_GITHUB_APP_SLUG`,
`SUPERPLANE_GITHUB_APP_PRIVATE_KEY`, and `SUPERPLANE_GITHUB_APP_WEBHOOK_SECRET`.
Self-hosted processes can resolve the App saved during installation setup using the same encryption master keys.
For an environment-backed self-hosted App, set `githubApp.secretName` to an existing Secret with those keys.
Keep API and worker encryption master keys consistent.
Preserve `WEBHOOKS_BASE_URL` and the existing database and RabbitMQ configuration.

New App manifests subscribe to `push`.
For each existing App, an App administrator must enable **Push** under **Permissions & events** and save the change.
Confirm delivery to `/api/v1/github/app/webhook` before enabling workspace sync.
Updating the SuperPlane deployment does not update an existing App's subscriptions.

Roll out YAML dependency prerequisites and migrations before this backend.
Then apply sync migrations, chart configuration, API and worker deployment, and App subscription changes.
Validate the backend before activating the settings UI.
The [hosted chart change](https://github.com/superplanehq/helm-chart/pull/101) and
[Launchpad change](https://github.com/superplanehq/launchpad/pull/306) must be reviewed and published separately.
Both prepared changes enable worker startup; the hosted chart preserves GitHub App values from the configured Secret.
Published chart versions, deployed Secret contents, and live App subscriptions remain unverified.
Prepared templates and repository values do not verify deployed Secrets or live App subscriptions.

Public history listing and rollback controls remain outside this interface.

## Manual acceptance with two workspaces

Use an organization with Factory-as-Code enabled, a working sync worker, and GitHub App push delivery.

1. Export workspace A through the CLI and commit its manifest and referenced files.
2. Enable sync for A and confirm initial success without new automation revisions.
3. Add a referenced automation and push. Confirm the board updates without reloading.
4. Configure workspace B with another manifest that references the same automation file.
5. Change only the shared file. Confirm both workspaces update with independent automation records and revisions.
6. Save a YAML-covered value manually in A. Confirm the saved value remains visible.
7. Select **Sync now** without changing the Git commit. Confirm GitHub restores the declared value in A.
8. Confirm B keeps its revision through A's manual edit and retry.
9. Break only A's manifest and push a shared change. Confirm A keeps manual edits while B updates.
10. Reload A during a retry. Confirm the failing file and diagnostic remain visible.
11. Fix and push. Confirm the error clears after success.
12. Save an older open draft after another update. Confirm a conflict preserves the draft input and stored value.
13. Confirm a draft-only user can stage changes but cannot commit them.
14. Change task repositories manually. Confirm stale informational YAML reports an error without reverting the change.
15. Revoke source access. Confirm an editor can inspect, retry, and disable sync.
16. Turn off Factory-as-Code. Confirm inspection, retry, and disable remain reachable under existing permissions.
17. Disable sync during an active attempt. Confirm its late result cannot commit and configuration remains unchanged.
18. Confirm users without workspace update permission cannot configure, retry, or disable sync.
19. Confirm an editor without source write access cannot enable or change the source but can retry and disable.
