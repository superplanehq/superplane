package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/runners/api"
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

func TestClaudePromptUsesTheProxyAndReportsSubscriptionUsage(t *testing.T) {
	reset := time.Now().Add(time.Hour).Unix()
	for _, test := range []struct {
		name     string
		event    string
		expected string
	}{
		{
			name:     "legacy window",
			event:    `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour","utilization":0.25}}`,
			expected: `{"model":"claude-sonnet-4-6","windows":[{"id":"five_hour","usedPercent":25}]}`,
		},
		{
			name: "unified windows from Claude Code",
			event: fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{
				"five_hour":{"utilization":0.23,"resetsAt":%d},
				"seven_day":{"utilization":0.41,"resetsAt":%d}
			}}}`, reset, reset+6*24*60*60),
			expected: fmt.Sprintf(`{"model":"claude-sonnet-4-6","windows":[
				{"id":"five_hour","usedPercent":23,"resetsAt":%d},
				{"id":"seven_day","usedPercent":41,"resetsAt":%d}
			]}`, reset, reset+6*24*60*60),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			usage := make(chan json.RawMessage, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/usage" {
					assert.Empty(t, r.Header.Get("Authorization"))
					var observation json.RawMessage
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&observation))
					usage <- observation
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.Method == http.MethodPost && r.URL.Path == "/v1/messages" {
					assert.Equal(t, "Bearer superplane-proxy", r.Header.Get("Authorization"))
					w.WriteHeader(http.StatusOK)
					return
				}
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}))
			defer server.Close()
			dir := t.TempDir()
			cli := `#!/usr/bin/env node
const { env, argv } = process;
if (env.CLAUDE_CODE_OAUTH_TOKEN !== "superplane-proxy"
  || env.SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN || env.SUPERPLANE_CLAUDE_SUBSCRIPTION_PROXY
  || env.ANTHROPIC_API_KEY || env.ANTHROPIC_AUTH_TOKEN
  || env.CLAUDE_CONFIG_DIR !== env.SUPERPLANE_TASK_DIR + "/claude-config"
  || argv.includes("--bare") || !argv.includes("--strict-mcp-config")) process.exit(2);
fetch(env.ANTHROPIC_BASE_URL + "/v1/messages", {
  method: "POST", headers: {Authorization: "Bearer " + env.CLAUDE_CODE_OAUTH_TOKEN},
}).then((response) => {
  if (!response.ok) process.exit(3);
  console.log(JSON.stringify({type:"system",subtype:"init",model:"claude-sonnet-4-6"}));
  console.log(JSON.stringify(` + test.event + `));
  console.log(JSON.stringify({type:"rate_limit_event",rate_limit_info:{status:"allowed"}}));
  console.log(JSON.stringify({type:"result",subtype:"success",result:"Done.",is_error:false}));
});
`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "claude"), []byte(cli), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt_count"), []byte("0"), 0o600))
			prompt := filepath.Join(dir, "prompt.txt")
			require.NoError(t, os.WriteFile(prompt, []byte("hello"), 0o600))
			script, err := filepath.Abs("run.js")
			require.NoError(t, err)
			cmd := exec.Command("node", script, prompt)
			cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "SUPERPLANE_TASK_DIR=" + dir,
				"SUPERPLANE_RESULT_FILE=" + filepath.Join(dir, "result.json"), "SUPERPLANE_BASE_URL=" + server.URL,
				"SUPERPLANE_CLAUDE_SUBSCRIPTION_PROXY=" + server.URL, "ANTHROPIC_API_KEY=stray",
				"ANTHROPIC_AUTH_TOKEN=stray", "ANTHROPIC_BASE_URL=http://invalid.test"}
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, string(output))
			assert.NotContains(t, string(output), "waiting to continue")
			select {
			case observation := <-usage:
				assert.JSONEq(t, test.expected, string(observation))
			default:
				t.Fatal("the prompt finished without reporting its subscription usage")
			}
		})
	}
}

type fakeClaudeSubscription struct {
	credentials core.ClaudeSubscriptionLease
	err         error
}

func (f *fakeClaudeSubscription) Reserve(uuid.UUID, string) (core.ClaudeSubscriptionLease, error) {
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

func TestRunClaudeCodeSubscriptionQueuesWithoutCredentialsInTheEnvironment(t *testing.T) {
	connectionID := uuid.New()
	tasks, err := executeWithClaudeSubscription(t, &fakeClaudeSubscription{credentials: core.ClaudeSubscriptionLease{
		ConnectionID:      connectionID,
		CredentialVersion: 3,
	}}, nil)
	require.NoError(t, err)

	var req api.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &req))
	assert.True(t, req.ClaudeSubscription)
	for _, variable := range req.Environment {
		assert.NotEqual(t, runner.EnvClaudeSubscriptionToken, variable.Name)
		assert.NotEqual(t, envClaudeOAuthToken, variable.Name)
		assert.NotEqual(t, envAnthropicAPIKey, variable.Name)
		assert.NotEqual(t, envAnthropicAuthToken, variable.Name)
	}
}

func TestRunClaudeCodeReviewerScriptReservesSubscription(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	err := (&RunClaudeCode{}).Execute(core.ExecutionContext{
		Configuration: map[string]any{
			"machineType":    testRunnerMachineType,
			"enableReviewer": true,
			"model":          "claude-opus-5-5",
			"steps":          []map[string]any{{"name": "Review", "type": "bash", "command": "runner review --base main"}},
			"credentials":    map[string]any{"source": runner.CredentialsSourceSubscription},
		},
		RunnerTasks:        tasks,
		ExecutionState:     &contexts.ExecutionStateContext{KVs: map[string]string{}},
		Requests:           &contexts.RequestContext{},
		ClaudeSubscription: &fakeClaudeSubscription{credentials: core.ClaudeSubscriptionLease{ConnectionID: uuid.New(), CredentialVersion: 3}},
	})
	require.NoError(t, err)
	var req api.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &req))
	require.True(t, req.ClaudeSubscription)
	require.JSONEq(t, `{"harness":"claude-code","source":"subscription","model":"claude-opus-5-5"}`, requireTaskFile(t, req.Files, "reviewer.json").Content)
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
