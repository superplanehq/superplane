package runner

import (
	"encoding/json"
	"strings"

	"github.com/superplanehq/superplane/pkg/models"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	runnermodels "github.com/superplanehq/superplane/pkg/runners/models"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

type TaskCommand = runnermodels.CommandSpec
type TaskEnvironmentVariable = runnerapi.EnvironmentVariable
type TaskFile = runnerapi.TaskFile
type ReviewerRoute = protocol.ReviewerRoute

func ReviewerFor(configuration any, route ReviewerRoute) *ReviewerRoute {
	if !ReviewerEnabled(configuration) {
		return nil
	}
	// OpenRouter and custom integrations share a harness. Do not infer the
	// provider from environment variables that a script can also supply.
	if route.Harness == "openrouter" && route.Source == CredentialsSourceIntegration && configurationString(configuration, "llmProvider") == models.UsageProviderCustom {
		route.Provider = models.UsageProviderCustom
	}
	route.Model = strings.TrimSpace(route.Model)
	return &route
}

// TaskCommandsFromLines builds command directives with live log labels.
func TaskCommandsFromLines(lines []string) []TaskCommand {
	out := make([]TaskCommand, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, TaskCommand{
			Command: line,
			Kind:    LiveLogKindBash,
			Preview: LiveLogText(line),
		})
	}
	return out
}

const (
	RunModeJavaScript = "javascript_script"
	RunModePython     = "python_script"
	RunModeBash       = "bash_script"
)

// CreateTaskParams describes an integrated runner task.
type CreateTaskParams struct {
	Reviewer             *ReviewerRoute
	CursorSubscription   bool
	ClaudeSubscription   bool
	IsolateRefinementEnv bool
	// TaskID identifies a subscription reservation created before the task.
	TaskID                  string
	MachineType             string
	RunMode                 string
	Script                  string
	MessageChain            json.RawMessage
	Commands                []TaskCommand
	SetupCommands           []string
	WebhookPayloadSizeLimit int
	Environment             []TaskEnvironmentVariable
	Files                   []TaskFile
	ExecutionMode           string
	DockerImage             string
	TimeoutSeconds          int // 0 = DefaultExecutionTimeoutSeconds
}
