package agent

import (
	"bufio"
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

func TestDockerCredentialMountSeesAtomicRotation(t *testing.T) {
	skipIfNoDocker(t)
	directory := t.TempDir()
	require.NoError(t, writeAccessToken(directory, "first", nil))
	task := &api.TaskPayload{
		ID: uniqueTaskID(), ExecutionMode: "docker", DockerImage: "alpine:3.20", CredentialDirectory: directory,
		Environment: []api.EnvironmentVariable{{Name: tokenFileEnvironment, Value: filepath.Join(directory, "token")}},
		Command: []string{"sh", "-c", `
test "$(cat "$SUPERPLANE_RUNNER_TOKEN_FILE")" = first || exit 11
echo credential-ready
while [ "$(cat "$SUPERPLANE_RUNNER_TOKEN_FILE")" != second ]; do sleep 0.02; done
if (printf tamper > "$SUPERPLANE_RUNNER_TOKEN_FILE") 2>/dev/null; then exit 12; fi
echo rotated-read-only
`},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	ready := make(chan struct{}, 1)
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			if scanner.Text() == "credential-ready" {
				ready <- struct{}{}
			}
		}
	}()
	type result struct {
		exit   int
		output string
		err    error
	}
	completed := make(chan result, 1)
	go func() {
		exit, output, err := (&DockerExecutor{RunnerID: "credential-mount", MaxOutputBytes: 4096}).Execute(ctx, task, writer, "")
		_ = writer.Close()
		completed <- result{exit, output, err}
	}()
	select {
	case <-ready:
	case result := <-completed:
		t.Fatalf("container stopped before reading its first credential: %v %s", result.err, result.output)
	case <-ctx.Done():
		t.Fatal("container did not read its first credential")
	}
	require.NoError(t, writeAccessToken(directory, "second", nil))
	select {
	case result := <-completed:
		require.NoError(t, result.err, result.output)
		require.Zero(t, result.exit, result.output)
		require.Contains(t, result.output, "rotated-read-only")
	case <-ctx.Done():
		t.Fatal("container did not observe the rotated credential")
	}
}
