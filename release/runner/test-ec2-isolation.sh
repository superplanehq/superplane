#!/usr/bin/env bash
# Run on disposable Linux with Docker, bubblewrap, iproute2, Python 3, OpenSSL, and Git.
# Use Node.js 22.21 or later in the 22.x series, or Node.js 24 or later.
# Pass the static Linux runner and agent test binaries built from this checkout.
set -euo pipefail

runner=$(realpath "${1:?pass the static Linux runner binary}")
tests=$(realpath "${2:?pass the Linux agent test binary}")
# Use the EC2 service layout on systemd 254 or later. Disable swap in the
# fixture unit so the task exceeds memory.max even on hosts with swap.
if [ "${3:-}" != delegated ]; then
  exec sudo systemd-run --quiet --wait --pipe --collect -p Delegate=memory \
    -p DelegateSubgroup=supervisor -p OOMPolicy=continue -p MemorySwapMax=0 \
    bash "$(realpath "$0")" "$runner" "$tests" delegated
fi
if ! grep -q '/supervisor$' /proc/self/cgroup; then
  echo "The fixture requires a delegated cgroup v2 supervisor subgroup." >&2
  exit 1
fi
fixture_path=/usr/sbin:/usr/bin:/sbin:/bin
# Check the tools in the runner's host task sandbox before pulling the image.
sudo env -i PATH="$fixture_path" HOME=/root \
  SUPERPLANE_EC2_ISOLATION_FIXTURE=1 SUPERPLANE_TEST_RUNNER="$runner" \
  "$tests" -test.run '^TestEC2Host(ToolPreflight|MemoryLimit)$' -test.timeout=30s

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
ip addr add 1.1.1.1/32 dev lo
ip link add sp-fixture type veth peer name sp-peer
# Use routable-looking stand-ins because the proxy blocks documentation ranges.
ip addr add 93.184.216.1/24 dev sp-fixture
ip link set sp-fixture up
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=allowed.example \
  -addext "subjectAltName=DNS:allowed.example,DNS:unapproved.example,IP:1.1.1.1" \
  -keyout "$work/key.pem" -out "$work/ca.pem" 2>/dev/null
unshare --net bash -c 'while [ ! -f "$1" ]; do sleep .02; done
ip addr add 93.184.216.2/24 dev sp-peer
ip addr add 93.184.216.3/24 dev sp-peer
ip addr add 93.184.216.4/24 dev sp-peer
ip link set sp-peer up
exec python3 -u -c '\''from http.server import BaseHTTPRequestHandler, HTTPServer
from threading import Thread
import ssl, sys
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/redirect":
            self.send_response(302)
            self.send_header("Location", "https://unapproved.example/")
            self.end_headers()
            return
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"fixture-response")
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(sys.argv[1], sys.argv[2])
https = HTTPServer(("0.0.0.0", 443), Handler)
https.socket = tls.wrap_socket(https.socket, server_side=True)
Thread(target=https.serve_forever, daemon=True).start()
HTTPServer(("0.0.0.0", 80), Handler).serve_forever()'\'' "$2/ca.pem" "$2/key.pem"' _ "$work/start" "$work" &
peer=$!
while [ "$(readlink /proc/"$peer"/ns/net)" = "$(readlink /proc/self/ns/net)" ]; do sleep .02; done
ip link set sp-peer netns "$peer"
touch "$work/start"
for _ in {1..30}; do
  if curl --noproxy '*' --max-time 1 -fsS http://93.184.216.2:80/ >/dev/null 2>&1; then break; fi
  sleep .05
done
curl --noproxy '*' -fsS --max-time 1 http://93.184.216.3:80/ >/dev/null
cat > "$work/hosts" <<'HOSTS'
127.0.0.1 localhost
93.184.216.2 allowed.example
93.184.216.3 unapproved.example
93.184.216.2 mixed.example
10.19.0.1 mixed.example
93.184.216.4 runner.example
169.254.169.254 metadata-fixture.example
fd00:ec2::254 metadata-v6.example
10.19.0.1 private.example
10.19.0.1 host-only.example
HOSTS
mount --bind "$work/hosts" /etc/hosts
env -i PATH="$4" HOME=/root \
  SSL_CERT_FILE="$work/ca.pem" SUPERPLANE_FIXTURE_KEY="$work/key.pem" SUPERPLANE_EC2_ISOLATION_FIXTURE=1 \
  SUPERPLANE_TEST_RUNNER="$1" SUPERPLANE_TEST_IMAGE="$3" SUPERPLANE_FIXTURE_CA="$work/ca.pem" \
  "$2" -test.run '^TestEC2TaskIsolationRuntime$' -test.v -test.timeout=180s
FIXTURE
