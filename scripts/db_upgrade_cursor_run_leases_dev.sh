#!/usr/bin/env bash
set -euo pipefail

db_name="${1:-}"
case "$db_name" in
  superplane_dev|superplane_test) ;;
  *) echo "Select superplane_dev or superplane_test." >&2; exit 1 ;;
esac

old_version=20261215174723
new_version=20261216152122
old_revision=6fb78ff323459085ac903e01fba3050521cb8246
old_name="${old_version}_add-cursor-runner-admission"
export PGPASSWORD="${DB_PASSWORD:-the-cake-is-a-lie}"
export PGHOST="${DB_HOST:-db}" PGPORT="${DB_PORT:-5432}" PGUSER="${DB_USERNAME:-postgres}" PGDATABASE="$db_name"
db_url="postgres://${PGUSER}:${PGPASSWORD}@${PGHOST}:${PGPORT}/${PGDATABASE}?sslmode=disable"
backup="${2:?Pass the path for a new backup file.}"
if [[ "$(psql -XAt -v ON_ERROR_STOP=1 -c 'SELECT version, dirty FROM schema_migrations')" != "${old_version}|f" ]]; then
  echo "Stop: expected a clean migration history at ${old_version}." >&2
  exit 1
fi

check_drained="
  IF EXISTS (
    SELECT 1 FROM runner_tasks t LEFT JOIN runners r ON r.id = t.runner_id
    WHERE (t.cursor_authorization IS NOT NULL OR t.cursor_admitted_runner_id IS NOT NULL)
      AND (t.state IN ('pending', 'queued', 'reserved', 'running')
           OR (r.id IS NOT NULL AND r.provider_deleted_at IS NULL
               AND (t.cancel_requested_at IS NOT NULL OR t.state = 'lost')))
  ) THEN
    RAISE EXCEPTION 'Drain all Cursor tasks and confirm runner termination before upgrading';
  END IF;
"
psql -X -v ON_ERROR_STOP=1 -c "DO \$\$ BEGIN ${check_drained} END \$\$;"
(umask 077; set -o noclobber; pg_dump --format=custom > "$backup")

source_dir="$(mktemp -d)"
trap 'rm -rf "$source_dir"' EXIT
cp db/migrations/*.sql "$source_dir"
for direction in up down; do
  git -c safe.directory="$PWD" show "${old_revision}:db/migrations/${old_name}.${direction}.sql" > "${source_dir}/${old_name}.${direction}.sql"
done
migrate -source "file://${source_dir}" -database "$db_url" goto "$new_version"

psql -X -v ON_ERROR_STOP=1 <<SQL
BEGIN;
LOCK TABLE runner_tasks IN ACCESS EXCLUSIVE MODE;
DO \$\$
BEGIN
  IF (SELECT count(*) FROM schema_migrations) <> 1 OR
     NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version = ${new_version} AND NOT dirty) THEN
    RAISE EXCEPTION 'Migration history is not at the clean replacement version';
  END IF;
  ${check_drained}
END \$\$;
ALTER TABLE runner_tasks DROP COLUMN cursor_authorization, DROP COLUMN cursor_admitted_runner_id;
COMMIT;
SQL
