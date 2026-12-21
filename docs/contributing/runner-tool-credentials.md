# Runner tool credentials

SuperPlane keeps integration credentials on the server. Prompt tools, the
JavaScript SDK, and the runner CLI use the same execution-scoped access token.

The dispatch worker saves authorization metadata in the encrypted task payload.
It does not send a long-lived tool token to the agent. Queue time does not
consume the access token lifetime.

The runner confirms task receipt before the server starts the task. Failed
deliveries stay reserved so a reconnect can receive them again. The runner then
requests its first token, with at most three attempts for temporary errors.
Each token lasts at most five
minutes and cannot outlive the task timeout. The runner renews it after three
minutes. Only the runner process credential can request another token through
`POST /runner/v1/tasks/{task_id}/access-token`.

The runner writes the current token to a private file. SDK, CLI, MCP, and planning
helpers read `SUPERPLANE_RUNNER_TOKEN_FILE` before each request. Docker tasks
receive a read-only directory mount, so atomic file replacement remains visible.
New managed tasks do not receive `SUPERPLANE_RUNNER_TOKEN`,
`SUPERPLANE_RUN_TOKEN`, or `SUPERPLANE_ARTIFACT_TOKEN` environment values.

Renewal cannot add permissions or change the selected integration connections.
The API checks execution state on every tool request. Cancellation and completion
stop further calls even before token expiry. If renewal remains unavailable at
expiry, the runner stops execution and removes the credential file.

An agent with shell access can read its current token. This design limits the
lifetime of a copied credential; it does not isolate hostile processes. Model
provider sessions, Git credentials, selected automation secrets, and external
MCP authentication use separate credentials.

## Deployment

This change affects the public API, Runner API, dispatch workers, and runner
binary. It adds no environment keys, infrastructure services, database migration,
or Secret values. The existing JWT signing and task encryption configuration
must remain available to the server processes.

1. Deploy compatible API and Runner API processes.
2. Publish and deploy the updated runner image to each affected fleet.
3. Deploy dispatch workers that create managed-credential tasks.

The runner advertises `runner_token_rotation_v1` and `runner_task_receipt_v1`
in its WebSocket handshake.
Older runners receive an explicit upgrade error for new managed tasks. There is
no fallback to a long-lived credential. Existing tasks retain their original
credentials until they finish or expire, with active-run checks on older routes.

The local environment and both Helm charts already route `/runner/v1` to the
Runner API. No chart or Launchpad Secret change is required. A new runner release
and fleet rollout are required before dispatch workers activate this path.
Roll back dispatch workers before API processes or runners. Retain the compatible
API and runners until managed tasks finish.
