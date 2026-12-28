package runner_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestAssistantRunnerScopeRejectsAStoppedRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Explain the result", "", &r.User, nil, nil)
	require.NoError(t, err)
	const nodeID = "assistant"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID, Name: "Assistant", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	root := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, root)
	require.NoError(t, err)
	now := time.Now()
	execution := models.CanvasNodeExecution{
		ID: uuid.New(), WorkflowID: run.WorkflowID, NodeID: nodeID, RootEventID: root.ID,
		RunID: run.ID, EventID: root.ID, State: models.CanvasNodeExecutionStatePending,
		Configuration: datatypes.NewJSONType(map[string]any{}), CreatedAt: &now, UpdatedAt: &now,
	}
	require.NoError(t, db.Create(&execution).Error)
	require.NoError(t, execution.StartInTransaction(db))
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"canvas_id": canvas.ID, "canvas_run_id": run.ID, "state": models.TaskChatStateRunning,
	}).Error)

	scope := &runner.RunnerScope{
		OrganizationID: r.Organization.ID, FactoryID: factoryModel.ID, WorkOrderID: order.ID,
		CanvasID: canvas.ID, CanvasRunID: run.ID, NodeExecutionID: execution.ID,
		NodeID: nodeID, Flow: runner.RunnerFlowAssistant,
	}
	require.NoError(t, runner.ValidateRunnerScope(db, scope))

	require.NoError(t, db.Model(chat).Update("state", models.TaskChatStateIdle).Error)
	require.Error(t, runner.ValidateRunnerScope(db, scope))

	require.NoError(t, db.Model(chat).Update("state", models.TaskChatStateRunning).Error)
	require.NoError(t, db.Model(run).Update("state", models.CanvasRunStateFinished).Error)
	require.Error(t, runner.ValidateRunnerScope(db, scope))

	require.NoError(t, db.Model(run).Update("state", models.CanvasRunStateStarted).Error)
	require.NoError(t, db.Model(order).Updates(map[string]any{
		"state": models.FactoryWorkOrderStateClosed, "result": models.FactoryWorkOrderResultArchived,
	}).Error)
	require.Error(t, runner.ValidateRunnerScope(db, scope))
}
