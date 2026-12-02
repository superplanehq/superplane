package codex

import (
	"strings"

	"github.com/superplanehq/superplane/pkg/components/runner"
)

type RunCodexSpec = runner.AgentRunSpec

func decodeRunCodexSpec(raw any) (RunCodexSpec, error) {
	spec, err := runner.DecodeAgentRunSpec(raw)
	if err != nil {
		return RunCodexSpec{}, err
	}
	if thinking, err := runner.NormalizeCodexThinkingLevel(spec.ThinkingLevel); err == nil {
		spec.ThinkingLevel = thinking
	}
	return spec, nil
}

func validateRunCodexSpec(spec RunCodexSpec) error {
	if err := spec.Validate(envOpenAIAPIKey); err != nil {
		return err
	}
	if err := validateCodexCredentials(spec); err != nil {
		return err
	}
	_, err := runner.NormalizeCodexThinkingLevel(spec.ThinkingLevel)
	return err
}

func validateCodexCredentials(spec RunCodexSpec) error {
	if spec.Credentials.Source == runner.CredentialsSourceSubscription {
		return nil
	}
	if err := runner.RejectHostedCredentials(spec.Credentials); err != nil {
		return err
	}
	return runner.ValidateAgentCredentials(spec.Credentials, true)
}

// CodexTask is the ordered runner commands and task files for a run.
type CodexTask = runner.AgentTask

func buildCodexTask(spec RunCodexSpec, usage string, setups []runner.IntegrationSetup, dispatched []runner.AgentStep, attachments []runner.TaskAttachment, inspectImages bool) CodexTask {
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
		PrepareName:      "Prepare Codex",
		PrepareScript:    runner.NodePrepareScript("codex", "codex CLI not found on PATH; install Codex on the runner", spec.WorkingDirectory),
		RunScriptName:    "run.js",
		RunScript:        runScript,
		WorkingDirectory: spec.WorkingDirectory,
		Steps:            spec.Steps,
		DispatchedSteps:  dispatched,
		Attachments:      attachments,
		InspectImages:    inspectImages,
		Usage:            usage,
		Setups:           setups,
		Model:            strings.TrimSpace(spec.Model),
		PromptCommand: func(promptName, model string) string {
			return runner.PromptNodeCommand(promptName, model, spec.ThinkingLevel)
		},
	})
	if spec.Credentials.Source == runner.CredentialsSourceSubscription {
		files = append(files, runner.TaskFile{
			Path:    "codex_subscription.js",
			Content: subscriptionScript,
			Mode:    "0644",
		})
		commands = append([]runner.TaskCommand{commands[0], {
			Name:    "Restore ChatGPT sign-in",
			Command: `node "$SUPERPLANE_TASK_DIR/codex_subscription.js" restore`,
			Kind:    runner.LiveLogKindSetup,
		}}, commands[1:]...)
		commands = append(commands, runner.TaskCommand{
			Name:    "Save ChatGPT usage",
			Command: `node "$SUPERPLANE_TASK_DIR/codex_subscription.js" usage`,
			Kind:    runner.LiveLogKindSetup,
		})
	}
	return CodexTask{Commands: commands, Files: files}
}

func BuildBrokerTask(spec RunCodexSpec, usage string, setups []runner.IntegrationSetup) CodexTask {
	return buildCodexTask(spec, usage, setups, nil, nil, false)
}

func BuildDispatchedBrokerTask(spec RunCodexSpec, usage string, setups []runner.IntegrationSetup, dispatched []runner.AgentStep, attachments []runner.TaskAttachment, inspectImages bool) CodexTask {
	return buildCodexTask(spec, usage, setups, dispatched, attachments, inspectImages)
}

func ApplyPlanningFollowUp(task CodexTask, environment []runner.TaskEnvironmentVariable, spec RunCodexSpec) CodexTask {
	return applyPlanningFollowUp(task, environment, spec)
}

// applyPlanningFollowUp keeps the machine on after canvas steps when this run
// is a planning session. The follow-up loop waits up to five minutes for the
// next user message, then exits so the run finishes and the session closes.
// Line apps never attach a planning token, so they keep the default step list
// and finish.
func applyPlanningFollowUp(task CodexTask, environment []runner.TaskEnvironmentVariable, spec RunCodexSpec) CodexTask {
	if !runner.HasPlanningSessionToken(environment) {
		return task
	}
	return appendCodexPlanningFollowUp(task, spec)
}

func appendCodexPlanningFollowUp(task CodexTask, spec RunCodexSpec) CodexTask {
	if len(task.Commands) > 0 && task.Commands[len(task.Commands)-1].Name == "Save ChatGPT usage" {
		last := task.Commands[len(task.Commands)-1]
		task.Commands = task.Commands[:len(task.Commands)-1]
		task = task.AppendPlanningFollowUp(spec)
		task.Commands = append(task.Commands, last)
		return task
	}
	return task.AppendPlanningFollowUp(spec)
}
