#!/usr/bin/env bash
# Run on disposable Linux with Docker, bubblewrap, iproute2, Python 3, and Git.
# Use Node.js 22.21 or later in the 22.x series, or Node.js 24 or later.
# Pass the static Linux runner and agent test binaries built from this checkout.
set -euo pipefail

runner=$(realpath "${1:?pass the static Linux runner binary}")
tests=$(realpath "${2:?pass the Linux agent test binary}")
fixture_path=/usr/sbin:/usr/bin:/sbin:/bin
# Check the tools in the runner's host task sandbox before pulling the image.
sudo env -i PATH="$fixture_path" HOME=/root \
  SUPERPLANE_EC2_ISOLATION_FIXTURE=1 SUPERPLANE_TEST_RUNNER="$runner" \
  "$tests" -test.run '^TestEC2HostToolPreflight$' -test.timeout=10s

# This image supplies Bash and a relative executable in its WORKDIR.
image=docker.io/library/httpd@sha256:1d8c9f08f254f0c26dd44956602919754ee47cc82290f6ab57ea8b89ee9490fc
docker pull "$image"

# The fixture namespace has no route to any live endpoint.
sudo unshare --mount --net --propagation private bash -s -- "$runner" "$tests" "$image" "$fixture_path" <<'FIXTURE'
set -euo pipefail
work=$(mktemp -d)
credentials_parent=/run/superplane-runner
created_credentials_parent=false
if [ ! -d "$credentials_parent" ]; then
  install -d -m 0700 "$credentials_parent"
  created_credentials_parent=true
fi
peer=
trap 'if [ -n "$peer" ]; then kill "$peer" 2>/dev/null || true; fi; rm -rf "$work"; if "$created_credentials_parent"; then rmdir "$credentials_parent"; fi' EXIT
ip link set lo up
ip addr add 169.254.169.254/32 dev lo
ip addr add fd00:ec2::254/128 dev lo nodad
ip addr add 10.19.0.1/32 dev lo
ip link add sp-fixture type veth peer name sp-peer
ip addr add 192.0.2.1/24 dev sp-fixture
ip link set sp-fixture up
unshare --net bash -c 'while [ ! -f "$1" ]; do sleep .02; done
ip addr add 192.0.2.2/24 dev sp-peer
ip addr add 192.0.2.3/24 dev sp-peer
ip link set sp-peer up
exec python3 -u -c '\''from http.server import BaseHTTPRequestHandler, HTTPServer
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"fixture-response")
HTTPServer(("0.0.0.0", 8080), Handler).serve_forever()'\''' _ "$work/start" &
peer=$!
while [ "$(readlink /proc/"$peer"/ns/net)" = "$(readlink /proc/self/ns/net)" ]; do sleep .02; done
ip link set sp-peer netns "$peer"
touch "$work/start"
for _ in {1..30}; do
  if curl --noproxy '*' --max-time 1 -fsS http://192.0.2.2:8080/ >/dev/null 2>&1; then break; fi
  sleep .05
done
curl --noproxy '*' -fsS --max-time 1 http://192.0.2.3:8080/ >/dev/null
cat > "$work/hosts" <<'HOSTS'
127.0.0.1 localhost
192.0.2.2 allowed.example
192.0.2.3 unapproved.example
169.254.169.254 metadata-fixture.example
fd00:ec2::254 metadata-v6.example
10.19.0.1 private.example
HOSTS
mount --bind "$work/hosts" /etc/hosts
env -i PATH="$4" HOME=/root \
  SUPERPLANE_EC2_ISOLATION_FIXTURE=1 SUPERPLANE_TEST_RUNNER="$1" SUPERPLANE_TEST_IMAGE="$3" \
  "$2" -test.run '^TestEC2TaskIsolationRuntime$' -test.v -test.timeout=35s
FIXTURE
