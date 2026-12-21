package factories

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestStopTaskChatAssistantClearsTheRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Stop the assistant", "", &r.User, nil, nil)
	require.NoError(t, err)
	const nodeID = "assistant"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID, Name: "Assistant", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	root := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, root)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"canvas_id": canvas.ID, "canvas_run_id": run.ID, "state": models.TaskChatStateRunning,
	}).Error)

	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	_, err = StopTaskChatAssistant(ctx, IntakeDependencies{AuthService: r.AuthService}, r.Organization.ID.String(), &pb.StopTaskChatAssistantRequest{
		FactoryId: factoryModel.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)

	reloaded, err := models.FindTaskChat(db, chat.ID)
	require.NoError(t, err)
	assert.Nil(t, reloaded.CanvasRunID)
	assert.Equal(t, models.TaskChatStateIdle, reloaded.State)
	_, err = models.FindTaskChatByRun(db, run.ID)
	assert.Error(t, err)
}
