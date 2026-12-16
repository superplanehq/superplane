# Upgrade a development database to Cursor run leases

Use this procedure only for `superplane_dev` or `superplane_test` at migration
`20261215174723`. A clean installation uses the regular migration command.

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

Keep Cursor runner admission disabled. The SDK can send model options in the
run request and binary continuation messages on a separate request. Before
enabling a fleet, verify server-side model and stream ownership checks with
the pinned SDK. Then verify grant renewal, revocation across API replicas, and
the full connected-member flow on the development instance. The runner API
must reach `api.cursor.com` and `api2.cursor.sh` without buffering streams.
