package claude

import (
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestClaudeOAuthTokenIsAReservedEnvironmentName(t *testing.T) {
	prompt := "hello"
	spec := RunClaudeCodeSpec{
		MachineType: testRunnerMachineType,
		Steps:       []ClaudeCodeStep{{Name: "Hello", Type: runner.AgentStepPrompt, Prompt: &prompt}},
		Credentials: runner.AgentCredentials{Source: runner.CredentialsSourceSecret},
		Environment: []runner.EnvironmentVariable{{Name: envClaudeOAuthToken, ValueSource: runner.EnvironmentValueSourceLiteral, Value: &prompt}},
	}
	spec.Credentials.Secret.Secret = "s"
	spec.Credentials.Secret.Key = "k"
	require.ErrorContains(t, validateRunClaudeCodeSpec(spec), envClaudeOAuthToken)
}

type isolationResult struct {
	Args []string          `json:"args"`
	Env  map[string]string `json:"env"`
}

func claudeIsolationFromScript(t *testing.T, env map[string]string) isolationResult {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	encoded, err := json.Marshal(env)
	require.NoError(t, err)
	cmd := exec.Command(
		"node",
		"-e",
		`const m = require(process.argv[1]);
const env = JSON.parse(process.argv[2]);
const childEnv = m.claudeChildEnv(process.argv[3], env);
process.stdout.write(JSON.stringify({ args: m.claudeIsolationArgs(env), env: childEnv }));`,
		script,
		string(encoded),
		t.TempDir(),
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var result isolationResult
	require.NoError(t, json.Unmarshal(out, &result))
	return result
}

func TestClaudeKeepsBareModeWithAnAPIKey(t *testing.T) {
	result := claudeIsolationFromScript(t, map[string]string{"ANTHROPIC_API_KEY": "sk-ant-api"})
	assert.Equal(t, []string{"--bare"}, result.Args)
	assert.Equal(t, "sk-ant-api", result.Env["ANTHROPIC_API_KEY"])
	assert.Empty(t, result.Env["CLAUDE_CONFIG_DIR"])
}

func TestClaudeSubscriptionDropsBareAndIsolatesConfig(t *testing.T) {
	result := claudeIsolationFromScript(t, map[string]string{
		"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-test",
		"ANTHROPIC_AUTH_TOKEN":    "stray",
	})
	assert.Equal(t, []string{"--setting-sources", "", "--strict-mcp-config"}, result.Args)
	assert.Equal(t, "sk-ant-oat01-test", result.Env["CLAUDE_CODE_OAUTH_TOKEN"])
	assert.NotEmpty(t, result.Env["CLAUDE_CONFIG_DIR"])
	assert.NotContains(t, result.Env, "ANTHROPIC_AUTH_TOKEN")
}

type fakeClaudeSubscription struct {
	credentials core.ClaudeSubscriptionCredentials
	err         error
}

func (f *fakeClaudeSubscription) Credentials() (core.ClaudeSubscriptionCredentials, error) {
	return f.credentials, f.err
}

func executeWithClaudeSubscription(t *testing.T, subscription core.ClaudeSubscriptionContext, environment map[string]string) (*contexts.RunnerTaskContext, error) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret")
	t.Setenv("SUPERPLANE_RUNNER_BASE_URL", "")
	tasks := &contexts.RunnerTaskContext{}
	config := map[string]any{
		"machineType": testRunnerMachineType,
		"steps":       []map[string]any{{"name": "Hello", "type": "prompt", "prompt": "hello"}},
		"credentials": map[string]any{"source": runner.CredentialsSourceSubscription},
	}
	if len(environment) > 0 {
		entries := []map[string]any{}
		for name, value := range environment {
			entries = append(entries, map[string]any{"name": name, "valueSource": "literal", "value": value})
		}
		config["environment"] = entries
	}
	err := (&RunClaudeCode{}).Execute(core.ExecutionContext{
		OrganizationID:     uuid.NewString(),
		BaseURL:            "https://superplane.example.com",
		RunnerTasks:        tasks,
		Configuration:      config,
		HTTP:               &contexts.HTTPContext{},
		Secrets:            &contexts.SecretsContext{},
		Webhook:            &contexts.NodeWebhookContext{},
		ExecutionState:     &contexts.ExecutionStateContext{KVs: map[string]string{}},
		Requests:           &contexts.RequestContext{},
		ClaudeSubscription: subscription,
	})
	return tasks, err
}

func TestRunClaudeCodeSubscriptionUsesTheTaskOwnersToken(t *testing.T) {
	connectionID := uuid.New()
	tasks, err := executeWithClaudeSubscription(t, &fakeClaudeSubscription{credentials: core.ClaudeSubscriptionCredentials{
		ConnectionID:      connectionID,
		CredentialVersion: 3,
		Token:             "sk-ant-oat01-owner",
	}}, nil)
	require.NoError(t, err)

	var req createTaskRequest
	require.NoError(t, json.Unmarshal(tasks.Payload, &req))
	assert.Equal(t, "sk-ant-oat01-owner", requireEnvironmentValue(t, req.Environment, envClaudeOAuthToken))
	for _, variable := range req.Environment {
		assert.NotEqual(t, envAnthropicAPIKey, variable.Name)
		assert.NotEqual(t, envAnthropicAuthToken, variable.Name)
	}
	runToken := requireEnvironmentValue(t, req.Environment, runner.EnvClaudeSubscriptionToken)
	scope, err := runner.ParseClaudeSubscriptionToken(jwt.NewSigner("test-secret"), runToken, runner.ClaudeSubscriptionRunPurpose)
	require.NoError(t, err)
	assert.Equal(t, connectionID, scope.ConnectionID)
	assert.Equal(t, int64(3), scope.Generation)
	assert.Equal(t, tasks.CreatedID, scope.TaskID.String(), "the run token must name the created task")
	_, err = runner.ParseClaudeSubscriptionToken(jwt.NewSigner("test-secret"), runToken, runner.ClaudeSubscriptionLoginPurpose)
	require.Error(t, err, "a run token must not act as a sign-in token")
}

func TestRunClaudeCodeSubscriptionRequiresAFactoryCanvas(t *testing.T) {
	_, err := executeWithClaudeSubscription(t, nil, nil)
	require.EqualError(t, err, "connect Claude before this task can run")
}

func TestRunClaudeCodeSubscriptionReturnsTheOwnerError(t *testing.T) {
	_, err := executeWithClaudeSubscription(t, &fakeClaudeSubscription{err: errors.New("Select an active member with a connected Claude subscription in this workspace")}, nil)
	require.ErrorContains(t, err, "connected Claude subscription")
}

func TestRunClaudeCodeOffersTheClaudeSubscriptionSource(t *testing.T) {
	var credentials configuration.Field
	for _, field := range (&RunClaudeCode{}).Configuration() {
		if field.Name == "credentials" {
			credentials = field
		}
	}
	options := map[string]string{}
	for _, option := range credentials.TypeOptions.Object.Schema[0].TypeOptions.Select.Options {
		options[option.Value] = option.Label
	}
	assert.Equal(t, "Claude subscription", options[runner.CredentialsSourceSubscription])
	assert.NotContains(t, options, "subscriptionToken")
	assert.NoError(t, validateClaudeCredentials(runner.AgentCredentials{Source: runner.CredentialsSourceSubscription}))
}

func TestClaudeRunRecognizesARejectedSubscriptionToken(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	out, err := exec.Command("node", "-e", `
const m = require(process.argv[1]);
process.stdout.write(JSON.stringify([
  "OAuth token has expired. Please obtain a new token or refresh your existing token.",
  "Invalid API key · Please run /login",
  "API Error: 401 {\"type\":\"error\",\"error\":{\"type\":\"authentication_error\"}}",
  "API Error: 529 Overloaded",
  "The tests failed.",
].map((text) => m.claudeSubscriptionAuthFailure(text))));`, script).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.JSONEq(t, `[true, true, true, false, false]`, string(out))
}
