#!/usr/bin/env bash
# Run the image job with local stubs for Docker, asset upload, and retry delays.
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/.." && pwd)"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
cd "$fixture"

mkdir -p bin scripts api/swagger db/{migrations,data_migrations} ee rbac templates release/cursor-login
touch LICENSE NOTICE docker-entrypoint.sh ee/LICENSE release/cursor-login/{package.json,package-lock.json}
cp "$repo_root/Makefile" .
cp "$repo_root/scripts/"{build-image,upload-static-assets-r2} scripts/

# Only artifact compilation is skipped. In particular, make runs the real
# image.scan, image.auth, and image.push recipes.
real_make="$(command -v make)"
cat > bin/make <<'EOF'
#!/usr/bin/env bash
if [[ "$1" == image.prepare ]]; then
  exit 0
fi
exec "$REAL_MAKE" "$@"
EOF

cat > bin/docker <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  compose)
    case "${*: -2:1}" in
      --image-archive)
        archive="${!#}"
        printf 'scan %s\n' "$(<"${archive#/app/}")" >> "$EVENTS"
        ;;
      -lc)
        for arg in "$@"; do
          case "$arg" in
            VITE_ASSET_BASE_URL=*) asset_url="${arg#*=}" ;;
            /app/tmp/image-build.*) output="${arg#/app/}" ;;
          esac
        done
        printf '%s\n' "$asset_url" > "$output/index.html"
        ;;
      *) exit 1 ;;
    esac
    ;;
  build) ;;
  save) printf '%s\n' "$4" > "$3" ;;
  login) echo login >> "$EVENTS"; test -f "$EVENTS.uploaded" ;;
  tag) printf 'tag %s\n' "$3" >> "$EVENTS" ;;
  push)
    printf 'push %s\n' "$2" >> "$EVENTS"
    if [[ "$SCENARIO" == persistent || ! -f "$EVENTS.first-push" ]]; then
      touch "$EVENTS.first-push"
      echo 'unknown blob' >&2
      exit 1
    fi
    ;;
  *) exit 1 ;;
esac
EOF

cat > bin/aws <<'EOF'
#!/usr/bin/env bash
if [[ "$SCENARIO" == upload-failure ]]; then
  echo 'asset upload failed' >&2
  exit 1
fi
touch "$EVENTS.uploaded"
EOF
sha="$(git -C "$repo_root" rev-parse HEAD)"
cat > bin/git <<EOF
#!/usr/bin/env bash
echo '$sha'
EOF

cat > bin/sleep <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x bin/{make,docker,aws,git,sleep}

run_job() {
  status=0
  env -i PATH="$fixture/bin:$PATH" REAL_MAKE="$real_make" CI=1 \
    SCENARIO="$1" EVENTS="$fixture/$1.events" \
    SEMAPHORE_GIT_REF_TYPE="$2" SEMAPHORE_GIT_BRANCH=main \
    IMAGE=superplane REGISTRY_HOST=registry.invalid/ci GHCR_PUSH_TOKEN=stub \
    R2_BUCKET=stub R2_ACCOUNT_ID=stub AWS_ACCESS_KEY_ID=stub AWS_SECRET_ACCESS_KEY=stub \
    bash scripts/build-image > "$1.log" 2>&1 || status=$?
}

assert_status() {
  if [[ "$status" == "$2" ]]; then
    return
  fi
  printf '%s: expected %s, got status %s\n' "$1" "$2" "$status" >&2
  cat "$1.log" >&2
  exit 1
}

hosted="registry.invalid/ci/superplane:$sha"
selfhosted="$hosted-selfhosted"
scans=("scan superplane:$sha" "scan superplane:$sha-selfhosted")

run_job recover branch
assert_status recover 0
diff -u <(printf '%s\n' "${scans[@]}" login "tag $hosted" "push $hosted" "push $hosted" \
  "tag $selfhosted" "push $selfhosted") recover.events

run_job persistent branch
if [[ "$status" == 0 ]]; then
  echo 'The job succeeded despite a persistent push error.' >&2
  exit 1
fi
diff -u <(printf '%s\n' "${scans[@]}" login "tag $hosted" "push $hosted" "push $hosted" "push $hosted") persistent.events
grep -qF 'unknown blob' persistent.log
grep -qF "docker push $hosted failed after 3 attempts." persistent.log

run_job upload-failure branch
if [[ "$status" == 0 ]]; then
  echo 'The job succeeded despite an asset upload error.' >&2
  exit 1
fi
diff -u <(printf '%s\n' "${scans[@]}") upload-failure.events
grep -qF 'asset upload failed' upload-failure.log

run_job pull-request pull-request
assert_status pull-request 0
diff -u <(printf 'scan superplane:%s\n' "$sha") pull-request.events
test ! -e pull-request.events.uploaded

echo 'Build image publishing tests passed.'
