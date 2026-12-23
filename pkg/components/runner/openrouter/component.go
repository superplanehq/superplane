package openrouter

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/superplanehq/superplane/pkg/bedrock"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	ComponentName       = "runnerOpenRouter"
	FinishedEventType   = "runnerOpenRouter.finished"
	envOpenRouterAPIKey = "OPENROUTER_API_KEY"
)

func init() {
	registry.RegisterAction(ComponentName, &RunOpenRouter{})
	runner.RegisterRunnerComponent(ComponentName)
}

type RunOpenRouter struct{}

func (c *RunOpenRouter) Name() string  { return ComponentName }
func (c *RunOpenRouter) Label() string { return "Run OpenRouter Agent" }
func (c *RunOpenRouter) Icon() string  { return "code" }
func (c *RunOpenRouter) Color() string { return "#6566F1" }

func (c *RunOpenRouter) ExampleOutput() map[string]any {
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

func (c *RunOpenRouter) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{
		{Name: runner.PassedOutputChannel, Label: "Passed"},
		{Name: runner.FailedOutputChannel, Label: "Failed"},
	}
}

func (c *RunOpenRouter) Description() string {
	return "Runs a SuperPlane OpenRouter agent on a fleet runner"
}

func (c *RunOpenRouter) Documentation() string {
	return `Runs a SuperPlane OpenRouter agent on a fleet runner. The runner starts OpenCode with the selected OpenRouter model.

## Prerequisites
- The ` + "`opencode`" + ` CLI is installed on the runner machine and available on ` + "`PATH`" + `.
- Node.js on the runner ` + "`PATH`" + `.
- An OpenRouter API key stored as a SuperPlane secret or an OpenRouter integration.

## Steps
Configure an ordered list of **bash** and **prompt** steps:

- **bash** — shell commands (clone a repo, install deps, run tests, push).
- **prompt** — one OpenCode turn in the same working directory. Later prompts continue one OpenCode session.

## Configuration
- **Machine type**: Runner fleet available to the organization (required).
- **Steps**: One or more ordered bash commands or agent prompts.
- **Credentials**: SuperPlane secret or OpenRouter integration used as ` + "`OPENROUTER_API_KEY`" + `.
- **Model**: Required. Select a model from Workspace Models.
- **Working directory**: Optional starting directory.
- **Execution timeout**: Optional wall-clock limit in seconds (1–86400). Defaults to **3600** (1 hour).

SuperPlane keeps the selected OpenRouter model. OpenRouter can try other endpoints that serve that same model. When OpenRouter returns a rate limit or a temporary error, SuperPlane waits, then retries the same model. The wait uses Retry-After when the provider sends it. Otherwise SuperPlane waits 30 seconds, then 45 seconds, then 60 seconds. Every 2 successful model calls set the attempt count back to 1. After 4 failed attempts without that reset, the prompt step fails. The live log shows each wait and retry.

Use **Run SuperPlane Agent** for SuperPlane-hosted credentials.

## Output channels
- **Passed**: All steps finished with exit code **0**.
- **Failed**: A bash or prompt step failed (non-zero exit).
`
}

func (c *RunOpenRouter) Configuration() []configuration.Field {
	model := runner.AgentModelField("openrouter")
	model.Required = true
	return []configuration.Field{
		runner.MachineTypeField("machineType"),
		runner.AgentCredentialsField(runner.AgentCredentialsOptions{
			SecretLabel:      "OpenRouter API Key",
			IntegrationName:  "openrouter",
			IntegrationLabel: "Integration",
		}),
		model,
		runner.AgentStepsField(
			"Ordered bash commands and OpenRouter agent prompts. Add, reorder, and mix freely.",
			"Fix the failing tests and commit the changes.",
			"git clone "+githubcommon.DotCom().CloneURL("org/repo")+" /tmp/repo",
		),
		runner.AgentWorkingDirectoryField(),
		runner.AgentAdditionalInstructionsField(),
		runner.EnvironmentFromConfigurationField(),
		runner.AgentEnvironmentField(envOpenRouterAPIKey),
		runner.AgentEnableReviewerField(),
		runner.AgentSkipSetupCommandsField(),
		runner.AgentSkipRepositoryCheckoutField(),
		runner.AgentTimeoutField(),
	}
}

func (c *RunOpenRouter) ValidateNodeConfiguration(config map[string]any) error {
	spec, err := decodeRunOpenRouterSpec(config)
	if err != nil {
		return err
	}
	return validateRunOpenRouterSpec(spec)
}

func (c *RunOpenRouter) Setup(ctx core.SetupContext) error {
	spec, err := decodeRunOpenRouterSpec(ctx.Configuration)
	if err != nil {
		return err
	}
	return validateRunOpenRouterSpec(spec)
}

func (c *RunOpenRouter) Execute(ctx core.ExecutionContext) error {
	spec, err := decodeRunOpenRouterSpec(ctx.Configuration)
	if err != nil {
		return err
	}
	if err := validateRunOpenRouterSpec(spec); err != nil {
		return err
	}

	resolved, err := runner.ResolveExecutionEnvironment(ctx, spec.EnvironmentFrom, spec.Environment)
	if err != nil {
		return err
	}
	environment, err := injectAgentCredentials(ctx, resolved.Variables, spec)
	if err != nil {
		return err
	}

	environment = runner.AttachPlanningSessionEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	environment = runner.AttachArtifactUploadEnv(ctx, environment, spec.ExecutionTimeoutSeconds, spec.IncludeVisualEvidence)
	environment = runner.AttachExecutionTimeoutEnv(environment, spec.ExecutionTimeoutSeconds)

	dispatched, err := runner.MintDispatchForRun(ctx, spec.ExecutionTimeoutSeconds, spec.Steps)
	if err != nil {
		return err
	}
	dispatched.Steps = runner.AppendVisualEvidenceProtocol(dispatched.Steps, runner.HasVisualEvidence(environment))
	dispatched.Steps = runner.AppendPublishLinkProtocol(dispatched.Steps, runner.HasPublishLinks(environment))
	dispatched.Steps = runner.AppendFactoryImaginedLimitPrompt(ctx, dispatched.Steps)
	environment = runner.AttachRunnerEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	task := BuildDispatchedBrokerTask(spec, resolved.Usage, resolved.Setups, dispatched.Steps, dispatched.Attachments, runner.HasPlanningSessionToken(environment))
	task = applyPlanningFollowUp(task, environment, spec)
	task = attachPlanningSessionFiles(task, environment)
	task.Files = runner.AppendTaskArtifactMCP(environment, task.Files)
	task.Files = runner.AppendGlobalMCP(environment, task.Files)
	task.Files = runner.AppendPlanningSessionContinuation(ctx, environment, task.Files)
	environment, task.Files = runner.AttachWorkspaceAgentResources(ctx, environment, task.Files)
	task.Commands = runner.ApplyFactoryCheckout(task.Files, task.Commands, spec.Steps, runner.SkipRepositoryCheckout(ctx.Configuration))
	environment, task.Files = runner.AttachFactoryCommitIdentity(ctx, environment, task.Files)
	taskID, err := runner.CreateTask(ctx.RunnerTasks, runner.CreateTaskParams{
		Reviewer: runner.ReviewerFor(ctx.Configuration, runner.ReviewerRoute{
			Harness: "openrouter", Source: spec.Credentials.Source, Model: spec.Model, ThinkingLevel: spec.ThinkingLevel,
		}),
		MachineType:    spec.MachineType,
		Commands:       task.Commands,
		Files:          task.Files,
		Environment:    environment,
		ExecutionMode:  runner.ExecutionModeHost,
		TimeoutSeconds: spec.ExecutionTimeoutSeconds,
	})
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}
	return runner.AfterRunnerTaskCreated(ctx, taskID)
}

func injectAgentCredentials(ctx core.ExecutionContext, environment []runner.TaskEnvironmentVariable, spec RunOpenRouterSpec) ([]runner.TaskEnvironmentVariable, error) {
	for _, variable := range environment {
		if variable.Name == bedrock.KeyEnv || variable.Name == bedrock.RegionEnv {
			return nil, fmt.Errorf("Amazon Bedrock credentials must come from the workspace connection")
		}
	}
	if spec.LLMProvider != models.UsageProviderBedrock {
		return injectOpenRouterCredentials(ctx, environment, spec.Credentials)
	}
	if spec.Credentials.Integration.Name != models.UsageProviderBedrock {
		return nil, fmt.Errorf("select the organization's Amazon Bedrock connection")
	}
	secrets, ok := ctx.Secrets.(interface {
		GetBedrockAgentSecrets(string) (core.IntegrationSecrets, error)
	})
	if !ok || ctx.Factory == nil || ctx.HostedLLM == nil {
		return nil, fmt.Errorf("Amazon Bedrock requires a workspace connection")
	}
	if err := ctx.HostedLLM.AssertModelSelectable(models.UsageProviderBedrock, models.UsageFundingSourceBYOK, strings.TrimSpace(spec.Model)); err != nil {
		return nil, err
	}
	connection, err := secrets.GetBedrockAgentSecrets(spec.Credentials.Integration.Name)
	if err != nil {
		return nil, err
	}
	region := string(connection.Values[bedrock.RegionEnv])
	if _, err := bedrock.Endpoint(region); err != nil {
		return nil, err
	}
	if !bedrock.ValidTarget(region, strings.TrimSpace(spec.Model)) {
		return nil, fmt.Errorf("select an Amazon Bedrock model or inference profile for the connected Region")
	}
	return runner.InjectHostedAPIKey(environment, bedrock.KeyEnv, string(connection.Values[bedrock.KeyEnv]),
		runner.TaskEnvironmentVariable{Name: bedrock.RegionEnv, Value: region}), nil
}

func injectOpenRouterCredentials(ctx core.ExecutionContext, environment []runner.TaskEnvironmentVariable, credentials runner.AgentCredentials) ([]runner.TaskEnvironmentVariable, error) {
	switch credentials.Source {
	case runner.CredentialsSourceSecret:
		return runner.InjectSecretAPIKey(ctx, environment, envOpenRouterAPIKey, credentials.Secret)
	case runner.CredentialsSourceIntegration:
		return runner.InjectIntegrationKeys(ctx, environment, credentials.Integration)
	case runner.CredentialsSourceHosted:
		return nil, runner.RejectHostedCredentials(credentials)
	default:
		return nil, fmt.Errorf("invalid credentials source: %s", credentials.Source)
	}
}

func (c *RunOpenRouter) Hooks() []core.Hook {
	return []core.Hook{{Name: runner.HookPoll, Type: core.HookTypeInternal}}
}

func (c *RunOpenRouter) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name == runner.HookPoll {
		return runner.PollTask(ctx, FinishedEventType)
	}
	return fmt.Errorf("unknown hook: %s", ctx.Name)
}

func (c *RunOpenRouter) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusNotFound, nil, nil
}

func (c *RunOpenRouter) Cancel(ctx core.ExecutionContext) error {
	return runner.CancelTask(ctx, FinishedEventType)
}

func (c *RunOpenRouter) Cleanup(ctx core.SetupContext) error { return nil }
