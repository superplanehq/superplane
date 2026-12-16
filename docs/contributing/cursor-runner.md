# Run Cursor with an assigned member's subscription

A Cursor run uses the connection of the task's assigned member. SuperPlane
checks the assignment, membership, and connection each time it releases the
Cursor credential. The organization flag controls new admissions. An admitted
run can continue after flag-off. Membership and revocation checks still apply.

## Enroll a runner fleet

Use a dedicated installation fleet with trusted, disposable runners. Map the
fleet and runner version to a reviewed image with the pinned Cursor SDK. Give
the API, workers, and runner API the same `SUPERPLANE_CURSOR_RUNNER_ENROLLMENT`
JSON configuration.

| Field | Value |
| --- | --- |
| `factory_id` | Workspace UUID |
| `fleet_id` | Installation fleet UUID |
| `runner_version` | Approved runner version |
| `canvas_versions` | Array of approved canvas version UUIDs |

Apply the runner admission migration first. Deploy the application and register
the approved runner image before you set enrollment. The API, workers, and
runner API use the existing `ENCRYPTION_MASTER_KEYS` configuration. The runner
and task container require no encryption secret. Clear enrollment to stop
further credential release.

## Credential handling

The API encrypts the member's credential at sign-in. The API decrypts it for
catalog refresh. The runner API decrypts it for an authenticated runner with a
running task. Each release checks the saved execution, assignment, connection
version, and expiry.

The runner forwards the credential to the local SDK through a Unix socket in a
`0700` directory outside the checkout. The SDK receives the credential in
memory. The task payload, CLI arguments, environment, and tool token contain
no credential. Shell steps and other processes with the runner's user ID can
access the socket. Use trusted shell steps and hosts. Keep the Docker socket
outside the task container.

At task exit, the runner closes the socket and deletes its directory, the task
home, and the SDK checkpoints. If the runner crashes, destroy its container.
Disconnect blocks new credential releases. Revoke the credential at Cursor to
invalidate a credential the SDK already received.
