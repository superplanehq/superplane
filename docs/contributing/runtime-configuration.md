# Runtime configuration

SuperPlane reads a small set of environment variables at runtime to tune execution limits. These apply to self-hosted deployments.

## Execution limits

| Variable | Default | Description |
| --- | --- | --- |
| `SUPERPLANE_MAX_EMIT_COUNT` | `100` | Maximum number of events a single component execution may emit at once. Applies to fan-out components such as **For Each** (one event per array item) and **Read Memory** when emit mode is **One By One**. |
| `SUPERPLANE_MAX_PAYLOAD_SIZE` | `524288` (512 KiB) | Maximum serialized size of an emitted event payload, in bytes. |

Invalid or non-positive values are ignored; the default is used instead.

Set these on the SuperPlane API and worker processes. Changes take effect on the next process start (or immediately on the next read, depending on the variable).

## Parallel runner limit

Installation admins set **Parallel runner limit** in **Billing plans**. It limits
queued, reserved, and running tasks across an organization's workspaces and
fleets. Billing disabled or an absent limit means unlimited capacity.

Tasks wait in `pending` until the organization scheduler acquires a slot.
They then become `queued` and ready for a runner. Fleet Manager scales for
queued tasks. Queue-wait metrics exclude time spent pending.

Set `START_RUNNER_TASK_SCHEDULER=yes` on runner-worker processes.

## Password sign-in limits

Password sign-in limits apply per email address and client network. Each IPv4 address or IPv6 `/64` network has a separate limit for that email address.
If the API is behind a reverse proxy, set `TRUSTED_PROXIES` on the API to the proxy addresses or CIDRs.
Otherwise, clients behind the same proxy share one limit per email address.
For Coolify, see [Trusted proxy](../../deploy/coolify/README.md#trusted-proxy).

## MCP client registration retention

The public registration endpoint allows 120 new registrations per installation in a rolling hour.
Each IPv4 address or IPv6 /64 network can register up to 10 clients in that hour.
If the API is behind a reverse proxy, set `TRUSTED_PROXIES` to the proxy addresses or CIDRs.
Otherwise, clients behind the same proxy share one quota.

The single-host installer trusts only the bundled Caddy address on a dedicated network.
If that subnet overlaps another network, set `SUPERPLANE_CADDY_SUBNET` in the Compose `.env` file.
Set `SUPERPLANE_PROXY_IP_RANGE` to a smaller CIDR in that subnet for dynamic addresses.
Set `SUPERPLANE_CADDY_IP` to an unused address in the subnet, outside the dynamic range.

Set `SUPERPLANE_MCP_REGISTRATION_RETENTION=yes` on the API and cleanup workers.
This removes registrations that users do not approve within 24 hours.
The default is `no`. No new service or secret is necessary.
For Coolify, set this variable in the deployment environment and redeploy.

1. Apply the database migrations.
2. Deploy the updated API and workers with retention off.
3. After all API replicas support approval of provisional registrations, enable retention on the API and workers.

For the in-repository chart, set `mcpRegistrationRetention: true`. For hosted deployments, add the same default-off value to `superplanehq/helm-chart`.
Pass it to the API deployment and the deployment that runs `START_NODE_REQUEST_CLEANUP_WORKER`.
Set the value in `helm/staging/values.yaml` and `helm/production/values.yaml` in `superplanehq/launchpad` after each API rollout.

Before rolling back to an API that cannot protect approved clients, switch retention off on all API replicas and workers.
Wait for that rollout to finish. Then clear the remaining provisional expiries before you roll back the API:

```sql
UPDATE mcp_oauth_clients SET provisional_expires_at = NULL WHERE provisional_expires_at IS NOT NULL;
```
