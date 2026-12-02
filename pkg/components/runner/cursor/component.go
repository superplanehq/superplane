package cursor

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	ComponentName     = models.CursorRunnerComponent
	FinishedEventType = ComponentName + ".finished"
	OwnerKeyFile      = "cursor_owner_key"
)

//go:embed run.js
var runScript string

func init() {
	registry.RegisterAction(ComponentName, &RunCursor{})
	runner.RegisterRunnerComponent(ComponentName)
}

type RunCursor struct{}

func (c *RunCursor) Name() string  { return ComponentName }
func (c *RunCursor) Label() string { return "Run Cursor Agent" }
func (c *RunCursor) Icon() string  { return "code" }
func (c *RunCursor) Color() string { return "#26251E" }

func (c *RunCursor) ExampleOutput() map[string]any {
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

func (c *RunCursor) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{
		{Name: runner.PassedOutputChannel, Label: "Passed"},
		{Name: runner.FailedOutputChannel, Label: "Failed"},
	}
}

func (c *RunCursor) Description() string {
	return "Run prompt and shell steps with a Cursor model on a fleet runner."
}

func (c *RunCursor) Documentation() string {
	return `Run shell commands and prompts in the configured order. Prompt steps share one Grok Build conversation in the runner checkout.

Assign the task to a workspace member who connected Cursor in Workspace Settings → Models. Use a trusted local runner, repository, and automation. Processes that run as the runner user can read the owner's key during the task.

## Subscription usage

Each prompt uses the selected model on the task owner's subscription. Cursor supplies the model's default parameters. Some models require Max Mode. Before a live test, verify that the X subscription blocks paid Additional Usage. With Auto Top-up off, existing prepaid credit can still pay for overages. [Spending controls](https://docs.grok.com/x-subscription/spending-caps)

Check the SDK-tagged runs in Grok's usage dashboard for included usage and additional spend. [SDK billing](https://docs.grok.com/build/agents-window/sdk/typescript#usage-and-billing) · [Usage dashboard](https://grok.com/dashboard/usage)
`
}

func (c *RunCursor) Configuration() []configuration.Field {
	return []configuration.Field{
		runner.MachineTypeField("machineType"),
		runner.AgentModelField("cursor"),
		runner.AgentStepsField(
			"Shell commands and Cursor prompts in execution order.",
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

func validatedSpec(raw any) (runner.AgentRunSpec, error) {
	spec, err := runner.DecodeAgentRunSpec(raw)
	if err != nil {
		return spec, err
	}
	spec.Model = strings.TrimSpace(spec.Model)
	if spec.Model == "" {
		spec.Model = models.CursorModel
	}
	spec.ThinkingLevel = ""
	return spec, spec.Validate("CURSOR_API_KEY")
}

func (c *RunCursor) ValidateNodeConfiguration(config map[string]any) error {
	_, err := validatedSpec(config)
	return err
}

func (c *RunCursor) Setup(ctx core.SetupContext) error {
	_, err := validatedSpec(ctx.Configuration)
	return err
}

func (c *RunCursor) Execute(ctx core.ExecutionContext) error {
	spec, err := validatedSpec(ctx.Configuration)
	if err != nil {
		return err
	}
	if ctx.CursorSubscription == nil {
		return fmt.Errorf("assign the task to a member with a Cursor connection before running this automation")
	}
	if err := ctx.CursorSubscription.RequireOwner(); err != nil {
		return err
	}
	resolved, err := runner.ResolveExecutionEnvironment(ctx, spec.EnvironmentFrom, spec.Environment)
	if err != nil {
		return err
	}
	environment := spec.AttachAgentCapabilities(ctx, resolved.Variables)
	return runner.DispatchAgentRun(ctx, spec, "", environment, func(dispatched runner.MintedAgentDispatch, planning bool) runner.AgentTask {
		commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
			PrepareName:      "Prepare Cursor",
			PrepareScript:    cursorPrepareScript(),
			RunScriptName:    "run.js",
			RunScript:        runScript,
			WorkingDirectory: spec.WorkingDirectory,
			Steps:            spec.Steps,
			DispatchedSteps:  dispatched.Steps,
			Attachments:      dispatched.Attachments,
			InspectImages:    planning,
			Usage:            resolved.Usage,
			Setups:           resolved.Setups,
			Model:            spec.Model,
			PromptCommand:    func(name, model string) string { return runner.PromptNodeCommand(name, model, "") },
		})
		task := runner.AgentTask{Commands: commands, Files: append(files, runner.TaskFile{Path: OwnerKeyFile, Mode: "0600"})}
		if planning {
			task = task.AppendPlanningFollowUp(spec)
		}
		return task
	})
}

// Recheck after claim. The task may have changed owners while it was queued.
func cursorPrepareScript() string {
	return `if [ ! -s "$SUPERPLANE_TASK_DIR/` + OwnerKeyFile + `" ]; then
  echo "Assign this task to a member with a Cursor connection in Workspace Settings → Models." >&2
  return 1
fi
` + runner.NodePrepareScript("", "", "")
}

func (c *RunCursor) Hooks() []core.Hook {
	return []core.Hook{{Name: runner.HookPoll, Type: core.HookTypeInternal}}
}

func (c *RunCursor) HandleHook(ctx core.ActionHookContext) error {
	if ctx.Name == runner.HookPoll {
		return runner.PollTask(ctx, FinishedEventType)
	}
	return fmt.Errorf("unknown hook: %s", ctx.Name)
}

func (c *RunCursor) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusNotFound, nil, nil
}

func (c *RunCursor) Cancel(ctx core.ExecutionContext) error {
	return runner.CancelTask(ctx, FinishedEventType)
}

func (c *RunCursor) Cleanup(ctx core.SetupContext) error { return nil }
