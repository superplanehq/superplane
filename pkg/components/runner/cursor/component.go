package cursor

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
)

const FinishedEventType = "runnerCursor.finished"

//go:embed run.js
var runScript string

//go:embed checkout_fs.js
var checkoutFS string

// RunCursor is available only to workers processing seeded factory canvases.
type RunCursor struct{}

type runSpec struct {
	MachineType      string                        `mapstructure:"machineType"`
	Model            string                        `mapstructure:"model"`
	Steps            []runner.AgentStep            `mapstructure:"steps"`
	WorkingDirectory string                        `mapstructure:"workingDirectory"`
	EnvironmentFrom  []runner.EnvironmentFromEntry `mapstructure:"environmentFrom"`
	Environment      []runner.EnvironmentVariable  `mapstructure:"environment"`
	Timeout          int                           `mapstructure:"executionTimeoutSeconds"`
}

func (*RunCursor) Name() string                  { return models.CursorRunnerComponent }
func (*RunCursor) Label() string                 { return "Run Cursor" }
func (*RunCursor) Icon() string                  { return "code" }
func (*RunCursor) Color() string                 { return "#171717" }
func (*RunCursor) Description() string           { return "Runs Cursor in the task checkout on a pilot runner" }
func (c *RunCursor) Documentation() string       { return c.Description() }
func (*RunCursor) ExampleOutput() map[string]any { return map[string]any{"type": FinishedEventType} }
func (*RunCursor) OutputChannels(any) []core.OutputChannel {
	return []core.OutputChannel{{Name: runner.PassedOutputChannel, Label: "Passed"}, {Name: runner.FailedOutputChannel, Label: "Failed"}}
}

func (*RunCursor) Configuration() []configuration.Field {
	return []configuration.Field{
		runner.MachineTypeField("machineType"), runner.AgentModelField("cursor"),
		runner.AgentStepsField("Run shell commands and Cursor prompts in order.", "Update the checkout.", "git status"),
		runner.AgentWorkingDirectoryField(), runner.EnvironmentFromConfigurationField(), runner.AgentEnvironmentField(""),
		runner.AgentTimeoutField(), runner.AgentSkipRepositoryCheckoutField(),
	}
}

func (*RunCursor) Setup(core.SetupContext) error   { return models.ErrCursorRunIneligible }
func (*RunCursor) Cleanup(core.SetupContext) error { return nil }

func (*RunCursor) Execute(ctx core.ExecutionContext) error {
	var spec runSpec
	decoder, err := runner.NewSpecDecoder(&spec)
	if err != nil {
		return err
	}
	if err := decoder.Decode(ctx.Configuration); err != nil {
		return err
	}
	if err := runner.ValidateAgentSteps(spec.Steps); err != nil {
		return err
	}
	if strings.TrimSpace(spec.Model) == "" {
		return models.ErrCursorModelChoiceRequired
	}
	if spec.Timeout < 0 || spec.Timeout > runner.MaxExecutionTimeoutSecondsRequest {
		return fmt.Errorf("Cursor execution timeout is invalid")
	}
	if spec.Timeout == 0 {
		spec.Timeout = runner.DefaultExecutionTimeoutSeconds
	}
	resolved, err := runner.ResolveExecutionEnvironment(ctx, spec.EnvironmentFrom, spec.Environment)
	if err != nil {
		return err
	}
	dispatch, err := runner.MintDispatchForRun(ctx, spec.Timeout, spec.Steps)
	if err != nil {
		return err
	}
	environment := runner.AttachRunnerEnv(ctx, resolved.Variables, spec.Timeout)
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
		PrepareName: "Prepare Cursor", PrepareScript: runner.NodePrepareScript("check-cursor-sdk", "The approved Cursor SDK image is required", ""),
		RunScriptName: "run.js", RunScript: runScript, WorkingDirectory: spec.WorkingDirectory,
		Steps: spec.Steps, DispatchedSteps: dispatch.Steps, Attachments: dispatch.Attachments,
		Usage: resolved.Usage, Setups: resolved.Setups, Model: spec.Model,
		PromptCommand: func(prompt, model string) string { return runner.PromptNodeCommand(prompt, model, "") },
	})
	files = runner.AppendGlobalMCP(environment, files)
	files = append(files, runner.TaskFile{Path: "checkout_fs.js", Content: checkoutFS, Mode: "0644"})
	environment, files = runner.AttachWorkspaceCheckoutResources(ctx, environment, files)
	commands = runner.ApplyFactoryCheckout(files, commands, spec.Steps, runner.SkipRepositoryCheckout(ctx.Configuration))
	environment, files = runner.AttachFactoryCommitIdentity(ctx, environment, files)
	id, err := runner.CreateTask(ctx.RunnerTasks, runner.CreateTaskParams{
		MachineType: spec.MachineType, Commands: commands, Files: files, Environment: environment,
		ExecutionMode: runner.ExecutionModeHost, TimeoutSeconds: spec.Timeout, CursorSubscription: true,
	})
	if err != nil {
		return err
	}
	return runner.AfterRunnerTaskCreated(ctx, id)
}

func (*RunCursor) Hooks() []core.Hook {
	return []core.Hook{{Name: runner.HookPoll, Type: core.HookTypeInternal}}
}
func (*RunCursor) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name != runner.HookPoll {
		return fmt.Errorf("unknown hook: %s", ctx.Name)
	}
	return runner.PollTask(ctx, FinishedEventType)
}
func (*RunCursor) HandleWebhook(core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusNotFound, nil, nil
}
func (*RunCursor) Cancel(ctx core.ExecutionContext) error {
	return runner.CancelTask(ctx, FinishedEventType)
}
