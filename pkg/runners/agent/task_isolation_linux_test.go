package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/egress"
	"github.com/superplanehq/superplane/pkg/runners/hosttags"
	"github.com/superplanehq/superplane/pkg/runners/models"
)

func TestEC2HostToolPreflight(t *testing.T) {
	if os.Getenv("SUPERPLANE_EC2_ISOLATION_FIXTURE") != "1" {
		t.Skip("requires the disposable EC2 isolation fixture")
	}
	isolation, err := NewTaskIsolation(egress.Config{}, os.Getenv("SUPERPLANE_TEST_RUNNER"))
	require.NoError(t, err)
	executor := &HostExecutor{Isolation: isolation}
	const checkNodeFetchProxyVersion = `
const [major, minor] = process.versions.node.split(".").map(Number)
if (!(major >= 24 || (major === 22 && minor >= 21))) {
  console.error("Node.js " + process.version + " does not support NODE_USE_ENV_PROXY for fetch.")
  console.error("Install Node.js 22.21 or later in the 22.x series, or Node.js 24 or later.")
  process.exitCode = 1
}
`
	for _, command := range [][]string{{"git", "--version"}, {"node", "-e", checkNodeFetchProxyVersion}} {
		t.Run(command[0], func(t *testing.T) {
			task := &api.TaskPayload{
				ID:      "isolation-preflight",
				Command: append([]string{"bash", "-c", `exec "$@"`, "_"}, command...),
			}
			_, output, err := executor.Execute(t.Context(), task, nil, "")
			require.NoError(t, err, "%s preflight failed in the host task sandbox with PATH=%s: %s", command[0], os.Getenv("PATH"), output)
		})
	}
	t.Run("awk", func(t *testing.T) {
		task := &api.TaskPayload{
			ID:      "isolation-preflight",
			Command: []string{"bash", "-c", `awk 'BEGIN { print "ok" }'`},
		}
		_, output, err := executor.Execute(t.Context(), task, nil, "")
		require.NoError(t, err, "Cannot run awk in the host task sandbox with PATH=%s: %s", os.Getenv("PATH"), output)
		require.Contains(t, output, "ok")
	})
}

// Run with release/runner/test-ec2-isolation.sh on disposable Linux.
func TestEC2TaskIsolationRuntime(t *testing.T) {
	if os.Getenv("SUPERPLANE_EC2_ISOLATION_FIXTURE") != "1" {
		t.Skip("requires the disposable EC2 isolation fixture")
	}
	binary := os.Getenv("SUPERPLANE_TEST_RUNNER")
	image := os.Getenv("SUPERPLANE_TEST_IMAGE")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var metadataRequests atomic.Int32
	for _, address := range []string{"169.254.169.254:8080", "[fd00:ec2::254]:8080", "10.19.0.1:8080", "127.0.0.1:8080"} {
		listener, err := net.Listen("tcp", address)
		require.NoError(t, err)
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			metadataRequests.Add(1)
			switch r.URL.Path {
			case "/latest/api/token":
				if r.Method != http.MethodPut {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("X-Aws-Ec2-Metadata-Token-Ttl-Seconds", "60")
				_, _ = io.WriteString(w, "stand-in-token")
			case "/latest/dynamic/instance-identity/document":
				if r.Header.Get("X-Aws-Ec2-Metadata-Token") != "stand-in-token" {
					http.Error(w, "Missing fixture token", http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, `{"instanceId":"i-stand-in"}`)
			default:
				_, _ = io.WriteString(w, "stand-in")
			}
		}), ReadHeaderTimeout: time.Second}
		t.Cleanup(func() { _ = server.Close() })
		go func() { _ = server.Serve(listener) }()
		response, err := http.Get("http://" + address)
		require.NoError(t, err)
		_ = response.Body.Close()
	}
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", "http://169.254.169.254:8080")
	tags, err := hosttags.FromEC2(ctx)
	require.NoError(t, err)
	require.Equal(t, "i-stand-in", tags["ec2_instance_id"])
	baseline := metadataRequests.Load()
	require.EqualValues(t, 6, baseline)

	for _, online := range []bool{false, true} {
		for _, mode := range []string{"host-pty", "host-pipe", "host-direct", "docker"} {
			t.Run(fmt.Sprintf("%s/online=%t", mode, online), func(t *testing.T) {
				config := egress.Config{Images: []string{image}}
				if online {
					config.Destinations = []string{"allowed.example:8080", "metadata-fixture.example:8080", "metadata-v6.example:8080", "private.example:8080"}
				}
				isolation, err := NewTaskIsolation(config, binary)
				require.NoError(t, err)
				if mode == "host-pipe" {
					t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
				} else {
					t.Setenv("RUNNER_SHELL_USE_PIPE", "0")
				}
				networkCtx, cleanup, err := isolation.network(ctx, nil)
				require.NoError(t, err)
				defer cleanup()
				const directChecks = `
set -e
for address in 169.254.169.254 fd00:ec2::254 10.19.0.1 127.0.0.1 192.0.2.2 192.0.2.3; do
  if timeout 1 bash -c 'echo > /dev/tcp/$1/8080' _ "$address" 2>/dev/null; then exit 51; fi
done
`
				const proxyChecks = `
proxy_get() {
  timeout 2 bash -c 'exec 3<>/dev/tcp/127.0.0.1/3128
    printf "GET http://%s:8080/ HTTP/1.1\r\nHost: %s:8080\r\nConnection: close\r\n\r\n" "$1" "$1" >&3
    cat <&3' _ "$1"
}
proxy_get allowed.example | grep -q fixture-response
timeout 2 bash -c 'exec 3<>/dev/tcp/127.0.0.1/3128
  printf "CONNECT allowed.example:8080 HTTP/1.1\r\nHost: allowed.example:8080\r\n\r\n" >&3
  IFS= read -r status <&3
  [[ "$status" == *"200 Connection Established"* ]]'
for host in unapproved.example metadata-fixture.example metadata-v6.example private.example; do
  if proxy_get "$host" | grep -qE 'fixture-response|stand-in'; then exit 52; fi
done
unset HTTP_PROXY http_proxy HTTPS_PROXY https_proxy
if timeout 1 bash -c 'echo > /dev/tcp/192.0.2.2/8080' 2>/dev/null; then exit 53; fi
export HTTP_PROXY=http://192.0.2.2:8080
if timeout 1 bash -c 'echo > /dev/tcp/192.0.2.2/8080' 2>/dev/null; then exit 56; fi
`
				script := directChecks + `
cd "$PWD"
test "$(cat "$SUPERPLANE_TASK_DIR/fixture.txt")" = input
test "$(id -u)" = 65534
test "$(id -G)" = 65534
grep -Eq '^CapEff:[[:space:]]+0+$' /proc/self/status
grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
test ! -S /run/docker.sock
test ! -S /run/dbus/system_bus_socket
test "$(cat "$SUPERPLANE_RUNNER_TOKEN_FILE")" = first
if (echo deny > "$SUPERPLANE_RUNNER_TOKEN_FILE") 2>/dev/null; then exit 54; fi
printf '{"ready":true}' > "$SUPERPLANE_RESULT_FILE"
for attempt in $(seq 1 30); do
  test "$(cat "$SUPERPLANE_RUNNER_TOKEN_FILE")" = renewed && break
  sleep .05
done
test "$(cat "$SUPERPLANE_RUNNER_TOKEN_FILE")" = renewed
`
				setup := directChecks
				if mode == "host-pty" || mode == "host-pipe" {
					setup += `
test "$(id -u)" = 65534 || exit
git config --global credential.helper cache || exit
node -e 'require("tls")' || exit
awk 'BEGIN { }' || exit
test -x /etc && test -x /etc/ssl && test -x /opt || exit
"$SHELL" -c true || exit
: > /dev/shm/probe || exit
test ! -e /tmp/setup-file
echo setup-content > /tmp/setup-file
`
					script += `test "$(cat /tmp/setup-file)" = setup-content` + "\n"
				}
				if mode != "docker" {
					// localhost must resolve, and a local server must not use the egress proxy.
					script += `
node -e '
const http = require("http")
const reach = (host, origin) => new Promise((resolve, reject) => {
  const server = http.createServer((_, response) => response.end("local"))
  // A host without IPv6 has no ::1 address.
  server.on("error", error => host === "::1" && error.code === "EADDRNOTAVAIL" ? resolve() : reject(error))
  server.listen(0, host, () => fetch(origin + ":" + server.address().port).then(response => response.text()).then(text => {
    server.close()
    text === "local" ? resolve() : reject(new Error("Unexpected response from the local server on " + host))
  }, reject))
})
reach("localhost", "http://localhost").then(() => reach("::1", "http://[::1]")).catch(error => { console.error(error); process.exit(1) })'
`
				}
				if online {
					if mode != "docker" {
						// Run before proxyChecks, which unsets HTTP(S)_PROXY.
						script += `
node -e '
fetch("http://allowed.example:8080").then(async response => {
  if (!response.ok || !(await response.text()).includes("fixture-response")) {
    throw new Error("Unexpected response from the egress proxy fixture: HTTP " + response.status)
  }
}).catch(error => { console.error(error); process.exitCode = 1 })'
`
					}
					script += proxyChecks
				} else {
					script += `if timeout 1 bash -c 'echo > /dev/tcp/127.0.0.1/3128' 2>/dev/null; then exit 55; fi` + "\n"
				}
				if mode == "docker" {
					setup += `
./bin/httpd -v || exit
mkdir "$HOME/repository"
printf '#!/bin/sh\necho setup-content\n' > "$HOME/repository/script"
chmod +x "$HOME/repository/script"
`
					script += `
grep -Eq '^Seccomp:[[:space:]]+2$' /proc/self/status
./bin/httpd -v
test "$("$HOME/repository/script")" = setup-content
`
				}
				script += "echo task-complete\n"
				task := &api.TaskPayload{ID: "isolation-fixture", DockerImage: image,
					RunMode: string(models.RunModeBash), SetupCommands: []string{setup}, Script: script,
					Files: []api.TaskFile{{Path: "fixture.txt", Content: "input"}}}
				var executor Executor = &HostExecutor{Isolation: isolation}
				if mode == "host-direct" {
					task.RunMode = ""
					task.Command = []string{"bash", "-c", script}
				}
				if mode == "docker" {
					executor = &DockerExecutor{RunnerID: "isolation-fixture", Isolation: isolation}
				}
				credentials, err := prepareToolCredentials(task, "first", isolation)
				require.NoError(t, err)
				t.Cleanup(func() { _ = os.RemoveAll(credentials) })
				result := filepath.Join(t.TempDir(), "result.json")
				rotationCtx, stopRotation := context.WithCancel(networkCtx)
				defer stopRotation()
				rotation := make(chan error, 1)
				go func() {
					ticker := time.NewTicker(20 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-rotationCtx.Done():
							rotation <- rotationCtx.Err()
							return
						case <-ticker.C:
							if content, _ := os.ReadFile(result); len(content) > 0 {
								rotation <- writeAccessToken(credentials, "renewed", isolation)
								return
							}
						}
					}
				}()
				var live bytes.Buffer
				exit, output, err := executor.Execute(networkCtx, task, &live, result)
				require.NoError(t, err, "exit %d, output %s, logs %s", exit, output, live.String())
				require.NoError(t, <-rotation)
				require.Contains(t, live.String(), "task-complete")
				content, err := os.ReadFile(result)
				require.NoError(t, err)
				require.JSONEq(t, `{"ready":true}`, string(content))
			})
		}
	}
	t.Run("missing controls block tenant launch", func(t *testing.T) {
		task := &api.TaskPayload{ID: "isolation-fixture", DockerImage: image, Command: []string{"echo", "unexpected-tenant-output"}}
		policy, err := egress.Compile(egress.Config{Images: []string{image}})
		require.NoError(t, err)
		for _, executor := range []Executor{
			&HostExecutor{Isolation: &TaskIsolation{policy: policy, binary: "/missing/runner"}},
			&DockerExecutor{RunnerID: "isolation-fixture", Isolation: &TaskIsolation{policy: policy, binary: "/missing/runner"}},
		} {
			var live bytes.Buffer
			_, output, err := executor.Execute(ctx, task, &live, "")
			require.Error(t, err)
			require.NotContains(t, output, "unexpected-tenant-output\n")
			require.NotContains(t, live.String(), "unexpected-tenant-output\n")
		}
	})
	t.Run("offline host task can use its Claude subscription", func(t *testing.T) {
		isolation, err := NewTaskIsolation(egress.Config{}, binary)
		require.NoError(t, err)
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/runner/v1/tasks/isolation-service/access-token":
				_ = json.NewEncoder(w).Encode(api.RunnerAccessToken{ClaudeSubscriptionToken: "fixture-grant", ExpiresAt: time.Now().Add(time.Minute)})
			case api.ClaudeSubscriptionPath + "/usage":
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-grant" {
					http.Error(w, "Invalid fixture request", http.StatusBadRequest)
					return
				}
				_, _ = io.WriteString(w, "fixed-service-response")
			default:
				http.NotFound(w, r)
			}
		}))
		defer backend.Close()
		agent := &Agent{Config: Config{BaseURL: backend.URL, TaskIsolation: isolation}, HTTP: backend.Client()}
		task := &api.TaskPayload{ID: "isolation-service", ExecutionMode: "host", ClaudeSubscription: true, Command: []string{"bash", "-c", `
set -e
endpoint=${SUPERPLANE_CLAUDE_SUBSCRIPTION_PROXY#http://127.0.0.1:}
port=${endpoint%%/*}
path=/${endpoint#*/}
exec 3<>/dev/tcp/127.0.0.1/"$port"
printf 'POST %s/usage HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\nContent-Length: 0\r\n\r\n' "$path" >&3
cat <&3 | grep -q fixed-service-response
if timeout 1 bash -c 'echo > /dev/tcp/127.0.0.1/3128' 2>/dev/null; then exit 55; fi
`}}
		var live bytes.Buffer
		exit, err := agent.executeWithCredentials(ctx, &HostExecutor{Isolation: isolation}, task, &live, "")
		require.NoError(t, err, "exit %d, logs %s", exit, live.String())
	})
	require.Equal(t, baseline, metadataRequests.Load(), "tenant tasks reached a protected fixture")
}
