package superplane

import (
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/claude"
	"github.com/superplanehq/superplane/pkg/components/runner/codex"
	"github.com/superplanehq/superplane/pkg/components/runner/openrouter"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	ComponentName     = "runnerSuperPlane"
	FinishedEventType = "runnerSuperPlane.finished"
)

func init() {
	registry.RegisterAction(ComponentName, &RunSuperPlane{})
	runner.RegisterRunnerComponent(ComponentName)
}

type RunSuperPlane struct{}

func (c *RunSuperPlane) Name() string  { return ComponentName }
func (c *RunSuperPlane) Label() string { return "Run SuperPlane Agent" }
func (c *RunSuperPlane) Icon() string  { return "code" }
func (c *RunSuperPlane) Color() string { return "#1D4ED8" }

func (c *RunSuperPlane) ExampleOutput() map[string]any {
	return map[string]any{
		"type":      FinishedEventType,
		"timestamp": "2026-01-16T17:56:16.680755501Z",
		"data": []any{map[string]any{
			"status":    "succeeded",
			"exit_code": 0,
			"result":    map[string]any{"type": "result", "result": "Done."},
		}},
	}
}

func (c *RunSuperPlane) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{
		{Name: runner.PassedOutputChannel, Label: "Passed"},
		{Name: runner.FailedOutputChannel, Label: "Failed"},
	}
}

func (c *RunSuperPlane) Description() string {
	return "Runs a SuperPlane-hosted coding agent on a fleet runner."
}

func (c *RunSuperPlane) Documentation() string {
	return `Runs a SuperPlane-hosted coding agent on a fleet runner.

This agent uses SuperPlane-hosted models. Select a model on the node, or use the instance SuperPlane agent model. The node does not store an API key.

## Prerequisites
Prompt steps require hosted credit and a model. Bash and JavaScript steps can run without either. Billed fleets still require compute credit.

## Steps
Configure an ordered list of **bash** and **prompt** steps:

- **bash** — shell commands (clone a repo, install deps, run tests, push).
- **prompt** — an agent turn. Later prompts continue the same session.

## Configuration
- **Machine type**: Runner fleet available to the organization (required).
- **Model**: Optional SuperPlane-hosted model. The instance SuperPlane agent model is used when this field is empty. If the organization does not allow that model, SuperPlane uses another allowed model.
- **Steps**: One or more ordered bash commands or agent prompts.
- **Working directory**: Optional starting directory.
- **Execution timeout**: Optional wall-clock limit in seconds (1–86400). Defaults to **3600** (1 hour).

When this agent uses OpenRouter, SuperPlane keeps the selected model. OpenRouter can try other endpoints that serve that same model. When OpenRouter returns a rate limit or a temporary error, SuperPlane waits, then retries the same model. The wait uses Retry-After when the provider sends it. Otherwise SuperPlane waits 30 seconds, then 45 seconds, then 60 seconds. Every 2 successful model calls set the attempt count back to 1. After 4 failed attempts without that reset, the prompt step fails. The live log shows each wait and retry.

## Output
Prompt steps stream agent activity to **View logs**. The finished event includes the latest agent result.

## Output channels
- **Passed**: All steps finished with exit code **0**.
- **Failed**: A bash or prompt step failed (non-zero exit).
`
}

func (c *RunSuperPlane) Configuration() []configuration.Field {
	return []configuration.Field{
		runner.MachineTypeField("machineType"),
		runner.SuperPlaneAgentModelField(),
		runner.AgentStepsField(
			"Ordered bash commands and SuperPlane agent prompts. Add, reorder, and mix freely.",
			"Fix the failing tests and commit the changes.",
			"git clone "+githubcommon.DotCom().CloneURL("org/repo")+" /tmp/repo",
		),
		runner.AgentWorkingDirectoryField(),
		runner.AgentAdditionalInstructionsField(),
		runner.EnvironmentFromConfigurationField(),
		runner.AgentEnvironmentField(""),
		runner.AgentSkipSetupCommandsField(),
		runner.AgentSkipRepositoryCheckoutField(),
		runner.AgentTimeoutField(),
	}
}

func (c *RunSuperPlane) ValidateNodeConfiguration(config map[string]any) error {
	spec, err := decodeRunSuperPlaneSpec(config)
	if err != nil {
		return err
	}
	return validateRunSuperPlaneSpec(spec)
}

func (c *RunSuperPlane) Setup(ctx core.SetupContext) error {
	spec, err := decodeRunSuperPlaneSpec(ctx.Configuration)
	if err != nil {
		return err
	}
	return validateRunSuperPlaneSpec(spec)
}

func (c *RunSuperPlane) Execute(ctx core.ExecutionContext) error {
	spec, err := decodeRunSuperPlaneSpecForExecute(ctx.Configuration)
	if err != nil {
		return err
	}
	if err := validateRunSuperPlaneSpec(spec); err != nil {
		return err
	}

	var runModel core.DefaultHostedLLMModel
	var access core.HostedLLMAccess
	if runner.HasPromptSteps(spec.Steps) {
		runModel, err = resolveSuperPlaneRunModel(ctx, spec)
		if err != nil {
			return err
		}

		access, err = runner.PrepareHostedRun(ctx, runModel.Provider, runModel.Model)
		if err != nil {
			return err
		}

		recordSuperPlaneRunOnConfiguration(ctx.Configuration, runModel)
	}

	resolved, err := runner.ResolveExecutionEnvironment(ctx, spec.EnvironmentFrom, spec.Environment)
	if err != nil {
		return err
	}

	environment := runner.AttachPlanningSessionEnv(ctx, resolved.Variables, spec.ExecutionTimeoutSeconds)
	environment = runner.AttachTaskChatEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	environment = runner.AttachArtifactUploadEnv(ctx, environment, spec.ExecutionTimeoutSeconds, spec.IncludeVisualEvidence)
	environment = runner.AttachRunnerEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	environment = runner.AttachExecutionTimeoutEnv(environment, spec.ExecutionTimeoutSeconds)
	dispatched, err := runner.MintDispatchForRun(ctx, spec.ExecutionTimeoutSeconds, spec.Steps)
	if err != nil {
		return err
	}
	dispatched.Steps = runner.AppendVisualEvidenceProtocol(dispatched.Steps, runner.HasVisualEvidence(environment))
	dispatched.Steps = runner.AppendPublishLinkProtocol(dispatched.Steps, runner.HasPublishLinks(environment))
	dispatched.Steps = runner.AppendFactoryImaginedLimitPrompt(ctx, dispatched.Steps)
	commands, files, err := buildSuperPlaneTask(runModel.Provider, spec, runModel.Model, resolved.Usage, resolved.Setups, environment, dispatched.Steps, dispatched.Attachments)
	if err != nil {
		return err
	}
	files = runner.AppendPlanningSessionContinuation(ctx, environment, files)
	environment, files = runner.AttachWorkspaceAgentResources(ctx, environment, files)
	commands = runner.ApplyFactoryCheckout(files, commands, spec.Steps, runner.SkipRepositoryCheckout(ctx.Configuration))
	environment, files = runner.AttachFactoryCommitIdentity(ctx, environment, files)
	files = runner.AppendTaskArtifactMCP(environment, files)
	files = runner.AppendGlobalMCP(environment, files)

	if runModel.Provider == models.UsageProviderOpenRouter {
		access, err = mintOpenRouterRunnerKey(ctx, access, spec.ExecutionTimeoutSeconds)
		if err != nil {
			return err
		}
	}
	if runModel.IsSet() {
		environment, err = injectSuperPlaneCredentials(environment, runModel.Provider, access)
		if err != nil {
			if runModel.Provider == models.UsageProviderOpenRouter {
				revokeMintedOpenRouterRunnerKey(ctx)
			}
			return err
		}
	}

	taskID, err := runner.CreateTask(ctx.RunnerTasks, runner.CreateTaskParams{
		MachineType:    spec.MachineType,
		Commands:       commands,
		Files:          files,
		Environment:    environment,
		ExecutionMode:  runner.ExecutionModeHost,
		TimeoutSeconds: spec.ExecutionTimeoutSeconds,
	})
	if err != nil {
		if runModel.Provider == models.UsageProviderOpenRouter {
			revokeMintedOpenRouterRunnerKey(ctx)
		}
		return fmt.Errorf("create task: %w", err)
	}
	return runner.AfterRunnerTaskCreated(ctx, taskID)
}

func (c *RunSuperPlane) Hooks() []core.Hook {
	return []core.Hook{{Name: runner.HookPoll, Type: core.HookTypeInternal}}
}

func (c *RunSuperPlane) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name == runner.HookPoll {
		return runner.PollTask(ctx, FinishedEventType)
	}
	return fmt.Errorf("unknown hook: %s", ctx.Name)
}

func (c *RunSuperPlane) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusNotFound, nil, nil
}

func (c *RunSuperPlane) Cancel(ctx core.ExecutionContext) error {
	return runner.CancelTask(ctx, FinishedEventType)
}

func (c *RunSuperPlane) Cleanup(ctx core.SetupContext) error { return nil }

func resolveSuperPlaneRunModel(ctx core.ExecutionContext, spec RunSuperPlaneSpec) (core.DefaultHostedLLMModel, error) {
	selected, ok, err := specSelectedSuperPlaneModel(spec)
	if err != nil {
		return core.DefaultHostedLLMModel{}, err
	}
	if ok {
		return selected, nil
	}
	return resolveSuperPlaneDefaultModel(ctx)
}

func resolveSuperPlaneDefaultModel(ctx core.ExecutionContext) (core.DefaultHostedLLMModel, error) {
	if ctx.HostedLLM == nil {
		return core.DefaultHostedLLMModel{}, fmt.Errorf("hosted credentials are not available")
	}
	defaultModel, err := ctx.HostedLLM.DefaultModel()
	if err != nil {
		return core.DefaultHostedLLMModel{}, err
	}
	if !defaultModel.IsSet() {
		return core.DefaultHostedLLMModel{}, models.ErrSuperPlaneRunnerNoModel
	}
	return defaultModel, nil
}

func recordSuperPlaneRunOnConfiguration(configuration any, defaultModel core.DefaultHostedLLMModel) {
	cfg, ok := configuration.(map[string]any)
	if !ok {
		return
	}
	cfg["hostedProvider"] = defaultModel.Provider
	cfg["model"] = defaultModel.Model
	cfg["credentials"] = map[string]any{"source": runner.CredentialsSourceHosted}
}

func injectSuperPlaneCredentials(
	environment []runner.TaskEnvironmentVariable,
	provider string,
	access core.HostedLLMAccess,
) ([]runner.TaskEnvironmentVariable, error) {
	switch provider {
	case models.UsageProviderAnthropic:
		return runner.InjectHostedCredentials(environment, envAnthropicAPIKey, access.APIKey, envAnthropicBaseURL, access.BaseURL), nil
	case models.UsageProviderOpenAI:
		return runner.InjectHostedCredentials(environment, envOpenAIAPIKey, access.APIKey, envOpenAIBaseURL, access.BaseURL), nil
	case models.UsageProviderOpenRouter:
		return runner.InjectHostedCredentials(environment, envOpenRouterAPIKey, access.APIKey, envOpenRouterBaseURL, access.BaseURL), nil
	default:
		return nil, fmt.Errorf("unsupported SuperPlane agent provider: %s", provider)
	}
}

func buildSuperPlaneTask(
	provider string,
	spec RunSuperPlaneSpec,
	model string,
	usage string,
	setups []runner.IntegrationSetup,
	environment []runner.TaskEnvironmentVariable,
	dispatched []runner.AgentStep,
	attachments []runner.TaskAttachment,
) ([]runner.TaskCommand, []runner.TaskFile, error) {
	switch provider {
	case "":
		commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
			PrepareName:      "Prepare scripts",
			PrepareScript:    runner.NodePrepareScript("", "", spec.WorkingDirectory),
			Steps:            spec.Steps,
			WorkingDirectory: spec.WorkingDirectory,
			DispatchedSteps:  dispatched,
			Setups:           setups,
			Attachments:      attachments,
		})
		return commands, files, nil
	case models.UsageProviderAnthropic:
		claudeSpec := claude.RunClaudeCodeSpec{
			MachineType:             spec.MachineType,
			Steps:                   spec.Steps,
			Model:                   model,
			ThinkingLevel:           spec.ThinkingLevel,
			WorkingDirectory:        spec.WorkingDirectory,
			ExecutionTimeoutSeconds: spec.ExecutionTimeoutSeconds,
		}
		task := claude.ApplyPlanningFollowUp(claude.BuildDispatchedBrokerTask(claudeSpec, usage, setups, dispatched, attachments, runner.HasPlanningSessionToken(environment)), environment, claudeSpec)
		return withPlanningSessionFiles(task.Commands, task.Files, environment)
	case models.UsageProviderOpenAI:
		codexSpec := codex.RunCodexSpec{
			MachineType:             spec.MachineType,
			Steps:                   spec.Steps,
			Model:                   model,
			ThinkingLevel:           spec.ThinkingLevel,
			WorkingDirectory:        spec.WorkingDirectory,
			ExecutionTimeoutSeconds: spec.ExecutionTimeoutSeconds,
		}
		task := codex.ApplyPlanningFollowUp(codex.BuildDispatchedBrokerTask(codexSpec, usage, setups, dispatched, attachments, runner.HasPlanningSessionToken(environment)), environment, codexSpec)
		return withPlanningSessionFiles(task.Commands, task.Files, environment)
	case models.UsageProviderOpenRouter:
		openRouterSpec := openrouter.RunOpenRouterSpec{
			MachineType:             spec.MachineType,
			Steps:                   spec.Steps,
			Model:                   model,
			ThinkingLevel:           spec.ThinkingLevel,
			WorkingDirectory:        spec.WorkingDirectory,
			ExecutionTimeoutSeconds: spec.ExecutionTimeoutSeconds,
		}
		task := openrouter.ApplyPlanningFollowUp(
			openrouter.BuildDispatchedBrokerTask(openRouterSpec, usage, setups, dispatched, attachments, runner.HasPlanningSessionToken(environment)),
			environment,
			openRouterSpec,
		)
		return withPlanningSessionFiles(task.Commands, task.Files, environment)
	default:
		return nil, nil, fmt.Errorf("unsupported SuperPlane agent provider: %s", provider)
	}
}

func withPlanningSessionFiles(
	commands []runner.TaskCommand,
	files []runner.TaskFile,
	environment []runner.TaskEnvironmentVariable,
) ([]runner.TaskCommand, []runner.TaskFile, error) {
	if runner.HasPlanningSessionToken(environment) {
		files = runner.AppendPlanningSessionMCPFiles(files)
	}
	return commands, files, nil
}
