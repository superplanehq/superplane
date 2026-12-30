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

// RunCursor is an internal worker action for factory tasks.
type RunCursor struct{}

type runSpec struct {
	MachineType           string                        `mapstructure:"machineType"`
	Model                 string                        `mapstructure:"model"`
	Variant               *string                       `mapstructure:"cursorVariant"`
	Steps                 []runner.AgentStep            `mapstructure:"steps"`
	WorkingDirectory      string                        `mapstructure:"workingDirectory"`
	EnvironmentFrom       []runner.EnvironmentFromEntry `mapstructure:"environmentFrom"`
	Environment           []runner.EnvironmentVariable  `mapstructure:"environment"`
	Timeout               int                           `mapstructure:"executionTimeoutSeconds"`
	IncludeVisualEvidence bool                          `mapstructure:"includeVisualEvidence"`
}

func (*RunCursor) Name() string  { return models.CursorRunnerComponent }
func (*RunCursor) Label() string { return "Run Grok Build" }
func (*RunCursor) Icon() string  { return "code" }
func (*RunCursor) Color() string { return "#171717" }
func (*RunCursor) Description() string {
	return "Runs Grok Build in the task checkout"
}
func (c *RunCursor) Documentation() string       { return c.Description() }
func (*RunCursor) ExampleOutput() map[string]any { return map[string]any{"type": FinishedEventType} }
func (*RunCursor) OutputChannels(any) []core.OutputChannel {
	return []core.OutputChannel{{Name: runner.PassedOutputChannel, Label: "Passed"}, {Name: runner.FailedOutputChannel, Label: "Failed"}}
}

func (*RunCursor) Configuration() []configuration.Field {
	return []configuration.Field{
		runner.MachineTypeField("machineType"), runner.AgentModelField("cursor"),
		runner.AgentStepsField("Run shell commands and Grok Build prompts in order.", "Update the checkout.", "git status"),
		runner.AgentWorkingDirectoryField(), runner.AgentAdditionalInstructionsField(),
		runner.EnvironmentFromConfigurationField(), runner.AgentEnvironmentField(""),
		runner.AgentTimeoutField(), runner.AgentEnableReviewerField(),
		runner.AgentSkipSetupCommandsField(), runner.AgentSkipRepositoryCheckoutField(),
	}
}

func (*RunCursor) Setup(ctx core.SetupContext) error {
	if ctx.Factory == nil {
		return models.ErrCursorRunIneligible
	}
	return nil
}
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
		return fmt.Errorf("Grok Build execution timeout is invalid")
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
	// Only the run attached to the session receives its token. Other
	// planning runs inherit read-only access.
	if !ctx.RunnerPlanningReadOnly {
		environment := runner.AttachPlanningSessionEnv(ctx, resolved.Variables, spec.Timeout)
		if canUseTaskTools(ctx, environment) {
			environment = runner.AttachArtifactUploadEnv(ctx, environment, spec.Timeout, spec.IncludeVisualEvidence)
			dispatch.Steps = runner.AppendVisualEvidenceProtocol(dispatch.Steps, runner.HasVisualEvidence(environment))
			dispatch.Steps = runner.AppendPublishLinkProtocol(dispatch.Steps, runner.HasPublishLinks(environment))
		}
		resolved.Variables = runner.AttachRunnerEnv(ctx, environment, spec.Timeout)
	}
	dispatch.Steps = runner.AppendFactoryImaginedLimitPrompt(ctx, dispatch.Steps)
	id, err := runner.CreateTask(ctx.RunnerTasks, spec.buildTask(ctx, resolved, dispatch))
	if err != nil {
		return err
	}
	return runner.AfterRunnerTaskCreated(ctx, id)
}

// Merge confidence supplies a separate, restricted runner environment.
// Only ordinary tasks on the ephemeral runner can use the SDK shell.
func canUseTaskTools(ctx core.ExecutionContext, environment []runner.TaskEnvironmentVariable) bool {
	return !ctx.RunnerPlanningReadOnly && ctx.RunnerEnvironment == nil && !runner.HasPlanningSessionToken(environment)
}

func (spec runSpec) buildTask(ctx core.ExecutionContext, resolved runner.ResolvedEnvironment, dispatch runner.MintedAgentDispatch) runner.CreateTaskParams {
	environment := resolved.Variables
	taskTools := "no"
	if canUseTaskTools(ctx, environment) {
		taskTools = "yes"
	}
	promptEnvironment := "SUPERPLANE_CURSOR_TASK_TOOLS=" + taskTools + " "
	if ctx.RunnerPlanningReadOnly {
		promptEnvironment += "SUPERPLANE_CURSOR_PLANNING_READ_ONLY=yes "
	}
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
		PrepareName: "Prepare Grok Build", PrepareScript: runner.NodePrepareScript("check-cursor-sdk", "Grok Build requires an approved runner image with the SDK", ""),
		RunScriptName: "run.js", RunScript: runScript, WorkingDirectory: spec.WorkingDirectory,
		Steps: spec.Steps, DispatchedSteps: dispatch.Steps, Attachments: dispatch.Attachments,
		Usage: resolved.Usage, Setups: resolved.Setups, Model: spec.Model,
		PromptCommand: func(prompt, model string) string {
			return promptEnvironment + spec.withVariant(runner.PromptNodeCommand(prompt, model, ""))
		},
	})
	if runner.HasPlanningSessionToken(environment) {
		files = runner.AppendPlanningSessionMCPFiles(files)
		files = runner.AppendAttachmentSetupFiles(append(files, runner.FollowUpLoopFile()))
		files = runner.AppendPlanningSessionContinuation(ctx, environment, files)
		commands = append(commands, spec.planningFollowUp())
	}
	files = runner.AppendTaskArtifactMCP(environment, files)
	files = runner.AppendGlobalMCP(environment, files)
	files = append(files, runner.TaskFile{Path: "checkout_fs.js", Content: checkoutFS, Mode: "0644"})
	environment, files = runner.AttachWorkspaceCheckoutResources(ctx, environment, files)
	commands = runner.ApplyFactoryCheckout(files, commands, spec.Steps, runner.SkipRepositoryCheckout(ctx.Configuration))
	environment, files = runner.AttachFactoryCommitIdentity(ctx, environment, files)
	prepareCursorFiles(files)
	return runner.CreateTaskParams{
		Reviewer: runner.ReviewerFor(ctx.Configuration, runner.ReviewerRoute{
			Harness: "cursor", Source: runner.CredentialsSourceSubscription, Model: spec.Model, CursorVariant: spec.Variant,
		}),
		MachineType: spec.MachineType, Commands: commands, Files: files, Environment: environment,
		ExecutionMode: runner.ExecutionModeHost, TimeoutSeconds: spec.Timeout, CursorSubscription: true,
		IsolateRefinementEnv: ctx.RunnerPlanningReadOnly,
	}
}

// Keep the built-in templates' shared files in the task's private directory.
// preparePrompt maps their names to the same paths for the SDK.
func prepareCursorFiles(files []runner.TaskFile) {
	for i := range files {
		file := &files[i]
		switch {
		case file.Path == runner.LLMUsageTaskFile().Path:
			file.Content = `require("./run").mergeUsage();`
		case file.Path == runner.WorkspaceCheckoutScriptPath:
			file.Content = strings.ReplaceAll(file.Content, "> /tmp/pr.diff", `> "$SUPERPLANE_TASK_DIR/cursor-pr.diff"`)
		case strings.HasPrefix(file.Path, "steps/") && strings.HasSuffix(file.Path, ".sh"):
			// Keep merge evidence in the same private directory as the checkout diff.
			file.Content = strings.ReplaceAll(file.Content, "diff=/tmp/pr.diff", `diff="$SUPERPLANE_TASK_DIR/cursor-pr.diff"`)
			file.Content = strings.ReplaceAll(file.Content, "snapshot=/tmp/merge-confidence.snapshot", `snapshot="$SUPERPLANE_TASK_DIR/cursor-merge-confidence.snapshot"`)
			for _, name := range []string{"proposal.json", "review-request.json"} {
				file.Content = strings.ReplaceAll(file.Content, "rm -f /tmp/"+name, `rm -f "$SUPERPLANE_TASK_DIR/cursor-`+name+`"`)
				file.Content = strings.ReplaceAll(file.Content, "fs.readFileSync('/tmp/"+name+"'", "fs.readFileSync(process.env.SUPERPLANE_TASK_DIR + '/cursor-"+name+"'")
			}
		}
	}
}

func (spec runSpec) planningFollowUp() runner.TaskCommand {
	workdir := spec.WorkingDirectory
	for i := len(spec.Steps) - 1; i >= 0; i-- {
		step := spec.Steps[i]
		if runner.NormalizeAgentStepType(step.Type) == runner.AgentStepPrompt {
			workdir = runner.EffectiveWorkingDirectory(workdir, step.WorkingDirectory)
			break
		}
	}
	return runner.TaskCommand{
		Name:    "Wait for the next message",
		Command: runner.WrapAgentStepCommand(runner.WrapPromptCommandInWorkingDirectory(workdir, "SUPERPLANE_STOP_ON_FOLLOW_UP_FAILURE=yes "+spec.withVariant(runner.FollowUpLoopCommand(spec.Model, "")))),
		Kind:    runner.LiveLogKindPrompt,
		Preview: "Wait for the next user message",
	}
}

func (spec runSpec) withVariant(command string) string {
	// A missing argument selects the provider default; an empty one selects no variant.
	if spec.Variant == nil {
		return command
	}
	return command + " " + runner.ShellSingleQuote(strings.TrimSpace(*spec.Variant))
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
