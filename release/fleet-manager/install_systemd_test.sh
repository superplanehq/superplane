#!/usr/bin/env bash
set -euo pipefail

dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
image=$(docker build --quiet - <<'DOCKERFILE'
FROM debian:bookworm-slim
RUN apt-get -qq update \
    && apt-get -qq install -y --no-install-recommends systemd netcat-openbsd \
    && rm -rf /var/lib/apt/lists/*
DOCKERFILE
)

# Give systemd a writable private cgroup tree. Share /run inside the container
# so systemd can propagate credential mounts from its helper process.
container=$(docker run --rm -d --network none --cgroupns private \
  --cap-add SYS_ADMIN --security-opt apparmor=unconfined --tmpfs /run \
  --env container=docker --volume "$dir/install.sh:/bundle/install.sh:ro" \
  "$image" bash -ec 'mount -o remount,rw /sys/fs/cgroup
    mount --make-shared /run
    exec /lib/systemd/systemd --unit=basic.target')
trap 'docker rm -f "$container" >/dev/null' EXIT

docker exec -i "$container" bash -eu <<'TEST'
trap 'journalctl -u fleet-manager.service --no-pager >&2' ERR
timeout 30 bash -c 'until systemctl is-active --quiet basic.target; do sleep 0.2; done'

# Use a local Unix socket to exercise the Docker group permissions.
groupadd docker
ln -s /bin/true /usr/local/bin/docker
nc -lkU /run/docker.sock </dev/null >/dev/null &
timeout 10 bash -c 'until test -S /run/docker.sock; do sleep 0.2; done'
chgrp docker /run/docker.sock
chmod 0660 /run/docker.sock

cd /bundle
printf 'id: systemd-smoke\n' >/tmp/config
printf 'test-token\n' >/tmp/token
cat >fleet-manager <<'SERVICE'
#!/bin/sh
set -eu
if [ "${1:-}" = --version ]; then
  echo fleet-manager-test
  exit 0
fi
test "$(id -u)" -ne 0
grep -qx 'id: systemd-smoke' "$FLEET_MANAGER_CONFIG_FILE"
test "$FLEET_MANAGER_API_TOKEN" = test-token
nc -zU /run/docker.sock
echo 'Fleet Manager smoke test ready'
exec sleep infinity
SERVICE
chmod +x fleet-manager

./install.sh --config /tmp/config --token-file /tmp/token --docker
timeout 15 bash -c 'until journalctl -u fleet-manager.service --quiet --grep="Fleet Manager smoke test ready" >/dev/null; do sleep 0.2; done'
systemctl is-active --quiet fleet-manager.service
TEST
