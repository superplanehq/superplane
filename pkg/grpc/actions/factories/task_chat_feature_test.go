package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

// Without the task chat feature, only a Backlog task has a chat, and the chat
// has no actions.

func openTaskChatOrder(t *testing.T, r *support.ResourceRegistry, title string) (*models.Factory, *models.FactoryWorkOrder) {
	t.Helper()
	factory, order := taskChatFactoryOrder(t, r, title)
	require.NoError(t, database.DB(t.Context()).Model(order).Update("state", models.FactoryWorkOrderStateOpen).Error)
	order.State = models.FactoryWorkOrderStateOpen
	return factory, order
}

func TestTaskChatWithoutTheFeatureRefusesAMessageAfterBacklog(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	factory, order := openTaskChatOrder(t, r, "Open task")

	_, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Rebuild the plan.",
	})
	require.Error(t, err)

	response, err := GetTaskChat(taskChatUserContext(t, r), r.Organization.ID.String(), &pb.GetTaskChatRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	assert.True(t, response.GetChat().GetReadOnly())
	assert.False(t, response.GetChat().GetActionsEnabled())
	assert.Empty(t, response.GetChat().GetMessages())
}

func TestTaskChatWithoutTheFeatureKeepsTheBacklogConversation(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	factory, order := taskChatFactoryOrder(t, r, "Backlog task")
	require.Equal(t, models.FactoryWorkOrderStateDraft, order.State)

	response, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Add retries.",
	})
	require.NoError(t, err)
	assert.False(t, response.GetChat().GetReadOnly())
	assert.False(t, response.GetChat().GetActionsEnabled())
}

func TestTaskChatWithTheFeatureAllowsAMessageAfterBacklog(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	factory, order := openTaskChatOrder(t, r, "Open task")

	response, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Rebuild the plan.",
	})
	require.NoError(t, err)
	assert.False(t, response.GetChat().GetReadOnly())
	assert.True(t, response.GetChat().GetActionsEnabled())
}

func TestTaskChatWithoutTheFeatureRefusesActions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Backlog task")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)

	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), RequestID: "start-off", Intent: models.TaskChatActionIntentExplicit, Actor: r.User,
	})
	require.ErrorIs(t, err, models.ErrTaskChatActionsDisabled)

	_, err = AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{{
		Prompt: "Start?",
		Options: []models.TaskChatQuestionOption{{
			Label:  "Start Implement",
			Action: &models.TaskChatOptionAction{Type: models.TaskChatActionStartAutomation, Automation: canvas.ID.String()},
		}},
	}})
	require.ErrorIs(t, err, models.ErrTaskChatActionsDisabled)

	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	for _, view := range views {
		assert.False(t, view.CanRun, view.Name)
	}
}

func TestTaskChatWithoutTheFeatureHidesRunEvents(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Backlog task")
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "agent", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "agent", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, models.RecordTaskChatRunEvent(db, order, run, "started", "Backlog analysis", "Backlog"))
	get := func() *pb.TaskChat {
		response, err := GetTaskChat(taskChatUserContext(t, r), r.Organization.ID.String(), &pb.GetTaskChatRequest{
			FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
		})
		require.NoError(t, err)
		return response.GetChat()
	}

	assert.Empty(t, get().GetMessages())

	support.EnableTaskChat(t, r)
	require.Len(t, get().GetMessages(), 1)
}

func TestTaskChatWithoutTheFeatureDoesNotWakeForAFinishedRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	_, order := taskChatFactoryOrder(t, r, "Backlog task")
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	finished := uuid.New()
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-finished", PayloadHash: "hash", Status: "accepted",
	})
	require.NoError(t, err)
	require.NoError(t, request.BindRun(db, finished, "accepted", nil))

	events, _, _, err := WakeTaskChatForFinishedRun(t.Context(), IntakeDependencies{}, db, finished)
	require.NoError(t, err)
	assert.Empty(t, events)
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageNotice).Count(&notices).Error)
	assert.Zero(t, notices)
}
