# Fleet Manager

This process reconciles SuperPlane runner demand with configured infrastructure
providers. A fleet can use AWS, Azure, GCP, Docker, or Daytona. One Fleet
Manager manages installation fleets or fleets in one organization.
It cannot mix these scopes.

Omit the top-level `organization` to manage installation fleets. Set it to an
organization slug or UUID to manage only that organization's fleets. Each fleet
inherits this scope. Fleet Manager resolves the reference at startup and uses
the canonical UUID for API requests and resource ownership. Display names are
not accepted. Fleet Manager uses the organization management API when this field
is set. An unknown organization or an authorization error never selects
installation fleets instead.

```yaml
id: customer-runners
superplaneUrl: https://app.superplane.com
organization: acme
fleets:
  - id: builds
    provider: docker
    warmCapacity: 1
    maxCapacity: 10
    docker:
      image: ghcr.io/superplanehq/runner:v0.2.1
      architecture: amd64
```

This example targets an existing fleet when the binary starts directly.
The container entrypoint runs `sync-fleets` first. That command also requires
`runnerVersion` and `spec` on each fleet. See
[`config.organization.example.yaml`](config.organization.example.yaml) for a
complete container configuration. The sync command creates or updates fleets
only within the selected scope. Automatic synchronization failures are logged
and do not prevent Fleet Manager from starting. An explicit `sync-fleets`
command still returns a failure status when synchronization fails.

### Cursor subscription tasks

Use an ephemeral installation fleet for Cursor subscription tasks.

1. After the runner changes reach `main`, run **Prepare Runner Release**
   with an unused `RELEASE_VERSION`.
2. Build the [AWS](../../release/runner/packer/aws/README.md),
   [Azure](../../release/runner/packer/azure/README.md), and
   [GCP](../../release/runner/packer/gce/README.md) images from the release
   source commit. These builds run `check-cursor-sdk` as the runner user.
3. Set the test fleet's `runnerVersion` and image reference to the same release.
   For Docker, use `ghcr.io/superplanehq/runner:<release-version>`.
4. Run `check-cursor-sdk` as the runner user. Confirm SDK version `1.5.3`.
   Confirm that the runner advertises `cursor_subscription_proxy_v1`, task
   receipt, and token rotation. The runner advertises Grok Build support after
   its SDK check succeeds. No fleet capability setting is required.
5. Verify HTTPS access from the API and runner API to `api.cursor.com` and
   `api2.cursor.sh`. Use the existing `ENCRYPTION_MASTER_KEYS` and
   `JWT_SECRET`. Do not put a member key on a runner.
6. Connect a test account in an isolated workspace and refresh its model list.
   Run a Grok Build task through the deployment's normal ingress.
   Confirm that events arrive through `/runner/v1/cursor-subscription` before
   the task finishes. Check that the task completes successfully.

Repeat the live check for each image before you enable production dispatch.
If the installation has a hosted default model, enable `cursor` only for
the test organization during verification. Without a hosted default, Grok
Build is available without this flag. Keep production dispatch paused until
verification succeeds.

Update all runner API replicas before deploying workers. Older runner APIs can
still require a fleet capability setting. They can also reject an explicit
empty model variant when the model has a default variant. If the runner API
and workers share a deployment, drain active Cursor tasks and pause Cursor
dispatch until the update is complete.

Apply the schema migrations through `20261218100548` before you deploy the API.
Run history reads the requested model and variant from the saved canvas run.
Usage reports read the funding member from node execution metadata.
When that metadata expires, the report shows the funding member as unknown.

Before rollback, restore the previous model sources and owners. Keep the
schema and migration files in the rollback release.

## Download Fleet Manager

Select a `fleet-manager/vX.Y.Z` release and download the archive for your
operating system and processor. [GitHub Releases](https://github.com/superplanehq/superplane/releases)

| Host | Archive |
| --- | --- |
| macOS with Apple Silicon | `fleet-manager-darwin-arm64.tar.gz` |
| macOS with an Intel processor | `fleet-manager-darwin-amd64.tar.gz` |
| Linux on ARM64 | `fleet-manager-linux-arm64.tar.gz` |
| Linux on x86-64 | `fleet-manager-linux-amd64.tar.gz` |

Use `checksums.txt` from the same release to verify the archive. Extract it to
get the `fleet-manager` executable. If you use the Docker provider directly on
macOS, Fleet Manager needs a working local Docker CLI and daemon.

## Install the Linux systemd service

Extract the Linux archive for the manager host. From that directory, install
the bundled binary and start Fleet Manager with your prepared configuration.
The unit requires systemd 247 or later.

```bash
sudo ./install.sh --config /path/to/fleet-manager.yaml
sudo systemctl status fleet-manager --no-pager
```

On first install, enter the API token at the hidden prompt. For an unattended
install, add `--token-file /path/to/token`. The file must contain one token
on one line. Add `--docker` for access to the local Docker socket.
Before you use `--docker`, install the Docker CLI, start the Docker daemon,
and make sure the `docker` group can access the socket.

To upgrade, extract the new Linux archive and run `sudo ./install.sh` from
that directory. The installer keeps the configuration in
`/etc/superplane/fleet-manager.yaml` and the credentials in
`/etc/superplane/fleet-manager.env`. Supply `--config` or `--token-file`
to replace the corresponding input. The installer restarts the service.

## Configure Fleet Manager

Set `FLEET_MANAGER_CONFIG` to the JSON or YAML configuration body, or set
`FLEET_MANAGER_CONFIG_FILE` to a configuration path. `FLEET_MANAGER_CONFIG`
takes precedence when both variables are set. File configuration accepts JSON
files with a `.json` extension and YAML files with a `.yml` or `.yaml`
extension. The default file path is `/etc/superplane/fleet-manager.yaml`.

`INSTALLATION_ADMIN_TOKEN` overrides `installationAdminToken` from either
configuration source. `FLEET_MANAGER_API_TOKEN` overrides that value when
it is set. Single-host installations write the same generated token to
both variables so current Fleet Manager releases can read it. The token
generated for single-host installations has access only to installation fleets.
For organization fleets, set `FLEET_MANAGER_API_TOKEN` to a personal API token
for an organization administrator. When billing is enabled, give the organization access to
Self-hosted runners through its plan or an organization grant. The legacy YAML field
`installationAdminToken` remains accepted, but environment injection avoids
storing the token in the configuration file.

Set the top-level `id` to a stable identifier for the Fleet Manager
deployment. AWS and Azure providers apply it as the
`superplane_fleet_manager_id` resource tag and use it with the fleet ID to
find owned runners. GCP providers apply it as the
`superplane_fleet_manager_id` instance label. Docker providers apply it as
the `superplane.fleet-manager-id` container label. Give each Fleet Manager a
stable unique `id`. Organization managers derive an ownership ID from the
organization UUID and manager ID. The derived value is `org-` followed by a
32-character hash. Provider resources and logical runners use that same value.
This keeps discovery separate when organizations use identical manager and fleet
IDs. Keep both identifiers stable across restarts. Changing scope does not adopt
existing machines.

If provider permissions restrict the `superplane_fleet_manager_id` tag, use the
derived ownership ID in those restrictions for an organization manager. Existing
installation policies keep their configured manager ID.

Docker discovery requires this Fleet Manager's ownership label and the matching
fleet label, including for containers on a previous network. Containers without
an ownership label or with another manager's label are excluded. Older unlabeled
containers require manual cleanup.

Each AWS fleet can define additional `resourceTags`. Fleet Manager applies
them to runner instances and root volumes. Additional tags cannot override the
reserved name, Fleet Manager, fleet, runner, runner version, or architecture
tags. The legacy `superplane_managed_runner` tag is also reserved and omitted
from new resources. A fleet can define at most 44 additional tags because EC2
allows 50 tags per resource and Fleet Manager applies six reserved tags.

Cloud installations use a personal API token that belongs to an installation
administrator. Single-host installations use the generated fleet token.
The Fleet Manager sends the token as an HTTP bearer token. Runner instances
receive only their short-lived registration token.

The local Compose service waits for owner setup and manages a development
token automatically. It does not require `INSTALLATION_ADMIN_TOKEN`.

Cloud fleets require `runnerReleaseBaseUrl`. For versioned Runner releases, use
the GitHub Releases URL template:

```text
https://github.com/superplanehq/superplane/releases/download/runner%2F{version}
```

Fleet Manager replaces `{version}` with the fleet's exact Runner version. A
base URL without the placeholder continues to use this layout:

```text
<runnerReleaseBaseUrl>/<release-id>/runner-linux-amd64.tar.gz
<runnerReleaseBaseUrl>/<release-id>/runner-linux-arm64.tar.gz
<runnerReleaseBaseUrl>/<release-id>/checksums.txt
```

Set the fleet's `runnerVersion` to an immutable release ID. Supported IDs are
`sha:<40-character-lowercase-git-sha>` and `v<semantic-version>`, for example
`sha:0123456789abcdef0123456789abcdef01234567` or `v1.2.3`.
SHA builds require a clean checkout whose `HEAD` matches the release ID, and
the uploader resumes partial SHA releases only after hashing the existing
object bytes and verifying that they match the local artifacts. A published
`checksums.txt` marks the release complete and prevents later uploads.
SHA uploads require an AWS CLI v2 release that supports
`s3api put-object --if-none-match`.

Each archive contains the runner binary and `install.sh`. Fleet Manager reads
the selected archive checksum from `checksums.txt`. AWS bootstrap downloads
the archive, verifies its SHA-256, extracts it, and runs the bundled installer.
Set `aws.region` on every AWS fleet. Fleet Manager currently uses one AWS
SDK credential configuration and creates a regional EC2 client for each fleet.

Set `aws.taskEgress.mode` for each AWS fleet. Use `public` for public web
access, `allowlist` for exact DNS names and ports, or `offline` for no task
internet access. An omitted mode preserves existing behavior. An empty
destination list disables internet access unless the mode is `public`.
The separate `aws.taskEgress.images` list accepts only fully qualified image
digests. See [EC2 task isolation](ec2-task-egress-handoff.md) for the network
requirements and rollout procedure.

Set `aws.cloudWatch.logGroupName` on a fleet to send
runner output, system journal entries, and cloud-init logs to CloudWatch Logs.
The runner AMI must contain an Amazon CloudWatch Agent with native `journald`
support. Fleet Manager writes the runtime agent configuration and uses the
fleet's `aws.region`. The runner stream uses the EC2 instance ID. System and
cloud-init streams use that ID with `/system`, `/cloud-init`, or
`/cloud-init-output` appended. The agent starts before the runner. See the
[AWS runner AMI guide](../../release/runner/packer/aws/README.md#system-logs)
for queries and rollout requirements.
Logging setup is best effort and does not prevent the runner from starting.
The log group must already exist, and `aws.iamInstanceProfile` must name an
instance profile that permits `logs:CreateLogStream`, `logs:DescribeLogGroups`,
`logs:DescribeLogStreams`, and `logs:PutLogEvents` for that log group. The
example configuration uses a placeholder profile name with this expected
access.

The same instance profile enables Session Manager access when its EC2 role
allows `ssm:UpdateInstanceInformation` and the
`ssmmessages:CreateControlChannel`, `ssmmessages:CreateDataChannel`,
`ssmmessages:OpenControlChannel`, and `ssmmessages:OpenDataChannel` actions.
Its trust policy must allow EC2 to assume the role. The example sets
`aws.iamInstanceProfile` to `superplane-runner-instance-profile` and leaves
`aws.keyName` empty because Session Manager does not require an SSH key.

Set `azure.dataCollectionRuleId` for optional system, runner, and cloud-init
logs. See the [Azure logging guide](../../release/runner/packer/azure/README.md#system-logs)
for setup and queries.

Azure fleets also require `runnerReleaseBaseUrl`. Bootstrap uses the same
archive layout and `install.sh` flow as AWS. Set `azure.imageId` to one of
these IDs:

- `/CommunityGalleries/<gallery>/Images/<image>/Versions/<version>`
- `/SharedGalleries/<gallery>/Images/<image>/Versions/<version>`
- a Compute Gallery resource ID

Set `azure.vmSize` to a Trusted Launch size. `Standard_D2ds_v4` is the
default for amd64. An arm64 fleet must set `azure.vmSize`. Set
`azure.ephemeralOSDisk` to `true` only when that size has a local SSD.
Fleet Manager creates one virtual machine per runner. It places the NIC on
`azure.subnetId`, applies `azure.networkSecurityGroupId`, and assigns
`azure.identityId`. It does not give the VM a public IP.

Set `azure.zones` from `az vm list-skus --location <region> --size <vmSize>`
in the subscription that owns the VMs. Zone numbers differ by subscription.
Leave `azure.zones` empty when the region or size has no availability zones.
Fleet Manager then creates the VM with no zone. When zones are set, Fleet
Manager retries the next zone when Azure reports insufficient capacity.

See `config.azure.example.json` for a complete Azure fleet.

GCP fleets also require `runnerReleaseBaseUrl`. Bootstrap uses the same
archive layout and `install.sh` flow as AWS. Fleet Manager uses Application
Default Credentials, for example GKE Workload Identity. The credential needs
`roles/compute.instanceAdmin.v1` in `gcp.projectId`.

Fleet Manager creates one Compute Engine instance per runner. It sends the
bootstrap script as `user-data` metadata, and cloud-init runs it once at
first boot. Set `gcp.image` to an image or image family from
`release/runner/packer/gce`. Set `gcp.subnetwork` to a subnetwork with Cloud
NAT. Instances get no external IP address. Set `gcp.zones` to the zones that
the fleet may use. Fleet Manager tries the next zone when a zone has no
capacity.

`gcp.machineType` defaults to `e2-standard-4` for amd64 and `t2a-standard-4`
for arm64. `gcp.diskType` defaults to `pd-balanced`. Leave
`gcp.serviceAccountEmail` empty to start instances without a service
account. Runner tasks then cannot get Google Cloud credentials from the
metadata server. Use `gcp.networkTags` to apply firewall rules.

Set `gcp.cloudLogging: true` for optional system, runner, and cloud-init logs.
See the [GCP logging guide](../../release/runner/packer/gce/README.md#system-logs)
for service account permissions, setup, and queries.

GCP labels allow only lowercase letters, digits, underscores, and dashes. The
top-level `id` and each GCP fleet `id` must follow that rule. Fleet Manager
reserves the `superplane_fleet_manager_id`, `superplane_fleet_id`, and
`superplane_runner_arch` labels. It stores the runner ID and runner version in
instance metadata.

See `config.gcp.example.json` for a complete GCP fleet.

Docker fleets use a configured runner image instead of a release artifact.
The local development configuration uses the tool-rich
`superplane-runner-local:dev` image.

Docker fleets can also configure the container process:

| Field | Behavior |
| --- | --- |
| `docker.init` | Set `true` to add Docker's init process for signal forwarding and child process cleanup. |
| `docker.user` | Override the image user with a username, UID, or `UID:GID`. An empty value keeps the image user. |
| `docker.entrypoint` | Override the entrypoint with an executable and its arguments. An empty list keeps the image entrypoint. |

Fleet Manager passes each entrypoint item as a separate argument. It appends
the runner's `--url` and `--registration-token-file` arguments after the configured
entrypoint arguments. It does not interpret shell expressions or remove empty arguments.
Use a runner image that supports `--registration-token-file` before you update Fleet Manager.

For example, keep Docker's init process as root and run the released runner
as `node` through `setpriv`:

```yaml
docker:
  image: ghcr.io/superplanehq/runner:<runner-release>
  architecture: amd64
  network: superplane_default
  runnerApiUrl: http://app:8000
  init: true
  user: "0:0"
  entrypoint:
    - /usr/bin/setpriv
    - --reuid=node
    - --regid=node
    - --init-groups
    - /usr/local/bin/runner
```

The init process runs as root. The runner and task commands use the image's
`node` user. This configuration uses the released runner image without
building another image.

### Daytona fleets

Fleet Manager creates one ephemeral Daytona v2 sandbox per runner.
Import a pinned SuperPlane runner image into your Daytona project.
Use the Daytona image ID and region that match the imported image.
The image entrypoint must start the runner, and the binary version must match
the fleet's `runnerVersion`. The released SuperPlane runner image includes
the entrypoint and tools for host-mode tasks.

Cloud bootstrap data and Daytona sandbox configuration can retain consumed
registration grants until resource deletion. The runner removes the local
grant file or clears the legacy environment variable before it accepts tasks.

```yaml
fleets:
  - id: sandbox-amd64
    runnerVersion: v1.2.3
    provider: daytona
    warmCapacity: 0
    maxCapacity: 1
    spec:
      operatingSystem: linux
      architecture: amd64
      cpuMillicores: 2000
      memoryMb: 4096
      diskGb: 10
      capabilities: []
    daytona:
      imageId: img_replaceWithYourImageID
      architecture: amd64
      region: us-east
      lifetimeSeconds: 7200
```

Match the fleet spec to the resources available in your Daytona project.
Daytona applies its default sandbox size. Set a lifetime that covers runner
startup, idle time, and task execution. Daytona deletes the sandbox at the
deadline, even if a task is active. The project's limits apply.
Start with zero warm capacity for runners that must have their full lifetime
available when they take a task.

Daytona queues a sandbox when it has no free capacity. Fleet Manager gives the
sandbox nine minutes to start, because a runner must register within ten
minutes. If the sandbox does not start in time, its create fails. Fleet Manager
then creates a new runner if a task still waits.

Allow outbound HTTPS from the sandbox to the Runner API and the services
that its tasks use. For local development, use a SuperPlane URL that Daytona
can reach. Docker execution also requires a Docker daemon inside the sandbox.

Set `DAYTONA_API_KEY` only on the Fleet Manager process. Use a project API key
with `read:sandboxes`, `write:sandboxes`, and `delete:sandboxes`.
For Helm, set `daytona.apiKeySecretRef` to the name and key of an existing
Secret in the release namespace. See the
[chart configuration](../../release/fleet-manager-chart/README.md#daytona-authentication).
For a binary or local Compose process, set `DAYTONA_V2_API_URL` if you use a
Daytona v2 API endpoint other than `https://api.daytona.com`.

Queue a host-mode task on the fleet. Confirm that the runner registers, the
task returns logs and a result, and Daytona removes the sandbox afterward.

### Runner registration and capacity

The runner sends OS, architecture, and hostname as registration fields. The
server records the registration request's IP in the runner's `ip` field when available.
It uses the rightmost `X-Forwarded-For` address from the ingress proxy, or the
connection peer address for direct requests. Fleet Manager adds the
`fleet_manager_id` tag. Use `--tag key=value` more than once, or set `--tags`
or `RUNNER_TAGS` to comma-separated `key=value` pairs. Quote a pair as a CSV
field if its value contains a comma. Use `--tags-from-ec2-metadata` or
`--tags-from-gcp-metadata` to add cloud instance tags. AWS Fleet Manager enables
EC2 tags for its runners. The admin runner list and describe API return the
host fields and tags.

Fleet Manager creates unbound ephemeral runners. An idle runner can reserve the
next queued task. The target capacity is the number of queued tasks plus
`warmCapacity`. Set `warmCapacity` to the number of idle runners that the
fleet must keep when no tasks are queued. Set `maxCapacity` to limit the total
number of pending, idle, and busy runners. A value of `0`, or no value, permits
unlimited capacity. Set `warmCapacity` and `maxCapacity` to the same positive
value for a fixed-size fleet.
