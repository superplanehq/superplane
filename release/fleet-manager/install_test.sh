#!/usr/bin/env bash
set -euo pipefail

# Exercise host paths inside a disposable Linux container. Systemd is not PID 1.
dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
docker run --rm -i --volume "$dir/install.sh:/bundle/install.sh:ro" \
  debian:bookworm-slim bash -eu <<'TEST'
cd /bundle
printf '#!/bin/sh\necho fleet-manager-test\n' > fleet-manager
chmod +x fleet-manager
cat >/usr/local/bin/systemctl <<'STUB'
#!/bin/sh
printf '%s\n' "$*" >>/tmp/systemctl.log
STUB
chmod +x /usr/local/bin/systemctl
groupadd docker
printf 'id: test\n' >/tmp/config
printf 'test-token\n' >/tmp/token
if ./install.sh --config /tmp/config --token-file /tmp/token --docker >/tmp/install.log 2>&1; then
  echo 'Install succeeded without the Docker CLI' >&2
  exit 1
fi
grep -F 'Docker CLI' /tmp/install.log
test ! -e /etc/superplane
test ! -e /usr/local/bin/fleet-manager
test ! -e /etc/systemd/system/fleet-manager.service
test ! -e /tmp/systemctl.log

ln -s /bin/true /usr/local/bin/docker
./install.sh --config /tmp/config --token-file /tmp/token --docker
cmp fleet-manager /usr/local/bin/fleet-manager
cmp /tmp/config /etc/superplane/fleet-manager.yaml
env_file=/etc/superplane/fleet-manager.env
test "$(stat -c %a "$env_file")" = 600
grep -Fx 'FLEET_MANAGER_API_TOKEN="test-token"' "$env_file"
grep -Fx 'SupplementaryGroups=docker' /etc/systemd/system/fleet-manager.service.d/docker.conf
grep -Fx 'restart fleet-manager.service' /tmp/systemctl.log

cp "$env_file" /tmp/original-env
./install.sh </dev/null
cmp /tmp/original-env "$env_file"
cmp /tmp/config /etc/superplane/fleet-manager.yaml

: >/tmp/token
if ./install.sh --token-file /tmp/token; then exit 1; fi
cmp /tmp/original-env "$env_file"
TEST
