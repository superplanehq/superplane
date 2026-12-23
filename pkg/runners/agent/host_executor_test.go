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
			{Name: api.CodexSubscriptionTokenEnvironment, Value: "fixture-codex-subscription"},
			{Name: api.CodexRefreshTokenURLEnvironment, Value: "https://example.com/codex/refresh"},
			{Name: "DESIGN_ACCESS", Value: "fixture-design"},
			{Name: "SUPERPLANE_SECRET_ENV_NAMES", Value: `["DESIGN_ACCESS"]`},
		},
		Files: []api.TaskFile{{Path: "checkout.sh", Content: `test "$GITHUB_TOKEN" = fixture-checkout && test "$BITBUCKET_TOKEN" = fixture-bitbucket && test -z "${OPENROUTER_API_KEY:-}${SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN:-}${CODEX_REFRESH_TOKEN_URL_OVERRIDE:-}${DESIGN_ACCESS:-}${RUNNER_REGISTRATION_TOKEN:-}" && touch checkout-complete`}},
		Commands: models.CommandList{
			{CheckoutOnly: true, Command: `bash "$SUPERPLANE_TASK_DIR/checkout.sh"`},
			{Command: `test -f checkout-complete && test -z "${GITHUB_TOKEN:-}${BITBUCKET_TOKEN:-}${DESIGN_ACCESS:-}${RUNNER_REGISTRATION_TOKEN:-}" && test "$OPENROUTER_API_KEY" = fixture-task-provider && test "$SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN" = fixture-codex-subscription && test "$CODEX_REFRESH_TOKEN_URL_OVERRIDE" = https://example.com/codex/refresh && printf 'ready'`},
		},
	}
	exit, output, err := (&HostExecutor{TaskWorkDir: t.TempDir()}).Execute(t.Context(), task, nil, "")
	if err != nil || exit != 0 || !strings.Contains(output, "ready") {
		t.Fatalf("refinement task did not start with its isolated environment: exit=%d err=%v", exit, err)
	}
}

func TestHostExecutorBedrockCheckoutDoesNotReceiveAgentKey(t *testing.T) {
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	for _, planning := range []bool{false, true} {
		name := "automation"
		if planning {
			name = "planning"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "fixture-host-key")
			t.Setenv("AWS_REGION", "us-east-1")
			task := &api.TaskPayload{
				ID: name, IsolateRefinementEnv: planning,
				Environment: []api.EnvironmentVariable{
					{Name: "GITHUB_TOKEN", Value: "fixture-checkout"},
					{Name: "AWS_BEARER_TOKEN_BEDROCK", Value: "fixture-agent-key"},
					{Name: "SUPERPLANE_BEDROCK_REGION", Value: "eu-west-1"},
				},
				Commands: models.CommandList{
					{CheckoutOnly: true, Command: `test "$GITHUB_TOKEN" = fixture-checkout && test -z "${AWS_BEARER_TOKEN_BEDROCK:-}${SUPERPLANE_BEDROCK_REGION:-}${AWS_REGION:-}" && touch checkout-complete`},
					{Command: `test -f checkout-complete && test "$AWS_BEARER_TOKEN_BEDROCK" = fixture-agent-key && test "$SUPERPLANE_BEDROCK_REGION" = eu-west-1 && printf 'ready'`},
				},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			exit, output, err := (&HostExecutor{TaskWorkDir: t.TempDir()}).Execute(ctx, task, nil, "")
			if err != nil || exit != 0 || !strings.Contains(output, "ready") {
				t.Fatalf("Bedrock agent did not receive its credentials after checkout: exit=%d err=%v", exit, err)
			}
		})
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

func TestHostExecutorKeepsDaemonEnvironmentOutOfTasks(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	t.Setenv("RUNNER_REGISTRATION_TOKEN", "synthetic-grant")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "synthetic-daemon-key")
	t.Setenv("GITHUB_TOKEN", "synthetic-daemon-token")
	t.Setenv("HTTP_PROXY", "http://proxy.example:3128")
	t.Setenv("HTTPS_PROXY", "https://user:synthetic-password@proxy.example")
	t.Setenv("https_proxy", "proxy.example:3128")
	t.Setenv("NO_PROXY", "localhost,.internal.example")
	t.Setenv("SSL_CERT_FILE", "/etc/ssl/custom-ca.pem")
	t.Setenv("NODE_EXTRA_CA_CERTS", "/etc/ssl/node-ca.pem")
	const check = `test -z "${RUNNER_REGISTRATION_TOKEN+x}${AWS_SECRET_ACCESS_KEY+x}"`
	workDir := t.TempDir()
	executor := &HostExecutor{TaskWorkDir: workDir}
	t.Run("empty inputs", func(t *testing.T) {
		task := &api.TaskPayload{Command: []string{sh, "-ec", check + `
test -z "${GITHUB_TOKEN+x}${HTTPS_PROXY+x}"
test "$HTTP_PROXY" = http://proxy.example:3128
test "$https_proxy" = proxy.example:3128
test "$NO_PROXY" = localhost,.internal.example
test "$SSL_CERT_FILE" = /etc/ssl/custom-ca.pem
test "$NODE_EXTRA_CA_CERTS" = /etc/ssl/node-ca.pem
printf ok`}}
		exit, output, err := executor.Execute(t.Context(), task, nil, "")
		if err != nil || exit != 0 || output != "ok" {
			t.Fatalf("task failed: exit=%d err=%v output=%q", exit, err, output)
		}
	})
	t.Run("script with task credentials and files", func(t *testing.T) {
		if _, err := exec.LookPath("bash"); err != nil {
			t.Skipf("bash not on PATH: %v", err)
		}
		task := &api.TaskPayload{
			ID:          "task-env-boundary",
			RunMode:     string(models.RunModeBash),
			Script:      "set -e\n" + check + `; test "$GITHUB_TOKEN" = synthetic-task-token; cat "$SUPERPLANE_TASK_DIR/input.json" > "$SUPERPLANE_RESULT_FILE"`,
			Environment: []api.EnvironmentVariable{{Name: "GITHUB_TOKEN", Value: "synthetic-task-token"}},
			Files:       []api.TaskFile{{Path: "input.json", Content: `{"ok":true}`}},
		}
		resultPath := filepath.Join(workDir, "result.json")
		exit, output, err := executor.Execute(t.Context(), task, nil, resultPath)
		if err != nil || exit != 0 {
			t.Fatalf("task failed: exit=%d err=%v output=%q", exit, err, output)
		}
		result, err := os.ReadFile(resultPath)
		if err != nil || string(result) != `{"ok":true}` {
			t.Fatalf("result = %q, err = %v", result, err)
		}
	})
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
