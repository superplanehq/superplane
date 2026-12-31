# Upgrade the OpenCode runner

OpenCode 1.18.31 can exhaust an EC2 task's memory. Runner v0.10.1
contains the task and reports its peak memory and limit. The OpenCode 2.7.0
migration is a candidate repair until the staging comparisons pass.

## Components

The API and workers supply the OpenCode and RoboRev task scripts. Deploy
those components first. The scripts select V1 or V2 arguments and configuration
from the installed CLI version. Existing V1 workers can continue to run.

OpenCode itself is installed in the runner Docker image and cloud images.
Build new amd64 and arm64 images with the same pinned version. The image
builders verify the installed CLI. OpenCode 2 runs with a private server and
task-specific data directories. V2 does not provide LSP diagnostics. Use the
repository's compiler, lint, and typecheck commands.

The runtime needs the existing provider credentials, provider endpoint,
proxy variables, and TLS certificates. Proxied runners use curl to fetch the
catalog. The runner images already include curl. OpenRouter needs HTTPS access to
models.opencode.ai for the model catalog. The API and workers need no new
Secret keys or environment variables. Launchpad staging configuration includes this
catalog host. Launchpad production configuration permits public task egress. Hosted and self-hosted
Helm charts need no new values. The API supplies SUPERPLANE_RESULT_SIZE_LIMIT
from the configured payload limit. Deploy the API and worker scripts together.

Run local CLI integration tests with SUPERPLANE_TEST_OPENCODE_BIN set to the
installed executable. These tests use a local mock provider. They verify real
tool execution, session continuation, usage accounting, permission enforcement,
configuration rejection, and cancellation. They make no paid model calls.

## Staging comparisons

Use the historical run configurations and repository revisions from these
tasks in the SuperPlane workspace.

- SUPER-1991, failed Implement run 4b5e9242-753b-4128-a864-68c0422ede18.
- SUPER-2037, failed Review run eb4d36d5-e62c-4967-b02e-594321d8a728.
- SUPER-1969, failed Merge Confidence run d95ab550-a9a6-4bb9-b43f-1ab403808576.

Copy only the task inputs needed for the comparison. Use staging credentials.
Keep the model, reasoning effort, instance size, network policy, and checkout
revision equal. Disable GitHub publication and production task updates.

Run each workload three times on the existing V1 image and three times on the
candidate V2 image. Record model cost, completion, duration, and peak memory.
If memory growth repeats, compare snapshots on and off, then compare provider
routes separately. Keep heap captures in the controlled test environment.

The runner logs task memory samples every ten seconds. Each sample includes
task ID, current bytes, peak bytes, limit, OOM kills, and up to three processes
ordered by RSS. Process records contain PID and RSS bytes.
They contain no command arguments or environment values. The task completion
log retains the final memory measurement. OpenCode logs its installed version
and emits a progress heartbeat with its last event and tool name. Managed
RoboRev jobs send separate progress updates to the prompt every minute.

## Release and rollback

1. Merge and deploy the compatible task scripts to the API and workers.
2. Publish the next unused runner patch release with the memory sampler.
3. Build the runner Docker image and new cloud images from the same source.
4. Open a Launchpad PR with the staging image reference. Link the application PR.
5. Update the staging fleet's runner version and replace idle workers.
6. Verify registration, proxy/TLS access, cancellation, logs, and results.
7. Require nine successful V2 workload runs with no OOMs before production.
8. Open a production Launchpad PR with the image references and staging evidence.
9. Update e1-large-amd64 first. Observe 20 completed OpenCode tasks before expanding.

An OOM or lifecycle regression pauses expansion. Restore the prior AMI and
runner version, then replace idle workers. Active tasks finish on their
original image. The compatible task scripts support the previous V1 runtime.

Fleet Manager v0.5.0 can use the new images. Publish images before changing
Launchpad references. Prepared configuration does not establish a deployed
release. Record release URLs, image IDs, companion PRs, and rollout receipts.
