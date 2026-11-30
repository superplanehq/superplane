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
YAML-covered editing locks when the server enables sync, including when the first attempt fails.

Only workspace editors with verified write access to the source repository can enable sync or change its source.
The source does not need to be a workspace task repository.
SuperPlane uses the selected source connection to read its files.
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
| Disabled | Sync does not manage the workspace. |
| Pending | SuperPlane queued a check of the watched branch. |
| Syncing | SuperPlane is checking or applying the selected configuration. |
| Successful | The last checked commit passed validation and application, including a no-op. |
| Failed | The latest attempt failed. The workspace retains its last applied configuration. |

A failure before the first success keeps the original workspace configuration.
A failure after a success keeps that successful configuration.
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

Use **Disable sync** to keep the current configuration and restore manual editing.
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
| `POST /source:disable` | `DisableFactoryConfigurationSource` | Keep configuration and history, invalidate old work, and restore editing. |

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

Normal workspace responses include `configurationSource` for the same editing policy across screens.
The states are `disabled`, `pending`, `syncing`, `successful`, and `failed`.
Source control responses also include the latest attempt with its immutable source snapshot.
The snapshot retains the configuring user separately from each attempt's initiating user.
`successfulSource` identifies the repository and branch of the last successful commit after a source change.
Diagnostics use a file path and one-based line and column when available.
Zero means that a location is unavailable.

Representative API responses are in
[`responses.json`](../../test/fixtures/workspace-configuration-sync/responses.json).
Generated Go and TypeScript clients come from `make pb.gen` and remain ignored by Git.

## Managed fields

While sync is enabled, manual requests cannot change these fields:

- Workspace name.
- Stage membership, order, public identity, name, runner binding, and auto-advance.
- Automation membership, public identity, name, placement, template reference, connection bindings, and supported settings.
- Custom automation definitions and direct execution graph, source, or version changes.

A mixed request that changes a managed field fails atomically.
The API returns `FailedPrecondition` with reason `WORKSPACE_CONFIGURATION_MANAGED`.
Invalid YAML and unavailable sources keep this protection active.
Administrative template resets preserve supported settings and bindings.

Repository settings, line concurrency, tasks, approvals, runs, secrets, and connection authorization remain available.
Export, plan, retry, and disable also remain available.
Repository information in YAML is read-only.
If repository settings change, refresh the exported information or omit it from the manifest.
A stale repository snapshot fails validation without reverting those settings.

Changing the workspace model source rewrites covered automations and is unavailable while sync is enabled.
Model availability policy and provider authorization remain editable.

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
Source changes and disable invalidate old claims before restoring editing.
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
The hosted chart and launchpad companion changes must be reviewed and published separately.
Prepared templates and repository values do not verify deployed Secrets or live App subscriptions.

Public history listing and rollback controls remain outside this interface.

## Manual acceptance with two workspaces

Use an organization with Factory-as-Code enabled, a working sync worker, and GitHub App push delivery.
Keep the workspace open during the checks to verify automatic status and configuration refresh.

1. Create workspace 1 manually and configure its task repositories.
2. Export its configuration through the CLI.
3. Commit the export as `.superplane/workspace-1.yml`, with its referenced files.
4. In workspace 1 settings, select that repository, branch, and file, then enable sync.
5. Confirm initial success without configuration changes or new automation revisions.
6. Add `.superplane/automations/review.yml` and reference it from the manifest with a stable automation ID.
7. Push the change and confirm the automation appears without a manual refresh.
8. Create workspace 2 manually and configure its repositories through workspace settings.
9. Copy the manifest to `.superplane/workspace-2.yml`, retaining matching repository information or omitting the optional section.
10. Configure workspace 2 to watch the copied manifest and the same shared automation file.
11. Confirm the destinations have independent automation records and workspace keys.
12. Change only the shared automation file and push.
13. Confirm both workspaces update without a manual refresh.
14. Break only workspace 1's manifest and change the shared file again.
15. Confirm workspace 1 retains its last valid configuration while workspace 2 updates.
16. Confirm workspace 1 shows the persistent error and actual file, field, and available location details.
17. Confirm protected controls remain disabled during the failure, including an editor or dialog opened before sync was enabled.
18. Confirm tasks, approvals, manual runs, secrets, connection authorization, export, plan, and excluded settings remain usable.
19. Change repository settings manually and confirm sync never reverts them.
20. Confirm stale informational YAML produces an error, then recover with fresh repository information or an omitted section.
21. Fix the manifest and push, or select **Sync now** after the correction.
22. Confirm successful processing clears the workspace error indicator.
23. Delete the watched file or branch, then revoke GitHub access in a separate recovery check.
24. Confirm editors can still reach **Sync now** and **Disable sync** for each failure.
25. Disable sync and confirm the server preserves configuration and restores manual editing.
26. Check a user without workspace update permission cannot enable, change, retry, or disable sync.
27. Check an editor without source write access cannot enable or change sync but can retry and disable.

Also check disable during an active attempt and source-only repository-grant cleanup through the backend acceptance scenario.
