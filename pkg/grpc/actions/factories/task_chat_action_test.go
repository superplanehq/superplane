package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestGetTaskChatReturnsTheMessages(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Read the chat", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Why did it fail?", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)

	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", r.User.String()))
	response, err := GetTaskChat(ctx, r.Organization.ID.String(), &pb.GetTaskChatRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NotNil(t, response.GetChat())
	require.NotEmpty(t, response.GetChat().GetMessages())
	assert.Equal(t, "Why did it fail?", response.GetChat().GetMessages()[0].GetText())
}

func TestAskTaskChatUserStoresAnOpenQuestion(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ask", "", &r.User, nil, nil)
	require.NoError(t, err)

	for _, name := range []string{"Planning", "Merge confidence", "Implement"} {
		message, err := AskTaskChatUser(db, order, uuid.New(), name, []models.TaskChatQuestionInput{{
			Prompt:  "Which copy?",
			Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}},
		}})
		require.NoError(t, err)
		assert.Equal(t, models.TaskChatMessageQuestion, message.Kind)
		assert.Contains(t, string(message.Data), `"state":"open"`)
		assert.Contains(t, string(message.Data), name)
	}
}

func TestGetTaskChatNamesTheAssistantExecution(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Watch the assistant", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factory.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"state": models.TaskChatStateRunning, "canvas_id": canvas.ID, "canvas_run_id": run.ID,
	}).Error)

	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", r.User.String()))
	get := func() *pb.TaskChat {
		t.Helper()
		response, err := GetTaskChat(ctx, r.Organization.ID.String(), &pb.GetTaskChatRequest{
			FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
		})
		require.NoError(t, err)
		return response.GetChat()
	}
	assert.Empty(t, get().GetAssistantExecutionId(), "a run without a runner task has no live activity")

	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("assistant")
	require.NoError(t, fleet.Create(db))
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: time.Now(), PayloadCiphertext: []byte("encrypted"),
	}
	require.NoError(t, db.Create(task).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "assistant", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Updates(map[string]any{
		"run_id": run.ID, "state": models.CanvasNodeExecutionStateStarted,
	}).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "assistant", execution.ID, "task_id", task.ID.String()))

	live := get()
	assert.Equal(t, canvas.ID.String(), live.GetAssistantCanvasId())
	assert.Equal(t, execution.ID.String(), live.GetAssistantExecutionId())

	require.NoError(t, db.Model(chat).Update("state", models.TaskChatStateIdle).Error)
	assert.Empty(t, get().GetAssistantExecutionId(), "an idle chat has no live activity")
}
