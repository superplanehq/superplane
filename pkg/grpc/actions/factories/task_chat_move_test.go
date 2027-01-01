package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func columnAutomation(t *testing.T, r *support.ResourceRegistry, factory *models.Factory, column, mode string) *models.Canvas {
	t.Helper()
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{
			NodeID: "on-task", Type: models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "onWorkOrder"}}),
			Metadata: datatypes.NewJSONType(map[string]any{
				models.FactoryAppTemplateMetadataKey: map[string]any{
					"id": models.FactoryAppTemplateCustomAutomationID, "startMode": mode,
				},
			}),
		},
		{
			NodeID: "run", Type: models.NodeTypeComponent,
			Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}}),
		},
	}, []models.Edge{{SourceID: "on-task", TargetID: "run", Channel: "default"}})
	require.NoError(t, database.DB(t.Context()).Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": column}).Error)
	return canvas
}

func TestConfirmedMoveToDoneRunsColumnAutomationsAndListsOpenRuns(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := openTaskChatOrder(t, r, "Finish from the chat")
	implement, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	leave := columnAutomation(t, r, factory, models.CanvasColumnKeyImplement, "leave")
	done := columnAutomation(t, r, factory, models.CanvasColumnKeyDone, "automatic")
	manual := columnAutomation(t, r, factory, models.CanvasColumnKeyDone, "manual")
	open, err := models.CreateCanvasRunInTransaction(db, implement.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, order.RecordRefinementRun(db, open.ID))

	preview, err := previewTaskChatMove(db, factory, order, models.CanvasColumnKeyDone)
	require.NoError(t, err)
	require.NotNil(t, preview)
	assert.Contains(t, preview.SideEffects.CancelsRunIDs, open.ID.String())
	assert.Equal(t, []string{leave.ID.String()}, preview.SideEffects.LeaveAutomationIDs)
	assert.Equal(t, []string{done.ID.String()}, preview.SideEffects.EntryAutomationIDs)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionMoveTask, Stage: models.CanvasColumnKeyDone,
		SideEffects: preview.SideEffects, Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})
	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	stored, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateClosed, stored.State)
	for canvasID, expected := range map[uuid.UUID]int64{leave.ID: 1, done.ID: 1, manual.ID: 0} {
		var events int64
		require.NoError(t, db.Model(&models.CanvasEvent{}).Where("workflow_id = ?", canvasID).Count(&events).Error)
		assert.Equal(t, expected, events)
	}
}
