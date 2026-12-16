# Upgrade a development database to Cursor run leases

Use this procedure only for `superplane_dev` or `superplane_test` at migration
`20261215174723` (task columns) or `20261216152122` (first lease table).
A clean installation uses the regular migration command.

1. Stop new Cursor dispatches. Drain active Cursor tasks and confirm termination
   of canceled or lost Cursor runners.
2. Stop the old API, workers, runner API, and Fleet Manager before the upgrade.
   Keep the development `app` and database containers available.
3. Run the upgrade from the repository container. Use a new backup path on a
   persistent volume. Restrict access to the backup because it contains data.

   ```sh
   docker compose -f docker-compose.dev.yml exec app bash scripts/db_upgrade_cursor_run_leases_dev.sh superplane_dev /app/tmp/cursor-before-upgrade.dump
   ```

4. If any command fails, stop. Inspect the migration state and keep the backup.
   Do not drop the database or force a migration version.
5. Run `make db.migrate DB_NAME=superplane_dev` to apply remaining migrations.
   For a test database, use `superplane_test` in both commands.
6. Compare the generated `db/structure.sql` with a clean installation at the
   same migration version. Verify that `runner_tasks` has no Cursor columns.
   Verify that `factory_cursor_run_leases` exists.

The script checks the old migration version and backs up the database. It uses
a temporary migration source to advance past the discarded migration without
replaying it. It locks the runner task table and checks for active Cursor tasks
again before it removes the old columns in one transaction.

## Enable Cursor on a fleet

1. Apply migration `20261216183215`. Deploy the API, workers and runner API before
   enabling a fleet. Use the existing `ENCRYPTION_MASTER_KEYS` and `JWT_SECRET`
   settings. Check the configuration of each process.
2. Allow the runner API to reach `api.cursor.com` and `api2.cursor.sh` over
   HTTPS. Disable response buffering on the runner API route. Test long
   streams through the target ingress.
3. Publish the runner image with `@cursor/sdk` 1.5.3. Run `check-cursor-sdk`
   in the image. Verify a connected member can edit a file, run a shell
   step and resume the session. Check that reassignment blocks new requests
   and grant renewal.
4. Use the matching runner version on an ephemeral installation fleet.
   Add `cursor_subscription_proxy_v1` only to verified fleets. Check stream
   failures, grant renewals and lease cleanup after rollout.

The SDK sends the model in the first append request. SuperPlane checks its
native ID, parameters and maximum mode against the selected catalog variant.
Each active lease maps the SDK stream to a new upstream ID. API replicas
use this mapping and the next sequence number to reject replay. Check the
wire format and repeat these tests before changing the SDK version.

The runner API checks authorization on each new proxy request and grant
renewal. The runner normally renews a five-minute grant after about three
minutes. If the API denies renewal, the runner stops the task and closes the
stream. An idle stream closes at its lease deadline unless another renewal
extends the same stream's lease. The execution deadline caps every extension.

To stop new runs, remove the fleet capability. Cancel active tasks and
confirm runner termination. Keep the lease schema and the server proxy.
