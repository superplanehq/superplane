package openrouter

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestReviewerUsesTheSelectedIntegrationProvider(t *testing.T) {
	for _, test := range []struct {
		provider, expected string
	}{
		{"custom", `{"harness":"openrouter","source":"integration","model":"acme/model","provider":"custom"}`},
		{"openrouter", `{"harness":"openrouter","source":"integration","model":"acme/model"}`},
	} {
		t.Run(test.provider, func(t *testing.T) {
			tasks := &contexts.RunnerTaskContext{}
			err := (&RunOpenRouter{}).Execute(core.ExecutionContext{
				Configuration: map[string]any{
					"machineType":    "e1-large-amd64",
					"enableReviewer": true,
					"model":          "acme/model",
					"llmProvider":    test.provider,
					"steps":          []map[string]any{{"name": "Review", "type": "javascript", "command": "review()"}},
					"credentials":    map[string]any{"source": "integration", "integration": map[string]any{"name": "provider"}},
				},
				Secrets: &contexts.SecretsContext{IntegrationKeys: map[string]map[string][]byte{
					"provider": {"CUSTOM_LLM_API_KEY": []byte("custom-key"), "OPENROUTER_API_KEY": []byte("router-key")},
				}},
				RunnerTasks:    tasks,
				ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
				Requests:       &contexts.RequestContext{},
			})
			require.NoError(t, err)
			var req api.TaskPayload
			require.NoError(t, json.Unmarshal(tasks.Payload, &req))
			require.JSONEq(t, test.expected, requireTaskFile(t, req.Files, "reviewer.json").Content)
		})
	}
}

func TestValidateRunOpenRouterSpecAcceptsIntegrationSource(t *testing.T) {
	t.Parallel()

	prompt := "fix tests"
	spec := RunOpenRouterSpec{
		MachineType: "e1-large-amd64",
		Steps: []runner.AgentStep{
			{Name: "Prompt", Type: runner.AgentStepPrompt, Prompt: &prompt},
		},
		Credentials: runner.AgentCredentials{
			Source:      runner.CredentialsSourceIntegration,
			Integration: configuration.IntegrationRef{Name: "openrouter"},
		},
		Model: "anthropic/claude-sonnet-4-6",
	}
	require.NoError(t, validateRunOpenRouterSpec(spec))
}

func TestValidateRunOpenRouterSpecRejectsHostedCredentials(t *testing.T) {
	t.Parallel()

	prompt := "fix tests"
	spec := RunOpenRouterSpec{
		MachineType: "e1-large-amd64",
		Steps: []runner.AgentStep{
			{Name: "Prompt", Type: runner.AgentStepPrompt, Prompt: &prompt},
		},
		Credentials: runner.AgentCredentials{Source: runner.CredentialsSourceHosted},
		Model:       "anthropic/claude-sonnet-4-6",
	}
	err := validateRunOpenRouterSpec(spec)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Run SuperPlane Agent")
}

func TestValidateRunOpenRouterSpecRequiresModel(t *testing.T) {
	t.Parallel()

	prompt := "fix tests"
	spec := RunOpenRouterSpec{
		MachineType: "e1-large-amd64",
		Steps: []runner.AgentStep{
			{Name: "Prompt", Type: runner.AgentStepPrompt, Prompt: &prompt},
		},
		Credentials: runner.AgentCredentials{
			Source:      runner.CredentialsSourceIntegration,
			Integration: configuration.IntegrationRef{Name: "openrouter"},
		},
	}
	err := validateRunOpenRouterSpec(spec)
	require.Error(t, err)
	require.Contains(t, err.Error(), "model is required")
}

func TestDecodeRunOpenRouterSpecIgnoresOmittedMaxTurns(t *testing.T) {
	t.Parallel()

	spec, err := decodeRunOpenRouterSpec(map[string]any{
		"machineType":           "e1-large-amd64",
		"model":                 "anthropic/claude-sonnet-4-6",
		"includeVisualEvidence": true,
		"steps": []map[string]any{
			{"name": "Prompt", "type": "prompt", "prompt": "fix tests"},
		},
		"credentials": map[string]any{"source": "hosted"},
	})
	require.NoError(t, err)
	require.Equal(t, 0, spec.MaxTurns)
	require.Equal(t, runner.DefaultExecutionTimeoutSeconds, spec.ExecutionTimeoutSeconds)
	require.True(t, spec.IncludeVisualEvidence)
}

func TestDecodeRunOpenRouterSpecKeepsExplicitMaxTurns(t *testing.T) {
	t.Parallel()

	spec, err := decodeRunOpenRouterSpec(map[string]any{
		"machineType": "e1-large-amd64",
		"model":       "anthropic/claude-sonnet-4-6",
		"maxTurns":    64,
		"steps": []map[string]any{
			{"name": "Prompt", "type": "prompt", "prompt": "fix tests"},
		},
		"credentials": map[string]any{"source": "hosted"},
	})
	require.NoError(t, err)
	require.Equal(t, 64, spec.MaxTurns)
}

func TestValidateRunOpenRouterSpecIgnoresLegacyMaxTurns(t *testing.T) {
	t.Parallel()

	prompt := "fix tests"
	spec := validOpenRouterSpec(prompt)
	spec.MaxTurns = 9999
	require.NoError(t, validateRunOpenRouterSpec(spec))
}

func TestBuildOpenRouterTaskOmitsMaxTurnsArgv(t *testing.T) {
	t.Parallel()

	prompt := "fix tests"
	spec := validOpenRouterSpec(prompt)
	spec.MaxTurns = 64
	task := buildOpenRouterTask(spec, "", nil, nil, nil, false)
	require.GreaterOrEqual(t, len(task.Commands), 2)
	require.Contains(t, task.Commands[1].Command, `node "$SUPERPLANE_TASK_DIR/run.js" "$SUPERPLANE_TASK_DIR/prompts/01-prompt.txt" 'anthropic/claude-sonnet-4-6'`)
	require.NotContains(t, task.Commands[1].Command, " 64")
	require.Contains(t, requireTaskFile(t, task.Files, "prompts/01-prompt.txt").Content, "fix tests")
}

func TestBuildOpenRouterTaskPassesThinking(t *testing.T) {
	t.Parallel()

	spec := validOpenRouterSpec("fix tests")
	spec.ThinkingLevel = "low"
	task := buildOpenRouterTask(spec, "", nil, nil, nil, false)
	require.Contains(t, task.Commands[1].Command, `node "$SUPERPLANE_TASK_DIR/run.js" "$SUPERPLANE_TASK_DIR/prompts/01-prompt.txt" 'anthropic/claude-sonnet-4-6' 'low'`)
}

func TestBuildOpenRouterTaskRequiresOpenCode(t *testing.T) {
	t.Parallel()

	task := buildOpenRouterTask(validOpenRouterSpec("fix tests"), "", nil, nil, nil, false)
	prepare := requireTaskFile(t, task.Files, "prepare.sh").Content
	require.Contains(t, prepare, "opencode CLI not found on PATH; install OpenCode on the runner")
	require.Contains(t, prepare, "command -v opencode")
	require.Contains(t, prepare, "command -v node")
}

func TestBuildOpenRouterTaskOmitsFallbackModelsFile(t *testing.T) {
	t.Parallel()

	task := buildOpenRouterTask(validOpenRouterSpec("fix tests"), "", nil, nil, nil, false)
	for _, file := range task.Files {
		assert.NotEqual(t, "openrouter_models.json", file.Path)
	}
}

func TestApplyPlanningFollowUpLeavesLineAutomationsUnchanged(t *testing.T) {
	t.Parallel()

	spec := validOpenRouterSpec("fix tests")
	base := buildOpenRouterTask(spec, "", nil, nil, nil, false)
	got := applyPlanningFollowUp(base, nil, spec)
	require.Len(t, got.Commands, len(base.Commands))
	require.Len(t, got.Files, len(base.Files))
}

func TestApplyPlanningFollowUpAppendsWaitLoopForPlanningToken(t *testing.T) {
	t.Parallel()

	prompt := "greet"
	spec := validOpenRouterSpec(prompt)
	spec.MaxTurns = 32
	spec.Steps[0].WorkingDirectory = "repo"
	base := buildOpenRouterTask(spec, "", nil, nil, nil, false)
	got := applyPlanningFollowUp(base, []runner.TaskEnvironmentVariable{{
		Name:  runner.EnvSuperplanePlanningID,
		Value: "session-1",
	}}, spec)

	require.Len(t, got.Commands, len(base.Commands)+1)
	last := got.Commands[len(got.Commands)-1]
	require.Equal(t, "Wait for the next message", last.Name)
	require.Equal(t, runner.LiveLogKindPrompt, last.Kind)
	require.Contains(t, last.Command, `node "$SUPERPLANE_TASK_DIR/follow_up_loop.js" 'anthropic/claude-sonnet-4-6'`)
	require.NotContains(t, last.Command, " 32")
	require.Contains(t, last.Command, `cd "$_sp_root"/'repo'`)

	var found bool
	for _, file := range got.Files {
		if file.Path == "follow_up_loop.js" {
			found = true
			require.Equal(t, runner.FollowUpLoopFile().Content, file.Content)
		}
	}
	require.True(t, found, "expected follow_up_loop.js task file")
	require.Equal(t, runner.AttachmentLimitFile().Content, requireTaskFile(t, got.Files, "attachment_limit.js").Content)
	require.NotEmpty(t, requireTaskFile(t, got.Files, "fetch_task_attachments.sh").Content)
	require.NotEmpty(t, requireTaskFile(t, got.Files, runner.AttachmentProcessScriptPath).Content)
}

func TestAttachPlanningSessionFilesShipsMCP(t *testing.T) {
	t.Parallel()

	spec := validOpenRouterSpec("greet")
	base := buildOpenRouterTask(spec, "", nil, nil, nil, false)
	got := attachPlanningSessionFiles(base, []runner.TaskEnvironmentVariable{{
		Name:  runner.EnvSuperplanePlanningID,
		Value: "session-1",
	}})
	require.Equal(t, runner.AgentMessageFile().Content, requireTaskFile(t, got.Files, "agent_message.js").Content)
	require.Equal(t, runner.PlanningSessionProtocolFile().Content, requireTaskFile(t, got.Files, "analysis_protocol.js").Content)
	require.Equal(t, runner.PlanningSessionProtocolMarkdownFile().Content, requireTaskFile(t, got.Files, "analysis_protocol_review.md").Content)
	for _, file := range got.Files {
		require.NotEqual(t, "analysis_protocol.md", file.Path)
	}
	require.Equal(t, runner.AttachmentLimitFile().Content, requireTaskFile(t, got.Files, "attachment_limit.js").Content)
}

func TestRunScriptSpawnsOpenCodeNotChatCompletions(t *testing.T) {
	t.Parallel()

	assert.Contains(t, runScript, "--format")
	assert.Contains(t, runScript, "--auto")
	assert.Contains(t, runScript, "--pure")
	assert.Contains(t, runScript, "openrouter/")
	assert.Contains(t, runScript, "OPENCODE_CONFIG")
	assert.Contains(t, runScript, "OPENCODE_DISABLE_MODELS_FETCH")
	assert.Contains(t, runScript, "OPENROUTER_BASE_URL")
	assert.NotContains(t, runScript, "/chat/completions")
	assert.Contains(t, runScript, "Calling OpenCode")
	assert.Contains(t, runScript, "Stopped after")
	assert.NotContains(t, runScript, "OpenRouter model rotation:")
	assert.NotContains(t, runScript, "Switching to")
	assert.NotContains(t, runScript, "--agent")
	assert.NotContains(t, runScript, "proposeDraft")
}

func validOpenRouterSpec(prompt string) RunOpenRouterSpec {
	return RunOpenRouterSpec{
		MachineType: "e1-large-amd64",
		Steps: []runner.AgentStep{
			{Name: "Prompt", Type: runner.AgentStepPrompt, Prompt: &prompt},
		},
		Credentials: runner.AgentCredentials{
			Source:      runner.CredentialsSourceIntegration,
			Integration: configuration.IntegrationRef{Name: "openrouter"},
		},
		Model: "anthropic/claude-sonnet-4-6",
	}
}

func TestValidateConfigurationOpenRouterRequiresModel(t *testing.T) {
	t.Parallel()

	fields := (&RunOpenRouter{}).Configuration()
	err := configuration.ValidateConfiguration(fields, map[string]any{
		"machineType": "e1-large-amd64",
		"credentials": map[string]any{
			"source":      "integration",
			"integration": map[string]any{"name": "openrouter"},
		},
		"steps": []map[string]any{
			{"name": "Prompt", "type": "prompt", "prompt": "fix tests"},
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "model")
}

func TestConfigurationOmitsMaxTurns(t *testing.T) {
	t.Parallel()

	for _, field := range (&RunOpenRouter{}).Configuration() {
		assert.NotEqual(t, "maxTurns", field.Name)
	}
}

func requireTaskFile(t *testing.T, files []runner.TaskFile, path string) runner.TaskFile {
	t.Helper()
	for _, file := range files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("missing task file %q", path)
	return runner.TaskFile{}
}
