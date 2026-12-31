package runner

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	runnermodels "github.com/superplanehq/superplane/pkg/runners/models"
)

func CreateTask(tasks core.RunnerTaskContext, params CreateTaskParams) (string, error) {
	if tasks == nil {
		return "", fmt.Errorf("runner task context is unavailable")
	}
	fleetID, err := requireMachineType(params.MachineType)
	if err != nil {
		return "", err
	}
	id := uuid.New()
	if rawID := strings.TrimSpace(params.TaskID); rawID != "" {
		id, err = uuid.Parse(rawID)
		if err != nil {
			return "", fmt.Errorf("invalid runner task ID: %w", err)
		}
	}
	timeout := params.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultExecutionTimeoutSeconds
	}
	mode := strings.ToLower(strings.TrimSpace(params.ExecutionMode))
	if mode == "" {
		mode = ExecutionModeHost
	}

	limit := params.WebhookPayloadSizeLimit
	if limit <= 0 {
		limit = config.MaxWebhookPayloadSize
	}
	limit = min(limit, config.MaxPayloadSize())
	environment := withoutEnvironmentName(params.Environment, "SUPERPLANE_RESULT_SIZE_LIMIT")
	environment = append(environment, runnerapi.EnvironmentVariable{
		Name: "SUPERPLANE_RESULT_SIZE_LIMIT", Value: strconv.Itoa(max(0, min(config.MaxWebhookPayloadSize, limit)-min(1024, limit/2))),
	})
	payload := runnerapi.TaskPayload{
		ID:                      id.String(),
		RunMode:                 strings.TrimSpace(params.RunMode),
		Script:                  strings.TrimSpace(params.Script),
		MessageChain:            params.MessageChain,
		Commands:                runnermodels.CommandList(params.Commands),
		SetupCommands:           params.SetupCommands,
		Environment:             environment,
		ClaudeSubscription:      params.ClaudeSubscription,
		CursorSubscription:      params.CursorSubscription,
		IsolateRefinementEnv:    params.IsolateRefinementEnv,
		Files:                   params.Files,
		ExecutionMode:           mode,
		DockerImage:             strings.TrimSpace(params.DockerImage),
		ExecutionTimeoutSeconds: &timeout,
		WebhookPayloadSizeLimit: limit,
	}
	if raw, ok := environmentValue(params.Environment, EnvSuperplaneRunnerAuthorization); ok {
		var scope RunnerScope
		if err := json.Unmarshal([]byte(raw), &scope); err != nil {
			return "", fmt.Errorf("invalid runner authorization: %w", err)
		}
		if err := scope.complete(); err != nil {
			return "", err
		}
		// Task and schedule runs use the same server-issued tools and published
		// integration bindings as the other subscription agents.
		if params.CursorSubscription && scope.Flow != RunnerFlowTask && scope.Flow != RunnerFlowSchedule {
			scope.IntegrationBindings = nil
			switch scope.Flow {
			case RunnerFlowMergeConfidence:
				scope.Scopes = []RunnerToolScope{ScopeMergeChecksWrite}
			case RunnerFlowPlanning:
				scope.Scopes = []RunnerToolScope{ScopeTasksRead, ScopeChecksRead, ScopeArtifactsRead, ScopePlanWrite}
			}
		}
		if scope.Flow == RunnerFlowPlanning && scope.HasScope(ScopeTaskLabelsWrite) {
			payload.Files = withPlanningLabelInstructions(payload.Files)
		}
		scope.RunnerTaskID = id
		payload.IsolateRefinementEnv = payload.IsolateRefinementEnv || scope.Flow == RunnerFlowPlanning
		payload.Authorization, err = json.Marshal(scope)
		if err != nil {
			return "", err
		}
		for _, name := range []string{EnvSuperplaneRunnerAuthorization, EnvSuperplaneRunnerToken, EnvSuperplaneRunToken, EnvSuperplaneArtifactToken, "SUPERPLANE_RUNNER_TOKEN_FILE"} {
			payload.Environment = withoutEnvironmentName(payload.Environment, name)
		}
	}
	if params.Reviewer != nil {
		if params.Reviewer.Model == "" {
			return "", fmt.Errorf("select a model for code review")
		}
		files, err := appendReviewScripts(payload.Files)
		if err != nil {
			return "", fmt.Errorf("load review scripts: %w", err)
		}
		payload.Files = files
		route, err := json.Marshal(params.Reviewer)
		if err != nil {
			return "", fmt.Errorf("marshal reviewer route: %w", err)
		}
		payload.Files = append(payload.Files, TaskFile{Path: "reviewer.json", Content: string(route), Mode: "0600"})
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal integrated runner task: %w", err)
	}
	if err := tasks.Create(id.String(), fleetID, encoded); err != nil {
		return "", fmt.Errorf("create integrated runner task: %w", err)
	}
	return id.String(), nil
}
