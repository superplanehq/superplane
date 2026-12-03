package claude

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	ComponentName     = "runnerClaudeCode"
	FinishedEventType = "runnerClaudeCode.finished"
)

func init() {
	registry.RegisterAction(ComponentName, &RunClaudeCode{})
	runner.RegisterRunnerComponent(ComponentName)
}

type RunClaudeCode struct{}

func (c *RunClaudeCode) Name() string  { return ComponentName }
func (c *RunClaudeCode) Label() string { return "Run Claude Code" }
func (c *RunClaudeCode) Icon() string  { return "code" }
func (c *RunClaudeCode) Color() string { return "#C9784D" }

func (c *RunClaudeCode) ExampleOutput() map[string]any {
	return map[string]any{
		"type":      FinishedEventType,
		"timestamp": "2026-01-16T17:56:16.680755501Z",
		"data": []any{map[string]any{
			"status":    "succeeded",
			"exit_code": 0,
			"result": map[string]any{
				"type":       "result",
				"result":     "Done.",
				"session_id": "session-123",
			},
		}},
	}
}

func (c *RunClaudeCode) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{
		{Name: runner.PassedOutputChannel, Label: "Passed"},
		{Name: runner.FailedOutputChannel, Label: "Failed"},
	}
}

func (c *RunClaudeCode) Description() string {
	return "Runs Claude Code on a fleet runner"
}

func (c *RunClaudeCode) Documentation() string {
	return `Runs [Claude Code](https://code.claude.com/docs/en/headless) in non-interactive mode on a fleet runner.

## Prerequisites
- The ` + "`claude`" + ` CLI is installed on the runner machine and available on ` + "`PATH`" + `.
- Credentials, one of:
  - an Anthropic API key stored as a SuperPlane secret, or a Claude integration;
  - **Claude subscription** (Factory workspaces only): the task owner's Claude subscription (Pro, Max, Team or Enterprise). Each member connects it once in **Settings > Claude Code**. SuperPlane runs ` + "`claude setup-token`" + ` on a runner, stores the token encrypted, and passes the task owner's token as ` + "`CLAUDE_CODE_OAUTH_TOKEN`" + `. Usage counts against that subscription's limits, not API billing;

## Steps
Configure an ordered list of **bash** and **prompt** steps:

- **bash** — shell commands (clone a repo, install deps, run tests, push).
- **prompt** — a Claude Code turn. Later prompts continue the same session.

Example:

1. bash — ` + "`git clone …`" + `
2. prompt — implement the feature
3. prompt — run tests and fix failures
4. bash — ` + "`git push`" + `

## Configuration
- **Machine type**: Runner fleet available to the organization (required).
- **Steps**: One or more ordered bash commands or agent prompts.
- **Credentials**: SuperPlane secret or Claude integration used as ` + "`ANTHROPIC_API_KEY`" + `, or the task owner's connected Claude subscription, which is used as ` + "`CLAUDE_CODE_OAUTH_TOKEN`" + `.
- **Model**: Select a model from Workspace Models.
- **Working directory**: Optional starting directory.
- **Execution timeout**: Optional wall-clock limit in seconds (1–86400). Defaults to **3600** (1 hour).

Use **Run SuperPlane Agent** for SuperPlane-hosted credentials.

## Output
Prompt steps stream agent activity to **View logs**. The finished event includes the latest Claude ` + "`result`" + `.

## Output channels
- **Passed**: All steps finished with exit code **0**.
- **Failed**: A bash or prompt step failed (non-zero exit).
`
}

func (c *RunClaudeCode) Configuration() []configuration.Field {
	return []configuration.Field{
		runner.MachineTypeField("machineType"),
		runner.AgentCredentialsField(runner.AgentCredentialsOptions{
			SecretLabel:       "Anthropic API Key",
			IntegrationName:   "claude",
			IntegrationLabel:  "Integration",
			AllowSubscription: true,
			SubscriptionLabel: "Claude subscription",
		}),
		runner.AgentModelField("anthropic"),
		runner.AgentStepsField(
			"Ordered bash commands and Claude Code prompts. Add, reorder, and mix freely.",
			"Fix the failing tests and commit the changes.",
			"git clone "+githubcommon.DotCom().CloneURL("org/repo")+" /tmp/repo",
		),
		runner.AgentWorkingDirectoryField(),
		runner.AgentAdditionalInstructionsField(),
		runner.EnvironmentFromConfigurationField(),
		runner.AgentEnvironmentField(envAnthropicAPIKey),
		runner.AgentSkipSetupCommandsField(),
		runner.AgentSkipRepositoryCheckoutField(),
		runner.AgentTimeoutField(),
	}
}

func (c *RunClaudeCode) ValidateNodeConfiguration(config map[string]any) error {
	spec, err := decodeRunClaudeCodeSpec(config)
	if err != nil {
		return err
	}
	return validateRunClaudeCodeSpec(spec)
}

func (c *RunClaudeCode) Setup(ctx core.SetupContext) error {
	spec, err := decodeRunClaudeCodeSpec(ctx.Configuration)
	if err != nil {
		return err
	}

	return validateRunClaudeCodeSpec(spec)
}

func (c *RunClaudeCode) Execute(ctx core.ExecutionContext) error {
	spec, err := decodeRunClaudeCodeSpec(ctx.Configuration)
	if err != nil {
		return err
	}

	if err := validateRunClaudeCodeSpec(spec); err != nil {
		return err
	}

	resolved, err := runner.ResolveExecutionEnvironment(ctx, spec.EnvironmentFrom, spec.Environment)
	if err != nil {
		return err
	}

	taskID := uuid.New()
	environment := resolved.Variables
	if claudeStepsNeedAPIKey(spec.Steps) {
		environment, err = c.injectCredentials(ctx, environment, spec.Credentials, taskID, spec.ExecutionTimeoutSeconds)
		if err != nil {
			return err
		}
	}

	environment = runner.AttachPlanningSessionEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	environment = runner.AttachArtifactUploadEnv(ctx, environment, spec.ExecutionTimeoutSeconds, spec.IncludeVisualEvidence)

	dispatched, err := runner.MintDispatchForRun(ctx, spec.ExecutionTimeoutSeconds, spec.Steps)
	if err != nil {
		return err
	}
	dispatched.Steps = runner.AppendVisualEvidenceProtocol(dispatched.Steps, runner.HasVisualEvidence(environment))
	dispatched.Steps = runner.AppendPublishLinkProtocol(dispatched.Steps, runner.HasPublishLinks(environment))
	dispatched.Steps = runner.AppendFactoryImaginedLimitPrompt(ctx, dispatched.Steps)
	environment = runner.AttachRunnerEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	task := buildClaudeCodeTask(spec, resolved.Usage, resolved.Setups, dispatched.Steps, dispatched.Attachments, runner.HasPlanningSessionToken(environment))
	task = applyPlanningFollowUp(task, environment, spec)
	if runner.HasPlanningSessionToken(environment) {
		task.Files = runner.AppendPlanningSessionMCPFiles(task.Files)
	}
	task.Files = runner.AppendTaskArtifactMCP(environment, task.Files)
	task.Files = runner.AppendGlobalMCP(environment, task.Files)
	task.Files = runner.AppendPlanningSessionContinuation(ctx, environment, task.Files)
	environment, task.Files = runner.AttachWorkspaceAgentResources(ctx, environment, task.Files)
	task.Commands = runner.ApplyFactoryCheckout(task.Files, task.Commands, spec.Steps, runner.SkipRepositoryCheckout(ctx.Configuration))
	environment, task.Files = runner.AttachFactoryCommitIdentity(ctx, environment, task.Files)
	params := runner.CreateTaskParams{
		TaskID:         taskID.String(),
		MachineType:    spec.MachineType,
		Commands:       task.Commands,
		Files:          task.Files,
		Environment:    environment,
		ExecutionMode:  runner.ExecutionModeHost,
		TimeoutSeconds: spec.ExecutionTimeoutSeconds,
	}

	createdTaskID, err := runner.CreateTask(ctx.RunnerTasks, params)
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}

	return runner.AfterRunnerTaskCreated(ctx, createdTaskID)
}

func (c *RunClaudeCode) injectCredentials(ctx core.ExecutionContext, environment []runner.TaskEnvironmentVariable, credentials runner.AgentCredentials, taskID uuid.UUID, timeoutSeconds int) ([]runner.TaskEnvironmentVariable, error) {
	switch credentials.Source {
	case runner.CredentialsSourceSecret:
		return runner.InjectSecretAPIKey(ctx, environment, envAnthropicAPIKey, credentials.Secret)
	case runner.CredentialsSourceIntegration:
		return runner.InjectIntegrationKeys(ctx, environment, credentials.Integration)
	case runner.CredentialsSourceSubscription:
		return injectClaudeSubscription(ctx, environment, taskID, timeoutSeconds)
	case runner.CredentialsSourceHosted:
		return nil, runner.RejectHostedCredentials(credentials)
	default:
		return nil, fmt.Errorf("invalid credentials source: %s", credentials.Source)
	}
}

func (c *RunClaudeCode) Hooks() []core.Hook {
	return []core.Hook{{Name: runner.HookPoll, Type: core.HookTypeInternal}}
}

func (c *RunClaudeCode) HandleHook(ctx core.ActionHookContext) error {
	switch ctx.Name {
	case runner.HookPoll:
		return runner.PollTask(ctx, FinishedEventType)
	default:
		return fmt.Errorf("unknown hook: %s", ctx.Name)
	}
}

func (c *RunClaudeCode) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusNotFound, nil, nil
}

func (c *RunClaudeCode) Cancel(ctx core.ExecutionContext) error {
	return runner.CancelTask(ctx, FinishedEventType)
}

func (c *RunClaudeCode) Cleanup(ctx core.SetupContext) error { return nil }

// injectClaudeSubscription passes the task owner's Claude subscription token.
// The run token only lets run.js report that Claude rejected the token.
func injectClaudeSubscription(ctx core.ExecutionContext, environment []runner.TaskEnvironmentVariable, taskID uuid.UUID, timeoutSeconds int) ([]runner.TaskEnvironmentVariable, error) {
	if ctx.ClaudeSubscription == nil {
		return nil, fmt.Errorf("connect Claude before this task can run")
	}
	credentials, err := ctx.ClaudeSubscription.Credentials()
	if err != nil {
		return nil, err
	}
	environment = withoutEnvironment(environment,
		envAnthropicAPIKey, envAnthropicAuthToken, envAnthropicBaseURL, envClaudeOAuthToken, runner.EnvClaudeSubscriptionToken)
	environment = append(environment, runner.TaskEnvironmentVariable{Name: envClaudeOAuthToken, Value: credentials.Token})

	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	baseURL := runner.RunnerSuperplaneBaseURL(ctx.BaseURL)
	orgID, orgErr := uuid.Parse(strings.TrimSpace(ctx.OrganizationID))
	if secret == "" || baseURL == "" || orgErr != nil {
		return environment, nil
	}
	token, err := runner.MintClaudeSubscriptionToken(jwt.NewSigner(secret), runner.ClaudeSubscriptionScope{
		Purpose:        runner.ClaudeSubscriptionRunPurpose,
		OrganizationID: orgID,
		ConnectionID:   credentials.ConnectionID,
		TaskID:         taskID,
		Generation:     credentials.CredentialVersion,
	}, time.Duration(timeoutSeconds)*time.Second+time.Hour)
	if err != nil {
		return nil, err
	}
	environment = withoutEnvironment(environment, runner.EnvSuperplaneBaseURL)
	return append(environment,
		runner.TaskEnvironmentVariable{Name: runner.EnvClaudeSubscriptionToken, Value: token},
		runner.TaskEnvironmentVariable{Name: runner.EnvSuperplaneBaseURL, Value: baseURL},
	), nil
}

func withoutEnvironment(environment []runner.TaskEnvironmentVariable, names ...string) []runner.TaskEnvironmentVariable {
	filtered := environment[:0:0]
	for _, variable := range environment {
		if !slices.Contains(names, variable.Name) {
			filtered = append(filtered, variable)
		}
	}
	return filtered
}
