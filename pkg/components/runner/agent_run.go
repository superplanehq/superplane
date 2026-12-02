package runner

import (
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

type AgentRunSpec struct {
	MachineType             string                 `mapstructure:"machineType"`
	Steps                   []AgentStep            `mapstructure:"steps"`
	Credentials             AgentCredentials       `mapstructure:"credentials"`
	Model                   string                 `mapstructure:"model"`
	ThinkingLevel           string                 `mapstructure:"thinkingLevel"`
	WorkingDirectory        string                 `mapstructure:"workingDirectory"`
	EnvironmentFrom         []EnvironmentFromEntry `mapstructure:"environmentFrom"`
	Environment             []EnvironmentVariable  `mapstructure:"environment"`
	ExecutionTimeoutSeconds int                    `mapstructure:"executionTimeoutSeconds"`
	IncludeVisualEvidence   bool                   `mapstructure:"includeVisualEvidence"`
}

func DecodeAgentRunSpec(raw any) (AgentRunSpec, error) {
	var spec AgentRunSpec
	dec, err := NewSpecDecoder(&spec)
	if err != nil {
		return AgentRunSpec{}, fmt.Errorf("agent runner spec decoder: %w", err)
	}
	if err := dec.Decode(raw); err != nil {
		return AgentRunSpec{}, fmt.Errorf("decode agent runner configuration: %w", err)
	}
	if spec.ExecutionTimeoutSeconds <= 0 {
		spec.ExecutionTimeoutSeconds = DefaultExecutionTimeoutSeconds
	}
	return spec, nil
}

func (spec AgentRunSpec) Validate(reservedEnv string) error {
	if strings.TrimSpace(spec.MachineType) == "" {
		return fmt.Errorf("machine type is required")
	}
	if err := ValidateAgentSteps(spec.Steps); err != nil {
		return err
	}
	if err := ValidateEnvironmentFrom(spec.EnvironmentFrom); err != nil {
		return err
	}
	if err := ValidateEnvironment(spec.Environment); err != nil {
		return err
	}
	if err := ValidateReservedEnvironmentName(spec.Environment, reservedEnv); err != nil {
		return err
	}
	if spec.ExecutionTimeoutSeconds != 0 {
		if spec.ExecutionTimeoutSeconds < 1 || spec.ExecutionTimeoutSeconds > MaxExecutionTimeoutSecondsRequest {
			return fmt.Errorf("execution timeout must be between 1 and %d seconds, or 0 to use the default (%d seconds)", MaxExecutionTimeoutSecondsRequest, DefaultExecutionTimeoutSeconds)
		}
	}
	return nil
}

type AgentTask struct {
	Commands []TaskCommand
	Files    []TaskFile
}

func (task AgentTask) AppendPlanningFollowUp(spec AgentRunSpec) AgentTask {
	task.Files = AppendAttachmentSetupFiles(AppendAttachmentLimitFile(append(task.Files, FollowUpLoopFile())))
	task.Commands = append(task.Commands, spec.planningFollowUpCommand())
	return task
}

func (spec AgentRunSpec) planningFollowUpCommand() TaskCommand {
	workdir := spec.planningFollowUpWorkingDirectory()
	model := strings.TrimSpace(spec.Model)
	return TaskCommand{
		Name: "Wait for the next message",
		Command: WrapAgentStepCommand(
			WrapPromptCommandInWorkingDirectory(
				workdir,
				FollowUpLoopCommand(model, spec.ThinkingLevel),
			),
		),
		Kind:    LiveLogKindPrompt,
		Preview: "Wait for the next user message",
	}
}

func (spec AgentRunSpec) planningFollowUpWorkingDirectory() string {
	for i := len(spec.Steps) - 1; i >= 0; i-- {
		if NormalizeAgentStepType(spec.Steps[i].Type) == AgentStepPrompt {
			return EffectiveWorkingDirectory(spec.WorkingDirectory, spec.Steps[i].WorkingDirectory)
		}
	}
	return strings.TrimSpace(spec.WorkingDirectory)
}

func (spec AgentRunSpec) AttachAgentCapabilities(ctx core.ExecutionContext, environment []TaskEnvironmentVariable) []TaskEnvironmentVariable {
	environment = AttachPlanningSessionEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	return AttachArtifactUploadEnv(ctx, environment, spec.ExecutionTimeoutSeconds, spec.IncludeVisualEvidence)
}

// DispatchAgentRun attaches task tools, applies the workspace checkout, and
// hands the ordered commands to the same runner lifecycle for both agents.
func DispatchAgentRun(ctx core.ExecutionContext, spec AgentRunSpec, taskID string, environment []TaskEnvironmentVariable, build func(MintedAgentDispatch, bool) AgentTask) error {
	dispatched, err := MintDispatchForRun(ctx, spec.ExecutionTimeoutSeconds, spec.Steps)
	if err != nil {
		return err
	}
	dispatched.Steps = AppendVisualEvidenceProtocol(dispatched.Steps, HasVisualEvidence(environment))
	dispatched.Steps = AppendPublishLinkProtocol(dispatched.Steps, HasPublishLinks(environment))
	dispatched.Steps = AppendFactoryImaginedLimitPrompt(ctx, dispatched.Steps)
	environment = AttachRunnerEnv(ctx, environment, spec.ExecutionTimeoutSeconds)
	planning := HasPlanningSessionToken(environment)
	task := build(dispatched, planning)
	if planning {
		task.Files = AppendPlanningSessionMCPFiles(task.Files)
	}
	task.Files = AppendTaskArtifactMCP(environment, task.Files)
	task.Files = AppendGlobalMCP(environment, task.Files)
	task.Files = AppendPlanningSessionContinuation(ctx, environment, task.Files)
	environment, task.Files = AttachWorkspaceAgentResources(ctx, environment, task.Files)
	task.Commands = ApplyFactoryCheckout(task.Files, task.Commands, spec.Steps, SkipRepositoryCheckout(ctx.Configuration))
	environment, task.Files = AttachFactoryCommitIdentity(ctx, environment, task.Files)
	id, err := CreateTask(ctx.RunnerTasks, CreateTaskParams{
		TaskID:         taskID,
		MachineType:    spec.MachineType,
		Commands:       task.Commands,
		Files:          task.Files,
		Environment:    environment,
		ExecutionMode:  ExecutionModeHost,
		TimeoutSeconds: spec.ExecutionTimeoutSeconds,
	})
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}
	return AfterRunnerTaskCreated(ctx, id)
}
