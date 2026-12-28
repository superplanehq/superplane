package codex_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/codex"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/datatypes"
)

func TestCodexFiniteSubscriptionPlanningRequiresOptIn(t *testing.T) {
	t.Setenv("SUPERPLANE_CODEX_SUBSCRIPTION_PLANNING", "no")
	t.Setenv("JWT_SECRET", "test-secret")
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: models.FactoryAppBacklogTriggerID, Type: models.NodeTypeTrigger, Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 4))},
		{NodeID: "agent", Type: models.NodeTypeComponent},
	}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	order, err := factory.CreateWorkOrder(db, "Plan a change", "", &r.User, nil, nil)
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, factory.AttachPlanningRun(db, models.AttachAnalysisSessionParams{CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: order.ID}))
	event := support.EmitCanvasEventForNode(t, canvas.ID, "agent", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "agent", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Update("run_id", run.ID).Error)
	tasks := &contexts.RunnerTaskContext{}
	ctx := core.ExecutionContext{
		ID: execution.ID, NodeID: "agent", BaseURL: "https://superplane.example.com",
		RunID: run.ID, OrganizationID: r.Organization.ID.String(), WorkflowID: canvas.ID.String(),
		Configuration: map[string]any{
			"machineType": "e1-large-amd64", "model": "gpt-5.4",
			"credentials": map[string]any{"source": runner.CredentialsSourceSubscription},
			"steps":       []any{map[string]any{"name": "Plan", "type": runner.AgentStepPrompt, "prompt": "Plan this task"}},
		},
		RunnerTasks:       tasks,
		ExecutionState:    &contexts.ExecutionStateContext{KVs: map[string]string{}},
		Requests:          &contexts.RequestContext{},
		CodexSubscription: planningSubscriptionLease{factoryID: factory.ID},
	}
	err = (&codex.RunCodex{}).Execute(ctx)
	require.ErrorContains(t, err, "ChatGPT subscriptions cannot publish plans safely")
	require.Empty(t, tasks.Payload)

	t.Setenv("SUPERPLANE_CODEX_SUBSCRIPTION_PLANNING", "yes")
	require.NoError(t, (&codex.RunCodex{}).Execute(ctx))
	var task api.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &task))
	require.True(t, task.IsolateRefinementEnv)
	var scope runner.RunnerScope
	require.NoError(t, json.Unmarshal(task.Authorization, &scope))
	require.Equal(t, runner.RunnerFlowTask, scope.Flow)
	require.Equal(t, order.ID, scope.WorkOrderID)
	require.True(t, scope.HasScope(runner.ScopeArtifactsWrite))
	require.True(t, scope.HasScope(runner.ScopeChecksWrite))
	require.False(t, scope.HasScope(runner.ScopePullRequestsWrite))
	var token string
	for _, variable := range task.Environment {
		if variable.Name == runner.EnvCodexSubscriptionToken {
			token = variable.Value
		}
	}
	lease, err := runner.ParseCodexSubscriptionToken(jwt.NewSigner("test-secret"), token)
	require.NoError(t, err)
	require.True(t, lease.Refinement)
	require.Equal(t, task.ID, lease.TaskID.String())

	labels := func(environment []runner.TaskEnvironmentVariable) bool {
		t.Helper()
		for _, variable := range runner.AttachScopedRunnerEnv(db, ctx, environment, 60, nil) {
			if variable.Name == runner.EnvSuperplaneRunnerAuthorization {
				var issued runner.RunnerScope
				require.NoError(t, json.Unmarshal([]byte(variable.Value), &issued))
				require.False(t, issued.HasScope(runner.ScopePullRequestsWrite))
				return issued.HasScope(runner.ScopeTaskLabelsWrite)
			}
		}
		require.Fail(t, "runner authorization is missing")
		return false
	}
	require.False(t, labels(nil))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryTaskLabels))
	require.True(t, labels(nil))
	require.False(t, labels(task.Environment))
}

func TestCodexSubscriptionAssistantUsesIsolatedCredentialsAndKeepsChat(t *testing.T) {
	t.Setenv("SUPERPLANE_CODEX_SUBSCRIPTION_PLANNING", "no")
	t.Setenv("JWT_SECRET", "test-secret")
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "assistant", Type: models.NodeTypeComponent}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	order, err := factory.CreateWorkOrder(db, "Discuss the task", "", &r.User, nil, nil)
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "assistant", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"canvas_run_id": run.ID, "canvas_id": canvas.ID, "state": models.TaskChatStateRunning,
	}).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "assistant", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "assistant", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Update("run_id", run.ID).Error)
	tasks := &contexts.RunnerTaskContext{}
	require.NoError(t, (&codex.RunCodex{}).Execute(core.ExecutionContext{
		ID: execution.ID, NodeID: "assistant", BaseURL: "https://superplane.example.com",
		RunID: run.ID, OrganizationID: r.Organization.ID.String(), WorkflowID: canvas.ID.String(),
		Configuration: map[string]any{
			"machineType": "e1-large-amd64", "model": "gpt-5.4",
			"credentials": map[string]any{"source": runner.CredentialsSourceSubscription},
			"steps":       []any{map[string]any{"name": "Assist", "type": runner.AgentStepPrompt, "prompt": "Discuss the task"}},
		},
		RunnerTasks: tasks, ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
		Requests: &contexts.RequestContext{}, CodexSubscription: planningSubscriptionLease{factoryID: factory.ID},
	}))
	var task api.TaskPayload
	require.NoError(t, json.Unmarshal(tasks.Payload, &task))
	require.True(t, task.IsolateRefinementEnv)
	require.True(t, runner.HasConversationWait(task.Environment))
	var scope runner.RunnerScope
	require.NoError(t, json.Unmarshal(task.Authorization, &scope))
	require.Equal(t, runner.RunnerFlowAssistant, scope.Flow)
	require.True(t, scope.HasScope(runner.ScopeChatAsk))
	require.True(t, scope.HasScope(runner.ScopeChatAct))
	require.True(t, scope.HasScope(runner.ScopeChatPost))
}

type planningSubscriptionLease struct{ factoryID uuid.UUID }

func (lease planningSubscriptionLease) Reserve(uuid.UUID, string) (core.CodexSubscriptionLease, error) {
	return core.CodexSubscriptionLease{FactoryID: lease.factoryID, ConnectionID: uuid.New(), Generation: 1}, nil
}
