package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/models"
)

func TestHostExecutorMaterializesTaskFiles(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	workDir := t.TempDir()
	task := &api.TaskPayload{
		ID:      "task-files-1",
		Command: []string{sh, "-c", `printf "%s|%s" "$SUPERPLANE_TASK_DIR" "$(cat "$SUPERPLANE_TASK_DIR/hello.txt")"`},
		Files: []api.TaskFile{
			{Path: "hello.txt", Content: "from-files"},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exit, output, err := (&HostExecutor{TaskWorkDir: workDir}).Execute(ctx, task, nil, "")
	if err != nil || exit != 0 {
		t.Fatalf("host files: exit=%d err=%v output=%q", exit, err, output)
	}
	wantDir := hostTaskFilesRoot(workDir, task.ID)
	if !strings.Contains(output, wantDir) {
		t.Fatalf("output = %q, want SUPERPLANE_TASK_DIR=%q", output, wantDir)
	}
	if !strings.Contains(output, "from-files") {
		t.Fatalf("output = %q, want file content", output)
	}
	if _, err := os.Stat(wantDir); !os.IsNotExist(err) {
		t.Fatalf("expected task dir cleaned up, stat err=%v", err)
	}
}

func TestHostExecutorRefinementSeparatesCheckoutAndAgentCredentials(t *testing.T) {
	t.Setenv("RUNNER_REGISTRATION_TOKEN", "fixture-runner-registration")
	t.Setenv("OPENROUTER_API_KEY", "fixture-host-provider")
	task := &api.TaskPayload{
		ID: "refinement-test", IsolateRefinementEnv: true,
		Environment: []api.EnvironmentVariable{
			{Name: "GITHUB_TOKEN", Value: "fixture-checkout"},
			{Name: "BITBUCKET_TOKEN", Value: "fixture-bitbucket"},
			{Name: "OPENROUTER_API_KEY", Value: "fixture-task-provider"},
			{Name: "DESIGN_ACCESS", Value: "fixture-design"},
			{Name: "SUPERPLANE_SECRET_ENV_NAMES", Value: `["DESIGN_ACCESS"]`},
		},
		Files: []api.TaskFile{{Path: "checkout.sh", Content: `test "$GITHUB_TOKEN" = fixture-checkout && test "$BITBUCKET_TOKEN" = fixture-bitbucket && test -z "${OPENROUTER_API_KEY:-}${DESIGN_ACCESS:-}${RUNNER_REGISTRATION_TOKEN:-}" && touch checkout-complete`}},
		Commands: models.CommandList{
			{CheckoutOnly: true, Command: `bash "$SUPERPLANE_TASK_DIR/checkout.sh"`},
			{Command: `test -f checkout-complete && test -z "${GITHUB_TOKEN:-}${BITBUCKET_TOKEN:-}${DESIGN_ACCESS:-}${RUNNER_REGISTRATION_TOKEN:-}" && test "$OPENROUTER_API_KEY" = fixture-task-provider && printf 'ready'`},
		},
	}
	exit, output, err := (&HostExecutor{TaskWorkDir: t.TempDir()}).Execute(t.Context(), task, nil, "")
	if err != nil || exit != 0 || !strings.Contains(output, "ready") {
		t.Fatalf("refinement task did not start with its isolated environment: exit=%d err=%v", exit, err)
	}
}

func TestHostExecutorArgvUsesTaskEnvironmentWithResultFile(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	task := &api.TaskPayload{
		ID:          "task-env-argv-result",
		Command:     []string{sh, "-c", `printf "%s|%s" "$RUNNER_TEST_ENV" "$SUPERPLANE_RESULT_FILE"`},
		Environment: []api.EnvironmentVariable{{Name: "RUNNER_TEST_ENV", Value: "argv-result-value"}},
	}
	resultPath := filepath.Join(t.TempDir(), "result.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exit, output, err := (&HostExecutor{}).Execute(ctx, task, nil, resultPath)
	if err != nil || exit != 0 {
		t.Fatalf("host argv+result: exit=%d err=%v output=%q", exit, err, output)
	}
	if !strings.Contains(output, "argv-result-value") {
		t.Fatalf("output = %q, want argv-result-value", output)
	}
	if !strings.Contains(output, resultPath) {
		t.Fatalf("output = %q, want SUPERPLANE_RESULT_FILE=%q", output, resultPath)
	}
}

func TestHostExecutorArgvUsesTaskEnvironment(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	t.Setenv("RUNNER_TEST_ENV", "host-value")

	task := &api.TaskPayload{
		ID:          "task-env-argv",
		Command:     []string{sh, "-c", `printf %s "$RUNNER_TEST_ENV"`},
		Environment: []api.EnvironmentVariable{{Name: "RUNNER_TEST_ENV", Value: "task-value"}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exit, output, err := (&HostExecutor{}).Execute(ctx, task, nil, "")
	if err != nil || exit != 0 {
		t.Fatalf("host argv: exit=%d err=%v output=%q", exit, err, output)
	}
	if output != "task-value" {
		t.Fatalf("output = %q, want task-value", output)
	}
}

func TestHostExecutorCommandsUseTaskEnvironment(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash not on PATH: %v", err)
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	task := &api.TaskPayload{
		ID: "task-env-commands",
		Commands: models.CommandList{
			{Command: `printf "%s" "$RUNNER_TEST_ENV"`},
		},
		Environment: []api.EnvironmentVariable{{Name: "RUNNER_TEST_ENV", Value: "task-command-value"}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exit, output, err := (&HostExecutor{}).Execute(ctx, task, nil, "")
	if err != nil || exit != 0 {
		t.Fatalf("host commands: exit=%d err=%v output=%q", exit, err, output)
	}
	if !strings.Contains(output, "task-command-value") {
		t.Fatalf("output = %q, want task-command-value", output)
	}
}

// TestHostExecutorCommandsUseTaskEnvironmentWithResultFile uses the pipe shell path (CI-safe).
func TestHostExecutorCommandsUseTaskEnvironmentWithResultFile(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash not on PATH: %v", err)
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	task := &api.TaskPayload{
		ID: "task-env-pipe-result",
		Commands: models.CommandList{
			{Command: `printf "%s" "$RUNNER_TEST_ENV"`},
		},
		Environment: []api.EnvironmentVariable{{Name: "RUNNER_TEST_ENV", Value: "pipe-result-value"}},
	}
	resultPath := filepath.Join(t.TempDir(), "result.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exit, output, err := (&HostExecutor{}).Execute(ctx, task, nil, resultPath)
	if err != nil || exit != 0 {
		t.Fatalf("host pipe commands: exit=%d err=%v output=%q", exit, err, output)
	}
	if !strings.Contains(output, "pipe-result-value") {
		t.Fatalf("output = %q, want pipe-result-value", output)
	}
}

// TestHostExecutorPTYCommandsUseTaskEnvironmentWithResultFile reproduces production:
// EC2 runners use PTY shell (default) and agent.execute always passes a result file path.
// Skipped when CI is set — Semaphore and similar builders often EIO on /dev/ptmx (see shell_unix_test.go).
func TestHostExecutorPTYCommandsUseTaskEnvironmentWithResultFile(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash not on PATH: %v", err)
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "0")

	task := &api.TaskPayload{
		ID: "task-env-pty",
		Commands: models.CommandList{
			{Command: `printf "%s" "$RUNNER_TEST_ENV"`},
		},
		Environment: []api.EnvironmentVariable{{Name: "RUNNER_TEST_ENV", Value: "pty-task-value"}},
	}
	resultPath := filepath.Join(t.TempDir(), "result.json")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	exit, output, err := (&HostExecutor{}).Execute(ctx, task, nil, resultPath)
	if err != nil || exit != 0 {
		t.Fatalf("host pty commands: exit=%d err=%v output=%q", exit, err, output)
	}
	if !strings.Contains(output, "pty-task-value") {
		t.Fatalf("output = %q, want pty-task-value", output)
	}
}

func TestHostExecutorRejectsInvalidEnvironment(t *testing.T) {
	task := &api.TaskPayload{
		ID:          "task-invalid-env",
		Command:     []string{"true"},
		Environment: []api.EnvironmentVariable{{Name: "BAD-NAME", Value: "x"}},
	}

	exit, output, err := (&HostExecutor{}).Execute(context.Background(), task, nil, "")
	if err == nil {
		t.Fatalf("expected invalid environment error, exit=%d output=%q", exit, output)
	}
	if !strings.Contains(err.Error(), "environment variable") {
		t.Fatalf("unexpected error: %v", err)
	}
}
