# Sync workspace configuration from GitHub

GitHub sync applies an existing workspace manifest after matching branch pushes.
The Factory-as-Code experimental feature must be enabled for the organization.
The source repository can differ from the workspace task repositories.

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
Validate the backend before activating the settings UI in #9572.
The hosted chart and launchpad companion changes must be reviewed and published separately.
Prepared templates and repository values do not verify deployed Secrets or live App subscriptions.

Before landing, use the API to configure two workspaces with distinct names and shared automation files.
Push a shared-file change, invalid YAML, and a correction.
Confirm independent automation records, preserved last valid state, visible failures, and recovery.
Also check disable during an active attempt and source-only grant cleanup.
Public history listing, rollback controls, and the settings UI follow in separate tasks.
