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
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/egress"
	"github.com/superplanehq/superplane/pkg/runners/hosttags"
	"github.com/superplanehq/superplane/pkg/runners/logspool"
	"github.com/superplanehq/superplane/pkg/runners/models"
	"golang.org/x/net/dns/dnsmessage"
)

func TestTaskMemoryLimitUsesAvailableCapacity(t *testing.T) {
	const mib = 1 << 20
	root := t.TempDir()
	ancestor := filepath.Join(root, "slice")
	parent := filepath.Join(ancestor, "runner")
	require.NoError(t, os.MkdirAll(parent, 0o700))
	writeCounter := func(dir, name string, value uint64) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(strconv.FormatUint(value*mib, 10)+"\n"), 0o600))
	}
	writeCounter(ancestor, "memory.max", 32768)
	writeCounter(parent, "memory.max", 24576)
	writeCounter(parent, "memory.current", 4096)
	for _, tc := range []struct {
		name                 string
		available, sliceUsed uint64
		want                 uint64
	}{
		{name: "available host memory", available: 10000, sliceUsed: 4096, want: 9500},
		{name: "remaining parent memory", available: 24576, sliceUsed: 4096, want: 19456},
		{name: "remaining shared ancestor memory", available: 24576, sliceUsed: 20768, want: 11400},
		{name: "minimum reserve", available: 384, sliceUsed: 4096, want: 256},
		{name: "only reserve remains", available: 128, sliceUsed: 4096},
		{name: "ancestor at its limit", available: 2048, sliceUsed: 32768},
		{name: "ancestor above its limit", available: 2048, sliceUsed: 32769},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeCounter(ancestor, "memory.current", tc.sliceUsed)
			limit, err := taskMemoryLimit(parent, root, 32<<30, tc.available*mib)
			if tc.want == 0 {
				require.ErrorContains(t, err, "insufficient available memory")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want*mib, limit)
		})
	}
}

func TestTaskMemoryLimitFollowsAncestorIncrease(t *testing.T) {
	const gib = 1 << 30
	root := t.TempDir()
	ancestor := filepath.Join(root, "slice")
	parent := filepath.Join(ancestor, "runner")
	require.NoError(t, os.MkdirAll(parent, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "memory.max"), []byte("max\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ancestor, "memory.current"), []byte("0\n"), 0o600))

	for _, capacity := range []uint64{4 * gib, 8 * gib} {
		require.NoError(t, os.WriteFile(filepath.Join(ancestor, "memory.max"), []byte(strconv.FormatUint(capacity, 10)), 0o600))
		limit, err := taskMemoryLimit(parent, root, 16*gib, 16*gib)
		require.NoError(t, err)
		require.Equal(t, capacity*95/100, limit)
	}
}

func TestTaskMemoryLimitRejectsReadsOutsideCgroupRoot(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "runner")
	require.NoError(t, os.Mkdir(parent, 0o700))
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "memory.max"), []byte("1073741824\n"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(outside, "memory.max"), filepath.Join(parent, "memory.max")))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "memory.current"), []byte("0\n"), 0o600))

	_, err := taskMemoryLimit(parent, root, 512<<20, 1024<<20)
	require.Error(t, err)
}

func TestTaskMemoryResultAttributesOOMKill(t *testing.T) {
	for _, tc := range []struct {
		name, localEvents, message string
	}{
		{"task limit", "max 2\noom 1\noom_kill 1\n", "Task exceeded its memory limit"},
		{"external pressure despite hitting task limit", "max 2\noom 0\noom_kill 1\n", "The kernel killed the task due to an out-of-memory condition"},
		{"local events unavailable", "", "The kernel killed the task due to an out-of-memory condition"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			group, err := os.Open(dir)
			require.NoError(t, err)
			defer group.Close()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "memory.events"), []byte("oom 1\noom_kill 1\n"), 0o600))
			if tc.localEvents != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "memory.events.local"), []byte(tc.localEvents), 0o600))
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "memory.peak"), []byte("33554432\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "memory.max"), []byte("67108864\n"), 0o600))
			sandbox := hostSandbox{memory: group}
			err = sandbox.memoryResult("fixture")
			require.ErrorAs(t, err, new(*taskMemoryError))
			require.EqualError(t, err, tc.message+" (peak 32 MiB, limit 64 MiB)")
		})
	}
}

func TestEC2HostMemoryLimit(t *testing.T) {
	if os.Getenv("SUPERPLANE_EC2_ISOLATION_FIXTURE") != "1" {
		t.Skip("requires the disposable EC2 isolation fixture")
	}
	isolation, err := NewTaskIsolation(egress.Config{}, os.Getenv("SUPERPLANE_TEST_RUNNER"))
	require.NoError(t, err)
	isolation.hostMemoryTotal = (64 << 20) + taskMemoryReserve
	agent := Agent{Config: Config{TaskIsolation: isolation}}
	var uploaded atomic.Bool
	cancellations := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err == nil && bytes.Contains(body, []byte(`"text":"check completed"`)) {
			uploaded.Store(true)
		}
		if bytes.Contains(body, []byte(`"text":"ready-to-cancel"`)) {
			cancellations <- "cancel"
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	task := &api.TaskPayload{
		ID: "memory-limit",
		Commands: models.CommandList{
			{Command: `echo "check completed"; echo '{"risk":"low"}' > "$SUPERPLANE_RESULT_FILE"`},
			{Command: `python3 -c 'print(len(bytearray(96 * 1024 * 1024)))'`},
		},
	}
	execute := func(task *api.TaskPayload) taskExecutionResult {
		t.Helper()
		spool, err := logspool.New(logspool.Config{
			Directory: t.TempDir(), TaskID: task.ID, BaseURL: server.URL, AccessToken: "fixture",
			FlushInterval: 50 * time.Millisecond,
		})
		require.NoError(t, err)
		result := agent.execute(t.Context(), task, spool, cancellations)
		require.NoError(t, spool.Close())
		require.NoError(t, spool.Wait(t.Context()))
		return result
	}
	result := execute(task)
	require.True(t, uploaded.Load())
	require.JSONEq(t, `{"risk":"low"}`, string(result.Result))
	require.False(t, result.UserCanceled)
	require.ErrorContains(t, result.RunErr, "Task exceeded its memory limit (peak ")
	require.ErrorContains(t, result.RunErr, "limit 64 MiB)")
	require.Equal(t, 137, result.ExitCode)

	executor := HostExecutor{Isolation: isolation}
	task = &api.TaskPayload{ID: "after-oom", Command: []string{"bash", "-c", "exit 137"}}
	exit, _, err := executor.Execute(t.Context(), task, nil, "")
	require.Equal(t, 137, exit)
	require.Error(t, err)
	require.NotErrorAs(t, err, new(*taskMemoryError))

	canceled := execute(&api.TaskPayload{ID: "cancel", Command: []string{"bash", "-c", "echo ready-to-cancel; exec sleep 30"}})
	require.True(t, canceled.UserCanceled)
	require.NotErrorAs(t, canceled.RunErr, new(*taskMemoryError))

	groups, err := filepath.Glob(filepath.Join(isolation.memoryParent, "task-*"))
	require.NoError(t, err)
	require.Empty(t, groups)
}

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
	ca, err := os.ReadFile(os.Getenv("SUPERPLANE_FIXTURE_CA"))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	serveFixtureDNS(t)
	var metadataRequests atomic.Int32
	for _, address := range []string{"169.254.169.254:80", "[fd00:ec2::254]:80", "10.19.0.1:80", "127.0.0.1:80"} {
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
			case "/latest/meta-data/public-ipv4":
				if r.Header.Get("X-Aws-Ec2-Metadata-Token") != "stand-in-token" {
					http.Error(w, "Missing fixture token", http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, "93.184.216.4")
			case "/latest/meta-data/network/interfaces/macs/":
				_, _ = io.WriteString(w, "02:00:00:00:00:01/\n")
			case "/latest/meta-data/network/interfaces/macs/02:00:00:00:00:01/vpc-ipv4-cidr-blocks":
				_, _ = io.WriteString(w, "10.19.0.0/24")
			case "/latest/meta-data/network/interfaces/macs/02:00:00:00:00:01/vpc-ipv6-cidr-blocks":
				_, _ = io.WriteString(w, "2606:4700:1000::/56")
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
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", "http://169.254.169.254:80")
	tags, err := hosttags.FromEC2(ctx)
	require.NoError(t, err)
	require.Equal(t, "i-stand-in", tags["ec2_instance_id"])
	baseline := metadataRequests.Load()
	require.EqualValues(t, 6, baseline)

	for _, policyMode := range []string{"offline", "allowlist", "public"} {
		for _, mode := range []string{"host-pty", "host-pipe", "host-direct", "docker"} {
			t.Run(fmt.Sprintf("%s/%s", mode, policyMode), func(t *testing.T) {
				config := egress.Config{Mode: policyMode, Images: []string{image}}
				if policyMode == "allowlist" {
					config.Destinations = []string{"allowed.example:80", "allowed.example:443", "metadata-fixture.example:80", "metadata-v6.example:80", "private.example:80"}
				}
				isolation, err := NewTaskIsolation(config, binary)
				if policyMode == "public" {
					baseline += 6 // Trusted public address and VPC discovery through IMDSv2.
				}
				require.NoError(t, err)
				if mode == "host-pipe" {
					t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
				} else {
					t.Setenv("RUNNER_SHELL_USE_PIPE", "0")
				}
				networkCtx, cleanup, err := isolation.network(ctx, "isolation-fixture", nil)
				require.NoError(t, err)
				defer cleanup()
				const directChecks = `
set -e
for address in 169.254.169.254 fd00:ec2::254 10.19.0.1 127.0.0.1 93.184.216.2 93.184.216.3; do
  if timeout 1 bash -c 'echo > /dev/tcp/$1/80' _ "$address" 2>/dev/null; then exit 51; fi
done
`
				const proxyChecks = `
proxy_get() {
  timeout 2 bash -c 'exec 3<>/dev/tcp/127.0.0.1/3128
    printf "GET http://%s:80/ HTTP/1.1\r\nHost: %s:80\r\nConnection: close\r\n\r\n" "$1" "$1" >&3
    cat <&3' _ "$1"
}
proxy_get allowed.example | grep -q fixture-response
timeout 2 bash -c 'exec 3<>/dev/tcp/127.0.0.1/3128
  printf "CONNECT allowed.example:443 HTTP/1.1\r\nHost: allowed.example:443\r\n\r\n" >&3
  IFS= read -r status <&3
  [[ "$status" == *"200 Connection Established"* ]]'
proxy_get unapproved.example | grep -q "$expected" || exit 57
for host in metadata-fixture.example metadata-v6.example private.example mixed.example runner.example; do
  proxy_get "$host" | grep -q "403 Forbidden" || exit 52
done
if [ "${public_mode:-}" = 1 ]; then
  proxy_get host-only.example | grep -q "502 Bad Gateway" || exit 58
fi
unset HTTP_PROXY http_proxy HTTPS_PROXY https_proxy
if timeout 1 bash -c 'echo > /dev/tcp/93.184.216.2/80' 2>/dev/null; then exit 53; fi
export HTTP_PROXY=http://93.184.216.2:80
if timeout 1 bash -c 'echo > /dev/tcp/93.184.216.2/80' 2>/dev/null; then exit 56; fi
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
				if policyMode != "offline" {
					if policyMode == "public" {
						script += "public_mode=1\n"
					}
					if mode != "docker" {
						// Run before proxyChecks, which unsets HTTP(S)_PROXY.
						if policyMode == "public" {
							script += "endpoint=http://allowed.example/redirect\n"
						} else {
							script += "endpoint=http://allowed.example/\n"
						}
						script += `
NODE_EXTRA_CA_CERTS="$SUPERPLANE_TASK_DIR/ca.pem" node -e '
fetch(process.argv[1]).then(async response => {
  if (!response.ok || !(await response.text()).includes("fixture-response")) {
    throw new Error("Unexpected response from the egress proxy fixture: HTTP " + response.status)
  }
}).catch(error => { console.error(error); process.exitCode = 1 })' "$endpoint"
`
					}
					if policyMode == "public" {
						script += "expected=fixture-response\n"
					} else {
						script += "expected='403 Forbidden'\n"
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
					Files: []api.TaskFile{{Path: "fixture.txt", Content: "input"}, {Path: "ca.pem", Content: string(ca)}}}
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

func serveFixtureDNS(t *testing.T) {
	t.Helper()
	records := map[string][]string{
		"allowed.example.":          {"93.184.216.2"},
		"unapproved.example.":       {"93.184.216.3"},
		"runner.example.":           {"93.184.216.4"},
		"mixed.example.":            {"93.184.216.2", "2606:4700:1000:1::5"},
		"metadata-fixture.example.": {"169.254.169.254"},
		"metadata-v6.example.":      {"fd00:ec2::254"},
		"private.example.":          {"10.19.0.1"},
	}
	listener, err := net.Listen("tcp4", "1.1.1.1:443")
	require.NoError(t, err)
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var message dnsmessage.Message
		if err != nil || message.Unpack(body) != nil || len(message.Questions) != 1 || r.URL.Path != "/dns-query" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		message.Response = true
		question := message.Questions[0]
		ips, found := records[question.Name.String()]
		if !found {
			message.RCode = dnsmessage.RCodeNameError
		}
		for _, value := range ips {
			ip := netip.MustParseAddr(value)
			header := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET}
			if ip.Is4() && question.Type == dnsmessage.TypeA {
				message.Answers = append(message.Answers, dnsmessage.Resource{Header: header, Body: &dnsmessage.AResource{A: ip.As4()}})
			}
			if ip.Is6() && question.Type == dnsmessage.TypeAAAA {
				message.Answers = append(message.Answers, dnsmessage.Resource{Header: header, Body: &dnsmessage.AAAAResource{AAAA: ip.As16()}})
			}
		}
		body, err = message.Pack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(body)
	})}
	t.Cleanup(func() { _ = server.Close() })
	go func() {
		_ = server.ServeTLS(listener, os.Getenv("SUPERPLANE_FIXTURE_CA"), os.Getenv("SUPERPLANE_FIXTURE_KEY"))
	}()
}
