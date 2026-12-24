package codex_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/codex"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestCodexRejectsFiniteSubscriptionPlanningBeforeCreatingRunnerTask(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: models.FactoryAppBacklogTriggerID, Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	order, err := factory.CreateWorkOrder(db, "Plan a change", "", &r.User, nil, nil)
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, factory.AttachPlanningRun(db, models.AttachAnalysisSessionParams{CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: order.ID}))
	tasks := &contexts.RunnerTaskContext{}
	err = (&codex.RunCodex{}).Execute(core.ExecutionContext{
		RunID: run.ID, OrganizationID: r.Organization.ID.String(), WorkflowID: canvas.ID.String(),
		Configuration: map[string]any{
			"machineType": "e1-large-amd64", "model": "gpt-5.4",
			"credentials": map[string]any{"source": runner.CredentialsSourceSubscription},
			"steps":       []any{map[string]any{"name": "Plan", "type": runner.AgentStepPrompt, "prompt": "Plan this task"}},
		},
		RunnerTasks: tasks,
	})
	require.ErrorContains(t, err, "ChatGPT subscriptions cannot publish plans safely")
	require.Empty(t, tasks.Payload)
}
