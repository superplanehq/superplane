package runner

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/core"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestCreateTaskStoresAuthorizationWithoutBearerCredentials(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	scope := taskRunnerScope()
	encoded, err := json.Marshal(scope)
	require.NoError(t, err)
	id, err := CreateTask(tasks, CreateTaskParams{MachineType: "e1-large-amd64", Environment: []TaskEnvironmentVariable{
		{Name: EnvSuperplaneRunnerAuthorization, Value: string(encoded)},
		{Name: EnvSuperplaneRunnerToken, Value: "old-runner-token"},
		{Name: EnvSuperplaneRunToken, Value: "old-planning-token"},
		{Name: EnvSuperplaneArtifactToken, Value: "old-artifact-token"},
	}})
	require.NoError(t, err)
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	require.Equal(t, []runnerapi.EnvironmentVariable{{Name: "SUPERPLANE_RESULT_SIZE_LIMIT", Value: "523264"}}, payload.Environment)
	var saved RunnerScope
	require.NoError(t, json.Unmarshal(payload.Authorization, &saved))
	scope.RunnerTaskID = uuid.MustParse(id)
	require.Equal(t, scope, saved)
}

func TestCursorTaskRetainsIssuedTools(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	scope := taskRunnerScope()
	scope.Scopes = append(scope.Scopes, ScopePullRequestsRead, ScopePullRequestsWrite, ScopeEvidenceWrite)
	encoded, err := json.Marshal(scope)
	require.NoError(t, err)
	_, err = CreateTask(tasks, CreateTaskParams{
		MachineType: "e1-large-amd64", CursorSubscription: true,
		Environment: []TaskEnvironmentVariable{{Name: EnvSuperplaneRunnerAuthorization, Value: string(encoded)}},
	})
	require.NoError(t, err)
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	var saved RunnerScope
	require.NoError(t, json.Unmarshal(payload.Authorization, &saved))
	tools := AllowedRunnerTools(saved.Flow, saved.Scopes)
	require.Contains(t, tools, "open_pull_request")
	require.Contains(t, tools, "list_pull_requests")
	require.Contains(t, tools, "add_artifact")
	require.Contains(t, tools, "report_visual_evidence_unavailable")
	require.NotContains(t, tools, "merge_pull_request")
}

func TestPlanningPromptFollowsIssuedLabelGrant(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		grant, cursor, wantLabels bool
	}{
		{name: "disabled"},
		{name: "enabled", grant: true, wantLabels: true},
		{name: "restricted subscription", grant: true, cursor: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tasks := &contexts.RunnerTaskContext{}
			scope := taskRunnerScope()
			scope.Flow = RunnerFlowPlanning
			scope.WorkOrderID = uuid.Nil
			scope.PlanningSessionID = uuid.New()
			scope.Scopes = ScopesForFlow(scope.Flow)
			if tc.grant {
				scope.Scopes = append(scope.Scopes, ScopeTaskLabelsWrite)
			}
			encoded, err := json.Marshal(scope)
			require.NoError(t, err)
			_, err = CreateTask(tasks, CreateTaskParams{
				MachineType: "e1-large-amd64", CursorSubscription: tc.cursor,
				Environment: []TaskEnvironmentVariable{{Name: EnvSuperplaneRunnerAuthorization, Value: string(encoded)}},
				Files:       []TaskFile{PlanningSessionProtocolMarkdownFile()},
			})
			require.NoError(t, err)
			var payload runnerapi.TaskPayload
			require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
			require.Len(t, payload.Files, 1)
			if tc.wantLabels {
				require.Contains(t, payload.Files[0].Content, "update_task_labels")
			} else {
				require.NotContains(t, payload.Files[0].Content, "update_task_labels")
			}
		})
	}
}

func TestCreateTaskBuildsRunnerPayload(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}

	id, err := CreateTask(tasks, CreateTaskParams{
		MachineType:   "e1-large-amd64",
		RunMode:       RunModeBash,
		Script:        "echo hello",
		ExecutionMode: ExecutionModeHost,
		Environment: []TaskEnvironmentVariable{
			{Name: "EXAMPLE", Value: "value"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tasks.CreatedID != id || tasks.FleetID != "e1-large-amd64" {
		t.Fatalf(
			"created id/fleet = %q/%q",
			tasks.CreatedID,
			tasks.FleetID,
		)
	}
	var payload runnerapi.TaskPayload
	if err := json.Unmarshal(tasks.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID != id || payload.Script != "echo hello" ||
		payload.ExecutionMode != ExecutionModeHost {
		t.Fatalf("payload = %#v", payload)
	}
	if payload.LogUploadPolicy != nil {
		t.Fatalf("component payload must not select a log upload policy: %#v", payload.LogUploadPolicy)
	}
}

func TestMissingExecutionBackendDefaultsToLegacy(t *testing.T) {
	if backend := TaskBackendFromExecutionMetadata(nil); backend !=
		core.RunnerTaskBackendLegacy {
		t.Fatalf("metadata backend = %q", backend)
	}
}

func TestCreateTaskRequiresRunnerContext(t *testing.T) {
	if _, err := CreateTask(nil, CreateTaskParams{}); err == nil {
		t.Fatal("must not fall back to the legacy broker")
	}
}

func TestCreateTaskUsesReservedTaskID(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	reservedID := uuid.NewString()
	id, err := CreateTask(tasks, CreateTaskParams{TaskID: reservedID, MachineType: "e1-large-amd64"})
	if err != nil {
		t.Fatal(err)
	}
	if id != reservedID || tasks.CreatedID != reservedID {
		t.Fatalf("task ID = %q, created ID = %q, want reserved ID %q", id, tasks.CreatedID, reservedID)
	}
	var payload runnerapi.TaskPayload
	if err := json.Unmarshal(tasks.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID != reservedID {
		t.Fatalf("payload ID = %q, want %q", payload.ID, reservedID)
	}
}

func TestCreateTaskRejectsInvalidReservedTaskID(t *testing.T) {
	tasks := &contexts.RunnerTaskContext{}
	if _, err := CreateTask(tasks, CreateTaskParams{TaskID: "invalid", MachineType: "e1-large-amd64"}); err == nil {
		t.Fatal("must reject invalid reserved task ID")
	}
	if tasks.CreatedID != "" {
		t.Fatal("must not create task with invalid reserved ID")
	}
}

func TestCreateTaskPropagatesWorkerPayloadLimit(t *testing.T) {
	t.Setenv("SUPERPLANE_MAX_PAYLOAD_SIZE", "65536")
	tasks := &contexts.RunnerTaskContext{}
	_, err := CreateTask(tasks, CreateTaskParams{MachineType: "e1-large-amd64", Script: "echo hello"})
	require.NoError(t, err)
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	require.Equal(t, 65536, payload.WebhookPayloadSizeLimit)
	require.Contains(t, payload.Environment, runnerapi.EnvironmentVariable{Name: "SUPERPLANE_RESULT_SIZE_LIMIT", Value: "64512"})
}

func TestCreateTaskLeavesSpaceForSmallResults(t *testing.T) {
	t.Setenv("SUPERPLANE_MAX_PAYLOAD_SIZE", "1024")
	tasks := &contexts.RunnerTaskContext{}
	_, err := CreateTask(tasks, CreateTaskParams{MachineType: "e1-large-amd64", Script: "echo hello"})
	require.NoError(t, err)
	var payload runnerapi.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &payload))
	require.Contains(t, payload.Environment, runnerapi.EnvironmentVariable{Name: "SUPERPLANE_RESULT_SIZE_LIMIT", Value: "512"})
}
