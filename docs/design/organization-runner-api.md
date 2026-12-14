# Organization runner API

A fleet is a group of runners that can execute the same kind of task. An installation
fleet provides shared capacity. An organization fleet lets a team run tasks on its
own machines. A task selects a fleet, and a runner in that fleet reserves the task.

## Which fleets can a task use?

Fleet Settings and the task editor use different lists. Fleet Settings shows the
fleets the organization manages. The task editor shows the fleets it can select.

| Fleet | In Fleet Settings (`GET /fleets`) | In the task editor (`GET /fleets/available`) |
| --- | --- | --- |
| Enabled installation fleet | No | Yes |
| Enabled fleet owned by this organization | Yes | Yes, if the organization has self-hosted runner access |
| Disabled fleet owned by this organization | Yes | No |
| Fleet owned by another organization | No | No |

With billing enabled, the **Self-hosted runners** plan feature
(`organization_runners`) or an explicit organization grant gives access. With
billing disabled, organizations have access by default. Access lets an authorized
user create and configure fleets. The caller still needs organization permissions.

## How does a runner start and receive work?

For example, an organization with an enabled fleet named `linux-build` can start
a reusable runner directly on a machine. Fleet Manager can automate the provisioning.

```mermaid
sequenceDiagram
    participant A as Organization administrator
    participant API as Organization API
    participant R as Runner process
    participant G as Runner API
    A->>API: POST /runners for linux-build
    API-->>A: registrationToken, registrationExpiresAt, runnerApiUrl
    A->>R: Start the runner on the host
    R->>G: POST /runner/v1/register with the token
    R->>G: Request work
    G-->>R: Task reserved for this runner
    R->>G: Upload logs and report completion
    G-->>R: Acknowledge completion
```

1. Send `{"fleetId":"linux-build","ephemeral":false}` to `POST /runners`.
2. On the host, set `RUNNER_API_URL` to the returned `runnerApiUrl` and
   `RUNNER_REGISTRATION_TOKEN` to the returned `registrationToken`.
3. Start the runner before `registrationExpiresAt`. Use the server root URL
   from the response. The runner adds the registration path.
4. After the server acknowledges completion, a reusable runner waits for another
   task. An ephemeral runner exits.

## What happens when access ends?

Removing the last source of organization access stops new work on its fleets.
Disabling one fleet has the same effect on that fleet. The outcome depends on
whether a runner has already reserved the task and registered.

| State at the time of the change | What happens next |
| --- | --- |
| Pending task | Stays pending on its selected fleet. |
| Queued task, no runner assigned | The scheduler returns it to pending and releases its organization slot. It can run on the same fleet when access returns. |
| Runner created, token still unused | Registration fails, even if the runner already has a reservation. Timeout or termination cleanup releases the reservation. |
| Registered runner with a reserved or running task | The runner can finish that task. Reconnect, log upload, cancellation, and completion remain available. |
| Idle runner | Receives no new assignments. |

Authorized users can still inspect fleets, runners, task history, and logs.
They can also terminate runners and confirm provider cleanup. For example, if
access ends halfway through a build, that build can finish while the next queued
build releases its slot and waits.

## API reference

All routes in these tables are relative to `/api/v1/organizations/{id}`.

| Fleet operation | Request |
| --- | --- |
| List fleets owned by the organization, including disabled fleets | `GET /fleets` |
| List fleets available for task selection | `GET /fleets/available` |
| Create a fleet | `POST /fleets` |
| Inspect or update a fleet | `GET /fleets/{fleet_id}` or `PATCH /fleets/{fleet_id}` |
| Inspect runnable demand and runner counts | `GET /fleets/{fleet_id}/capacity` |
| List tasks on a fleet | `GET /fleets/{fleet_id}/tasks` |

| Runner operation | Request | Fleet identifier |
| --- | --- | --- |
| Create a runner and get a registration token | `POST /runners` | `fleetId` in body |
| List runners in a fleet | `GET /runners` | `fleet_id` in query |
| Inspect a runner | `GET /runners/{runner_id}` | `fleet_id` in query |
| Request termination | `DELETE /runners/{runner_id}` | `fleet_id` in query |
| Confirm the provider deleted the machine | `POST /runners/{runner_id}:provider-deleted` | `fleetId` in body |

Termination depends on what the runner is doing. For a busy ephemeral runner,
termination requests cancellation of its active task. For a busy reusable
runner, the API returns a conflict. Wait for the task to finish and retry.
The provider confirms machine deletion separately.

## How concurrent changes take effect

Admission acquires locks in organization, fleet, runner, and task order as needed.
Registration and assignment take shared organization and fleet locks, so independent
runners can proceed concurrently. Organization grant updates lock the organization
row. Fleet updates take a write lock on the fleet row. The scheduler locks the
organization while it allocates task slots. Each transaction holds its locks until
commit.

If a registered runner reserves a task before the grant is revoked or the fleet is
disabled, it can finish the task. If revocation or disablement commits first,
admission rejects the new reservation.

See the [organization API definition](../../protos/organizations.proto) and the
[runner lifecycle test](../../test/e2e/runners/organization_lifecycle_test.go).
