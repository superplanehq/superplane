# Review the assigned-owner Cursor pilot

Use one disposable local installation. Use a test organization and a workspace without a shared runner. Verify a real Cursor edit with the connected member before you approve rollout.

## Seed and run

1. Check out the PR head. Record `git rev-parse HEAD`.
2. Start the local installation:

   ```sh
   make dev.up
   DEV_SETUP_DBS="superplane_dev superplane_test" make dev.setup
   make dev.server
   ```

3. Open `http://localhost:8000`. Complete owner setup. Enable Factories and create a disposable workspace with an active trial or plan. Leave the workspace model source unchanged.
4. Find the workspace and member UUIDs:

   ```sh
   docker compose -f docker-compose.dev.yml exec -T app sh -c \
     'PGPASSWORD="$DB_PASSWORD" psql -h db -U postgres -d superplane_dev -c "SELECT f.id AS factory_id, f.name, u.id AS member_id FROM factories f JOIN users u ON u.organization_id=f.organization_id WHERE f.deleted_at IS NULL AND u.deleted_at IS NULL AND u.type=\$\$human\$\$"'
   ```

5. Append this fleet to `fleets` in `config/fleet-manager.local.yaml`. Replace `sha256:IMAGE_ID` with the output of `docker image inspect superplane-runner-local:dev --format '{{.Id}}'`.

   ```yaml
   - id: cursor-pilot-amd64
     provider: docker
     maxCapacity: 1
     docker:
       image: sha256:IMAGE_ID
       architecture: amd64
       runnerApiUrl: http://app:8000
       network: superplane_default
   ```

6. Seed the pilot. Replace both placeholders with the workspace and member UUIDs from step 4:

   ```sh
   FACTORY_ID='<workspace UUID>'
   MEMBER_ID='<member UUID>'
   PILOT=$(docker compose -f docker-compose.dev.yml exec -T app sh -c \
     'PGPASSWORD="$DB_PASSWORD" psql -qAt -h db -U postgres -d superplane_dev -v factory_id="$1" -v member_id="$2" -f /app/scripts/db_seed_cursor_pilot.sql' \
     sh "$FACTORY_ID" "$MEMBER_ID")
   export SUPERPLANE_CURSOR_PILOT="$PILOT"
   make dev.down
   make dev.up
   make dev.server
   ```

7. Sign in as the assigned member. In **Workspace Settings → Models**, connect Cursor and complete sign-in in Cursor. Refresh the Cursor model list. Confirm an available native model appears.
8. In the **Cursor pilot** line, create a task, explicitly assign that member, and start it. Select a Cursor model or leave model selection on Auto. The fixture creates a disposable Git checkout and edits `pilot.txt`.
9. Open the run logs. Confirm `Verify edit` prints `cursor-pilot`. Confirm the final prompt reports the same text and the task succeeds.
10. Check the database result without selecting the task payload or credentials:

   ```sql
   SELECT t.id, t.state, t.result, r.ephemeral, r.runner_version
   FROM runner_tasks t JOIN runners r ON r.id = t.runner_id
   JOIN runner_fleets f ON f.id = t.fleet_id
   WHERE f.slug = 'cursor-pilot-amd64' ORDER BY t.created_at DESC LIMIT 5;
   ```

11. Disable Cursor for the organization and start a second task. Confirm dispatch fails and no new Cursor runner task starts. Re-enable Cursor and disconnect the assigned member. Confirm dispatch fails again.

The database-backed `TestCursorRunnerCredentialFollowsPersistedAssignment` exercises the reservation and credential routes with two fixture credentials. It includes stale redelivery, concurrent access, flag-off drain, revocation, and a persisted Merge confidence report. The adapter fixture runs with `node --test pkg/components/runner/cursor/run_test.js`.

**Live evidence pending:** record the reviewed SHA, runner image ID, task result, final event, and denied paths after the connected-account run. Do not include credentials or authentication responses.

## Credential custody and rollout

The API encrypts the member key during sign-in and decrypts it for catalog refresh. The runner API decrypts it for an authenticated runner with a running task. It checks the saved execution, assignment generation, member, connection version and expiry on each release. The organization flag gates the first release, including queued and reserved tasks. An admitted task can continue after flag-off; later requests still check revocation.

The disposable runner forwards the key to the local Node SDK over a Unix socket in a mode `0700` directory outside the checkout. The socket holds no key on disk. The task payload and tool token do not contain the key. The SDK gets the key in memory per prompt; it does not receive the key through arguments or the environment. The adapter drops the socket variable before it starts SDK children. The SDK file tools can access only the checkout tree. The pilot shell steps, processes with the same runner UID, and the container host remain trusted. Do not use a shared runner or mount its Docker socket into the task container.

The runner closes the socket and removes its directory at task exit, including failure and cancellation. It deletes the disposable task home and SDK checkpoint files. If the runner crashes, destroy the container. Disconnect prevents new releases; it cannot retract a key that the SDK already received. Revoke the account credential at Cursor if you need to invalidate it at the provider.

The worker, API, and runner API use the same `SUPERPLANE_CURSOR_PILOT` enrollment and the existing `ENCRYPTION_MASTER_KEYS` configuration. The Fleet Manager must map the approved installation fleet and version to the reviewed image. Runner workers and the task container do not need the encryption secret. Docker builds the task image with the pinned SDK before starting the pilot.

The self-hosted and hosted charts already supply application encryption configuration. Hosted values reference the encryption Secret in both staging and production. No hosted pilot enrollment or deployed image mapping was verified. Leave `SUPERPLANE_CURSOR_PILOT` unset outside local review. For any deployment, apply the migration and deploy the application and reviewed runner image before you set enrollment. Clear enrollment to stop further credential release. Verify process isolation, cleanup, and redaction before any shared-fleet rollout. Credential review floor: **5**.
