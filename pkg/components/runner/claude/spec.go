package claude

import (
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/components/runner"
)

const (
	envAnthropicAPIKey    = "ANTHROPIC_API_KEY"
	envAnthropicBaseURL   = "ANTHROPIC_BASE_URL"
	envAnthropicAuthToken = "ANTHROPIC_AUTH_TOKEN"
	// envClaudeOAuthToken carries a Claude subscription token (`claude setup-token`).
	// run.js drops --bare when it is set, because bare mode never reads OAuth.
	envClaudeOAuthToken = "CLAUDE_CODE_OAUTH_TOKEN"
)

// ClaudeCodeStep is one ordered bash or prompt action in a Run Claude Code node.
type ClaudeCodeStep = runner.AgentStep

// RunClaudeCodeSpec is persisted runnerClaudeCode node configuration.
type RunClaudeCodeSpec struct {
	MachineType             string                        `mapstructure:"machineType"`
	Steps                   []ClaudeCodeStep              `mapstructure:"steps"`
	Credentials             runner.AgentCredentials       `mapstructure:"credentials"`
	Model                   string                        `mapstructure:"model"`
	ThinkingLevel           string                        `mapstructure:"thinkingLevel"`
	WorkingDirectory        string                        `mapstructure:"workingDirectory"`
	EnvironmentFrom         []runner.EnvironmentFromEntry `mapstructure:"environmentFrom"`
	Environment             []runner.EnvironmentVariable  `mapstructure:"environment"`
	ExecutionTimeoutSeconds int                           `mapstructure:"executionTimeoutSeconds"` // 0 = runner.DefaultExecutionTimeoutSeconds
	IncludeVisualEvidence   bool                          `mapstructure:"includeVisualEvidence"`

	// Legacy fields — migrated into Steps when Steps is empty.
	Prompt              string `mapstructure:"prompt"`
	EnableSetupCommands bool   `mapstructure:"enable_setup_commands"`
	SetupCommands       string `mapstructure:"setup_commands"`
	EnableAfterCommands bool   `mapstructure:"enable_after_commands"`
	AfterCommands       string `mapstructure:"after_commands"`
}

// ClaudeCodeTask is the ordered runner commands and task files for a run.
// Helpers (formatter, step scripts) ship via files under SUPERPLANE_TASK_DIR;
// the first command only checks prerequisites and initializes mutable state.
type ClaudeCodeTask struct {
	Commands []runner.TaskCommand
	Files    []runner.TaskFile
}

func decodeRunClaudeCodeSpec(raw any) (RunClaudeCodeSpec, error) {
	var spec RunClaudeCodeSpec
	dec, err := runner.NewSpecDecoder(&spec)
	if err != nil {
		return RunClaudeCodeSpec{}, fmt.Errorf("runnerClaudeCode spec decoder: %w", err)
	}
	if err := dec.Decode(raw); err != nil {
		return RunClaudeCodeSpec{}, fmt.Errorf("decode runnerClaudeCode configuration: %w", err)
	}
	applyRunClaudeCodeSpecDefaults(&spec)
	return spec, nil
}

func applyRunClaudeCodeSpecDefaults(spec *RunClaudeCodeSpec) {
	if spec.ExecutionTimeoutSeconds <= 0 {
		spec.ExecutionTimeoutSeconds = runner.DefaultExecutionTimeoutSeconds
	}
	if thinking, err := spec.normalizeThinkingLevel(); err == nil {
		spec.ThinkingLevel = thinking
	}
	migrateLegacyClaudeCodeSteps(spec)
}

func migrateLegacyClaudeCodeSteps(spec *RunClaudeCodeSpec) {
	if len(spec.Steps) > 0 {
		return
	}

	var steps []ClaudeCodeStep
	if spec.EnableSetupCommands {
		if cmd := strings.TrimSpace(spec.SetupCommands); cmd != "" {
			steps = append(steps, ClaudeCodeStep{Name: "Setup", Type: runner.AgentStepBash, Command: &cmd})
		}
	}
	if prompt := strings.TrimSpace(spec.Prompt); prompt != "" {
		steps = append(steps, ClaudeCodeStep{Name: "Prompt", Type: runner.AgentStepPrompt, Prompt: &prompt})
	}
	if spec.EnableAfterCommands {
		if cmd := strings.TrimSpace(spec.AfterCommands); cmd != "" {
			steps = append(steps, ClaudeCodeStep{Name: "After", Type: runner.AgentStepBash, Command: &cmd})
		}
	}
	spec.Steps = steps
}

func validateRunClaudeCodeSpec(spec RunClaudeCodeSpec) error {
	if strings.TrimSpace(spec.MachineType) == "" {
		return fmt.Errorf("machine type is required")
	}
	if err := runner.ValidateAgentSteps(spec.Steps); err != nil {
		return err
	}
	if err := runner.RejectHostedCredentials(spec.Credentials); err != nil {
		return err
	}
	if err := validateClaudeCredentials(spec.Credentials); err != nil {
		return err
	}
	if err := runner.ValidateEnvironmentFrom(spec.EnvironmentFrom); err != nil {
		return err
	}
	if err := runner.ValidateEnvironment(spec.Environment); err != nil {
		return err
	}
	if err := runner.ValidateReservedEnvironmentNames(spec.Environment, envAnthropicAPIKey, envClaudeOAuthToken); err != nil {
		return err
	}
	if spec.ExecutionTimeoutSeconds != 0 {
		if spec.ExecutionTimeoutSeconds < 1 || spec.ExecutionTimeoutSeconds > runner.MaxExecutionTimeoutSecondsRequest {
			return fmt.Errorf("execution timeout must be between 1 and %d seconds, or 0 to use the default (%d seconds)", runner.MaxExecutionTimeoutSecondsRequest, runner.DefaultExecutionTimeoutSeconds)
		}
	}
	_, err := spec.normalizeThinkingLevel()
	return err
}

func (s RunClaudeCodeSpec) normalizeThinkingLevel() (string, error) {
	if s.Credentials.Source == runner.CredentialsSourceSubscription {
		return runner.NormalizeClaudeThinkingLevel(s.ThinkingLevel)
	}
	return runner.NormalizeThinkingLevel(s.ThinkingLevel)
}

func validateClaudeCredentials(credentials runner.AgentCredentials) error {
	// The task owner's connection is checked when the task runs.
	if credentials.Source == runner.CredentialsSourceSubscription {
		return nil
	}
	return runner.ValidateAgentCredentials(credentials, true)
}

// buildClaudeCodeTask builds broker commands plus task files.
// Static helpers ship via `files` (materialized under SUPERPLANE_TASK_DIR).
// Node and per-step workingDirectory cds from the task launch directory so
// each broker command starts in the configured workspace.
func buildClaudeCodeTask(spec RunClaudeCodeSpec, usage string, setups []runner.IntegrationSetup, dispatched []runner.AgentStep, attachments []runner.TaskAttachment, inspectImages bool) ClaudeCodeTask {
	model := strings.TrimSpace(spec.Model)
	thinking := strings.TrimSpace(spec.ThinkingLevel)
	workdir := strings.TrimSpace(spec.WorkingDirectory)

	files := []runner.TaskFile{
		runner.RunnerCredentialFile(),
		runner.LLMUsageTaskFile(),
		runner.TurnTelemetryTaskFile(),
		runner.ActivityStreamTaskFile(),
		runner.TaskChatFinalReplyTaskFile(),
		{Path: "run.js", Content: runScript, Mode: "0644"},
		{Path: "prepare.sh", Content: claudePrepareScript(workdir), Mode: "0644"},
	}

	setupCommands, setupFiles := runner.BuildIntegrationSetupCommands(setups)
	files = append(files, setupFiles...)

	attachments = runner.ResolveTaskAttachments(runner.AgentTaskInput{
		Steps:           spec.Steps,
		DispatchedSteps: dispatched,
		Attachments:     attachments,
	})
	attachmentFiles, attachmentCommands := runner.AttachmentSetup(attachments)
	files = append(files, attachmentFiles...)

	stepCommands := make([]runner.TaskCommand, 0, len(spec.Steps))
	for i, step := range spec.Steps {
		file, command := buildClaudeCodeStep(i+1, step, runner.AgentStepForDispatch(spec.Steps, dispatched, i), usage, model, thinking, workdir, attachments, inspectImages)
		files = append(files, file)
		stepCommands = append(stepCommands, command)
	}

	prepareCommand := runner.TaskCommand{
		Name:    "Prepare Claude Code",
		Command: runner.WithTaskBinOnPath(`source "$SUPERPLANE_TASK_DIR/prepare.sh"`),
		Kind:    runner.LiveLogKindSetup,
	}
	commands := append([]runner.TaskCommand{prepareCommand}, setupCommands...)
	commands = append(commands, attachmentCommands...)
	return ClaudeCodeTask{
		Commands: append(commands, stepCommands...),
		Files:    runner.AppendJavaScriptSDK(spec.Steps, files),
	}
}

func BuildBrokerTask(spec RunClaudeCodeSpec, usage string, setups []runner.IntegrationSetup) ClaudeCodeTask {
	return buildClaudeCodeTask(spec, usage, setups, nil, nil, false)
}

// BuildDispatchedBrokerTask accepts a non-nil attachment list from dispatch, even when empty.
func BuildDispatchedBrokerTask(spec RunClaudeCodeSpec, usage string, setups []runner.IntegrationSetup, dispatched []runner.AgentStep, attachments []runner.TaskAttachment, inspectImages bool) ClaudeCodeTask {
	return buildClaudeCodeTask(spec, usage, setups, dispatched, attachments, inspectImages)
}

func ApplyPlanningFollowUp(task ClaudeCodeTask, environment []runner.TaskEnvironmentVariable, spec RunClaudeCodeSpec) ClaudeCodeTask {
	return applyPlanningFollowUp(task, environment, spec)
}

// applyPlanningFollowUp keeps the machine on after canvas steps when this run
// is a planning session. The follow-up loop waits up to five minutes for the
// next user message, then exits so the run finishes and the session closes.
// Line apps never attach a planning token, so they keep the default step list
// and finish.
func applyPlanningFollowUp(task ClaudeCodeTask, environment []runner.TaskEnvironmentVariable, spec RunClaudeCodeSpec) ClaudeCodeTask {
	if !runner.HasConversationWait(environment) {
		return task
	}
	task.Files = runner.AppendAttachmentSetupFiles(runner.AppendAttachmentLimitFile(append(task.Files, runner.FollowUpLoopFile())))
	task.Commands = append(task.Commands, planningFollowUpCommand(spec))
	return task
}

func planningFollowUpCommand(spec RunClaudeCodeSpec) runner.TaskCommand {
	workdir := planningFollowUpWorkingDirectory(spec)
	model := strings.TrimSpace(spec.Model)
	thinking := strings.TrimSpace(spec.ThinkingLevel)
	return runner.TaskCommand{
		Name: "Wait for the next message",
		Command: runner.WrapAgentStepCommand(
			runner.WrapPromptCommandInWorkingDirectory(
				workdir,
				runner.FollowUpLoopCommand(model, thinking),
			),
		),
		Kind:    runner.LiveLogKindPrompt,
		Preview: "Wait for the next user message",
	}
}

func planningFollowUpWorkingDirectory(spec RunClaudeCodeSpec) string {
	for i := len(spec.Steps) - 1; i >= 0; i-- {
		if runner.NormalizeAgentStepType(spec.Steps[i].Type) == runner.AgentStepPrompt {
			return runner.EffectiveWorkingDirectory(spec.WorkingDirectory, spec.Steps[i].WorkingDirectory)
		}
	}
	return strings.TrimSpace(spec.WorkingDirectory)
}

func claudeStepsNeedAPIKey(steps []ClaudeCodeStep) bool {
	for _, step := range steps {
		if runner.NormalizeAgentStepType(step.Type) == runner.AgentStepPrompt {
			return true
		}
	}
	return false
}

func buildClaudeCodeStep(stepNumber int, original, dispatched ClaudeCodeStep, usage, model, thinking, nodeWorkingDirectory string, attachments []runner.TaskAttachment, inspectImages bool) (runner.TaskFile, runner.TaskCommand) {
	stepSlug := runner.AgentStepSlug(stepNumber, original.Name)
	workingDirectory := runner.EffectiveWorkingDirectory(nodeWorkingDirectory, original.WorkingDirectory)
	switch runner.NormalizeAgentStepType(original.Type) {
	case runner.AgentStepJavaScript:
		return runner.BuildJavaScriptStep(stepNumber, original, dispatched, nodeWorkingDirectory)
	case runner.AgentStepBash:
		command := ""
		if original.Command != nil {
			command = *original.Command
		}
		dispatchedCommand := command
		if dispatched.Command != nil {
			dispatchedCommand = *dispatched.Command
		}
		scriptName := stepSlug + ".sh"
		return runner.TaskFile{
			Path:    "steps/" + scriptName,
			Content: dispatchedCommand,
			Mode:    "0644",
		}, claudeBashStepTaskCommand(original.Name, scriptName, command, workingDirectory)
	default:
		prompt := ""
		if original.Prompt != nil {
			prompt = *original.Prompt
		}
		dispatchedPrompt := prompt
		if dispatched.Prompt != nil {
			dispatchedPrompt = *dispatched.Prompt
		}
		promptName := stepSlug + ".txt"
		return runner.TaskFile{
			Path:    "prompts/" + promptName,
			Content: runner.FormatAgentPrompt(dispatchedPrompt, usage, attachments, inspectImages),
			Mode:    "0644",
		}, claudePromptStepTaskCommand(original.Name, promptName, prompt, model, thinking, workingDirectory)
	}
}

func claudePrepareScript(workdir string) string {
	var prepare strings.Builder
	prepare.WriteString("set -euo pipefail\n")
	prepare.WriteString(": \"${SUPERPLANE_TASK_DIR:?SUPERPLANE_TASK_DIR is required}\"\n")
	prepare.WriteString("if ! command -v claude >/dev/null 2>&1; then\n")
	prepare.WriteString("  echo \"claude CLI not found on PATH; install Claude Code on the runner\" >&2\n")
	prepare.WriteString("  return 127\n")
	prepare.WriteString("fi\n")
	prepare.WriteString("if ! command -v node >/dev/null 2>&1; then\n")
	prepare.WriteString("  echo \"node not found on PATH; required to format Claude Code live logs\" >&2\n")
	prepare.WriteString("  return 127\n")
	prepare.WriteString("fi\n")
	prepare.WriteString("printf '0\\n' >\"$SUPERPLANE_TASK_DIR/prompt_count\"\n")
	prepare.WriteString("pwd -P >\"$SUPERPLANE_TASK_DIR/task_cwd\"\n")
	if workdir != "" {
		fmt.Fprintf(&prepare, "cd %s\n", runner.ShellSingleQuote(workdir))
	}
	prepare.WriteString("echo \"Claude Code ready\"\n")
	prepare.WriteString("echo \"claude=$(claude --version 2>/dev/null | head -n1)\"\n")
	prepare.WriteString("echo \"node=$(node --version 2>/dev/null)\"\n")
	prepare.WriteString("echo \"cwd=$(pwd -P)\"\n")
	return prepare.String()
}

func claudeBashStepTaskCommand(stepName, scriptName, command, workingDirectory string) runner.TaskCommand {
	return runner.TaskCommand{
		Name:    runner.AgentStepLabel(stepName, scriptName),
		Command: runner.WrapAgentStepCommand(runner.WrapCommandInWorkingDirectory(workingDirectory, fmt.Sprintf(`source "$SUPERPLANE_TASK_DIR/steps/%s"`, scriptName))),
		Kind:    runner.LiveLogKindBash,
		Preview: runner.LiveLogText(command),
	}
}

func claudePromptStepTaskCommand(stepName, promptName, prompt, model, thinking, workingDirectory string) runner.TaskCommand {
	return runner.TaskCommand{
		Name: runner.AgentStepLabel(stepName, promptName),
		Command: runner.WrapAgentStepCommand(
			runner.WrapPromptCommandInWorkingDirectory(
				workingDirectory,
				runner.PromptNodeCommand(promptName, model, thinking),
			),
		),
		Kind:    runner.LiveLogKindPrompt,
		Preview: runner.LiveLogText(prompt),
	}
}
