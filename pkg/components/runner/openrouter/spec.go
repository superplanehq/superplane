package openrouter

import (
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/bedrock"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
)

const opencodeMissingMessage = "opencode CLI not found on PATH; install OpenCode on the runner"

type RunOpenRouterSpec struct {
	LLMProvider             string                        `mapstructure:"llmProvider"`
	EnableReviewer          bool                          `mapstructure:"enableReviewer"`
	MachineType             string                        `mapstructure:"machineType"`
	Steps                   []runner.AgentStep            `mapstructure:"steps"`
	Credentials             runner.AgentCredentials       `mapstructure:"credentials"`
	Model                   string                        `mapstructure:"model"`
	ThinkingLevel           string                        `mapstructure:"thinkingLevel"`
	WorkingDirectory        string                        `mapstructure:"workingDirectory"`
	EnvironmentFrom         []runner.EnvironmentFromEntry `mapstructure:"environmentFrom"`
	Environment             []runner.EnvironmentVariable  `mapstructure:"environment"`
	ExecutionTimeoutSeconds int                           `mapstructure:"executionTimeoutSeconds"`
	IncludeVisualEvidence   bool                          `mapstructure:"includeVisualEvidence"`
	// MaxTurns is kept so old node JSON still decodes. OpenCode does not
	// take a turn cap; the wrapper ignores this value.
	MaxTurns int `mapstructure:"maxTurns"`
}

func decodeRunOpenRouterSpec(raw any) (RunOpenRouterSpec, error) {
	var spec RunOpenRouterSpec
	dec, err := runner.NewSpecDecoder(&spec)
	if err != nil {
		return RunOpenRouterSpec{}, fmt.Errorf("runnerOpenRouter spec decoder: %w", err)
	}
	if err := dec.Decode(raw); err != nil {
		return RunOpenRouterSpec{}, fmt.Errorf("decode runnerOpenRouter configuration: %w", err)
	}
	if spec.ExecutionTimeoutSeconds <= 0 {
		spec.ExecutionTimeoutSeconds = runner.DefaultExecutionTimeoutSeconds
	}
	if thinking, err := runner.NormalizeThinkingLevel(spec.ThinkingLevel); err == nil {
		spec.ThinkingLevel = thinking
	}
	return spec, nil
}

func validateRunOpenRouterSpec(spec RunOpenRouterSpec) error {
	if spec.LLMProvider == models.UsageProviderBedrock {
		if spec.EnableReviewer {
			return fmt.Errorf("the optional reviewer is unavailable with Amazon Bedrock")
		}
		if spec.Credentials.Source != runner.CredentialsSourceIntegration {
			return fmt.Errorf("Amazon Bedrock requires a workspace connection")
		}
	}
	if strings.TrimSpace(spec.MachineType) == "" {
		return fmt.Errorf("machine type is required")
	}
	if err := runner.ValidateAgentSteps(spec.Steps); err != nil {
		return err
	}
	if err := runner.RejectHostedCredentials(spec.Credentials); err != nil {
		return err
	}
	if err := runner.ValidateAgentCredentials(spec.Credentials, true); err != nil {
		return err
	}
	if err := runner.ValidateEnvironmentFrom(spec.EnvironmentFrom); err != nil {
		return err
	}
	if err := runner.ValidateEnvironment(spec.Environment); err != nil {
		return err
	}
	for _, name := range []string{envOpenRouterAPIKey, bedrock.KeyEnv, bedrock.RegionEnv} {
		if err := runner.ValidateReservedEnvironmentName(spec.Environment, name); err != nil {
			return err
		}
	}
	if strings.TrimSpace(spec.Model) == "" {
		return fmt.Errorf("model is required")
	}
	if spec.ExecutionTimeoutSeconds != 0 {
		if spec.ExecutionTimeoutSeconds < 1 || spec.ExecutionTimeoutSeconds > runner.MaxExecutionTimeoutSecondsRequest {
			return fmt.Errorf("execution timeout must be between 1 and %d seconds, or 0 to use the default (%d seconds)", runner.MaxExecutionTimeoutSecondsRequest, runner.DefaultExecutionTimeoutSeconds)
		}
	}
	_, err := runner.NormalizeThinkingLevel(spec.ThinkingLevel)
	return err
}

// OpenRouterTask is the ordered runner commands and task files for a run.
type OpenRouterTask struct {
	Commands []runner.TaskCommand
	Files    []runner.TaskFile
}

func buildOpenRouterTask(spec RunOpenRouterSpec, usage string, setups []runner.IntegrationSetup, dispatched []runner.AgentStep, attachments []runner.TaskAttachment, inspectImages bool) OpenRouterTask {
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
		PrepareName:      "Prepare OpenRouter agent",
		PrepareScript:    runner.NodePrepareScript("opencode", opencodeMissingMessage, spec.WorkingDirectory),
		RunScriptName:    "run.js",
		RunScript:        runScript,
		WorkingDirectory: spec.WorkingDirectory,
		Steps:            spec.Steps,
		DispatchedSteps:  dispatched,
		Attachments:      attachments,
		InspectImages:    inspectImages,
		SeparateCheckout: spec.LLMProvider == models.UsageProviderBedrock,
		Usage:            usage,
		Setups:           setups,
		Model:            strings.TrimSpace(spec.Model),
		PromptCommand: func(promptName, model string) string {
			return runner.PromptNodeCommand(promptName, model, spec.ThinkingLevel)
		},
	})
	return OpenRouterTask{Commands: commands, Files: files}
}

func BuildBrokerTask(spec RunOpenRouterSpec, usage string, setups []runner.IntegrationSetup) OpenRouterTask {
	return buildOpenRouterTask(spec, usage, setups, nil, nil, false)
}

// BuildDispatchedBrokerTask accepts a non-nil attachment list from dispatch, even when empty.
func BuildDispatchedBrokerTask(spec RunOpenRouterSpec, usage string, setups []runner.IntegrationSetup, dispatched []runner.AgentStep, attachments []runner.TaskAttachment, inspectImages bool) OpenRouterTask {
	return buildOpenRouterTask(spec, usage, setups, dispatched, attachments, inspectImages)
}

func ApplyPlanningFollowUp(task OpenRouterTask, environment []runner.TaskEnvironmentVariable, spec RunOpenRouterSpec) OpenRouterTask {
	return applyPlanningFollowUp(task, environment, spec)
}

func attachPlanningSessionFiles(task OpenRouterTask, environment []runner.TaskEnvironmentVariable) OpenRouterTask {
	if !runner.HasPlanningSessionToken(environment) {
		return task
	}
	task.Files = runner.AppendPlanningSessionMCPFiles(task.Files)
	return task
}

// applyPlanningFollowUp keeps the machine on after canvas steps when this run
// is a planning session. The follow-up loop waits up to five minutes for the
// next user message, then exits so the run finishes and the session closes.
// Line apps never attach a planning token, so they keep the default step list
// and finish.
func applyPlanningFollowUp(task OpenRouterTask, environment []runner.TaskEnvironmentVariable, spec RunOpenRouterSpec) OpenRouterTask {
	if !runner.HasPlanningSessionToken(environment) {
		return task
	}
	task.Files = runner.AppendAttachmentSetupFiles(runner.AppendAttachmentLimitFile(append(task.Files, runner.FollowUpLoopFile())))
	task.Commands = append(task.Commands, planningFollowUpCommand(spec))
	return task
}

func planningFollowUpCommand(spec RunOpenRouterSpec) runner.TaskCommand {
	workdir := planningFollowUpWorkingDirectory(spec)
	model := strings.TrimSpace(spec.Model)
	return runner.TaskCommand{
		Name: "Wait for the next message",
		Command: runner.WrapAgentStepCommand(
			runner.WrapPromptCommandInWorkingDirectory(
				workdir,
				runner.FollowUpLoopCommand(model, spec.ThinkingLevel),
			),
		),
		Kind:    runner.LiveLogKindPrompt,
		Preview: "Wait for the next user message",
	}
}

func planningFollowUpWorkingDirectory(spec RunOpenRouterSpec) string {
	for i := len(spec.Steps) - 1; i >= 0; i-- {
		if runner.NormalizeAgentStepType(spec.Steps[i].Type) == runner.AgentStepPrompt {
			return runner.EffectiveWorkingDirectory(spec.WorkingDirectory, spec.Steps[i].WorkingDirectory)
		}
	}
	return strings.TrimSpace(spec.WorkingDirectory)
}
