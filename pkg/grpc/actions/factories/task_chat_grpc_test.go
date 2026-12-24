package factories

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestSendTaskChatMessageDeliversTheBatchBeforeTheFirstWait(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Wake once")

	_, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Why did the build fail?",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var user models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageUser).First(&user).Error)
	assert.True(t, user.Delivered)
	waiting, err := chat.BeginWait(db)
	require.NoError(t, err)
	assert.Nil(t, waiting)
}

func TestTaskChatRetryUsesTheFailedRunCanvas(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	start := RunnerTaskChatStart{
		Automation: planning.ID.String(), RequestID: "initial", Intent: models.TaskChatActionIntentExplicit, Actor: r.User,
	}
	initial, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, start)
	require.NoError(t, err)
	failedRunID := uuid.MustParse(initial["run_id"].(string))
	lockedRun := db.Begin()
	require.NoError(t, lockedRun.Error)
	defer lockedRun.Rollback()
	require.NoError(t, lockedRun.Exec("SELECT id FROM workflow_runs WHERE id = ? FOR UPDATE", failedRunID).Error)
	var replay map[string]any
	var effects *TaskChatEffects
	startErr := db.Transaction(func(tx *gorm.DB) error {
		var err error
		replay, effects, err = StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), tx, factory, order, start)
		return err
	})
	require.NoError(t, lockedRun.Rollback().Error)
	require.NoError(t, startErr)
	assert.Equal(t, initial, replay)
	assert.Nil(t, effects)
	retry := &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), RetryRunId: failedRunID.String(), RetryAttemptId: uuid.NewString(),
	}
	_, err = SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), retry)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	failAssistantRun(t, db, failedRunID)
	require.NoError(t, db.Model(planning).Update("name", "Renamed planner").Error)
	response, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), retry)
	require.NoError(t, err)
	var card taskChatCard
	messages := response.GetChat().GetMessages()
	require.NoError(t, json.Unmarshal([]byte(messages[len(messages)-1].GetDataJson()), &card))
	assert.Equal(t, planning.ID.String(), card.CanvasID)
	assert.NotEqual(t, failedRunID.String(), card.RunID)
	lock := db.Begin()
	require.NoError(t, lock.Error)
	t.Cleanup(func() { lock.Rollback() })
	require.NoError(t, lock.Exec("SELECT id FROM workflow_runs WHERE id = ? FOR UPDATE", card.RunID).Error)
	replayed, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), retry)
	require.NoError(t, err)
	assert.Len(t, replayed.GetChat().GetMessages(), len(messages))
	require.NoError(t, lock.Rollback().Error)
	failAssistantRun(t, db, uuid.MustParse(card.RunID))
	retry.RetryAttemptId = uuid.NewString()
	next, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), retry)
	require.NoError(t, err)
	assert.Greater(t, len(next.GetChat().GetMessages()), len(messages))
	require.NoError(t, json.Unmarshal([]byte(next.GetChat().GetMessages()[len(next.GetChat().GetMessages())-1].GetDataJson()), &card))
	failAssistantRun(t, db, uuid.MustParse(card.RunID))
	retry.RetryAttemptId = ""
	legacy, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), retry)
	require.NoError(t, err)
	assert.Greater(t, len(legacy.GetChat().GetMessages()), len(next.GetChat().GetMessages()))
}

func TestTaskChatRetryKeepsTheFailedRunInstructions(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	initial, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Use the billing fixture.", RequestID: "initial",
		Intent: models.TaskChatActionIntentExplicit, Actor: r.User, OriginID: uuid.New(),
		Revision: datatypes.JSON(`{"branch":"original-branch"}`),
	})
	require.NoError(t, err)
	failedRunID := uuid.MustParse(initial["run_id"].(string))
	failAssistantRun(t, db, failedRunID)
	reused, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Use another fixture.", RequestID: "initial",
		Intent: models.TaskChatActionIntentExplicit, Actor: r.User, OriginID: uuid.New(),
		Revision: datatypes.JSON(`{"branch":"another-branch"}`),
	})
	require.NoError(t, err)
	failAssistantRun(t, db, uuid.MustParse(reused["run_id"].(string)))

	response, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), RetryRunId: failedRunID.String(), RetryAttemptId: uuid.NewString(),
	})
	require.NoError(t, err)
	var card taskChatCard
	messages := response.GetChat().GetMessages()
	require.NoError(t, json.Unmarshal([]byte(messages[len(messages)-1].GetDataJson()), &card))
	assert.NotEqual(t, failedRunID.String(), card.RunID)
	assert.Equal(t, "Use the billing fixture.", card.Instructions)
	dispatch, err := models.TaskChatDispatchInstructions(db, uuid.MustParse(card.RunID))
	require.NoError(t, err)
	assert.Contains(t, dispatch, "Branch: original-branch")
	assert.NotContains(t, dispatch, "another-branch")
}

func TestFailedAssistantRunStopsAfterTwoAttempts(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Fail the assistant")
	ctx := taskChatUserContext(t, r)
	_, err := SendTaskChatMessage(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasID)
	require.NotNil(t, chat.CanvasRunID)
	firstRun := *chat.CanvasRunID

	failAssistantRun(t, db, firstRun)
	_, _, _, err = WakeTaskChatForFinishedRun(ctx, taskChatDeps(r), db, firstRun)
	require.NoError(t, err)
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	assert.NotEqual(t, firstRun, *chat.CanvasRunID)
	secondRun := *chat.CanvasRunID

	failAssistantRun(t, db, secondRun)
	_, _, _, err = WakeTaskChatForFinishedRun(ctx, taskChatDeps(r), db, secondRun)
	require.NoError(t, err)
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Nil(t, chat.CanvasRunID)
	assert.Equal(t, models.TaskChatStateIdle, chat.State)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(2), runs)
	var notices []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ? AND text = ?", chat.ID, models.TaskChatMessageNotice, "The assistant failed to start. Send a new message to try again.").Find(&notices).Error)
	assert.Len(t, notices, 1)
}

func TestStopDuringTheFirstTurnIsNotWokenAgain(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Stop the first turn")
	ctx := taskChatUserContext(t, r)
	_, err := SendTaskChatMessage(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	runID := *chat.CanvasRunID
	_, err = StopTaskChatAssistant(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.StopTaskChatAssistantRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", runID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultCancelled,
	}).Error)

	_, _, _, err = WakeTaskChatForFinishedRun(ctx, taskChatDeps(r), db, runID)
	require.NoError(t, err)
	require.NoError(t, RetryIdleTaskChatWakes(ctx, taskChatDeps(r), db))
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
	assert.Nil(t, chat.CanvasRunID)
}

func failAssistantRun(t *testing.T, db *gorm.DB, runID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", runID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultFailed,
	}).Error)
}

func TestTwoAnswersArriveInOneTurn(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Two questions")
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{
		{Prompt: "First?", Options: []models.TaskChatQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Prompt: "Second?", Options: []models.TaskChatQuestionOption{{Label: "C"}, {Label: "D"}}},
	})
	require.NoError(t, err)
	ctx := taskChatUserContext(t, r)
	_, err = AnswerTaskChatQuestion(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "A",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.TaskChatStateIdle, chat.State)
	waiting, err := chat.BeginWait(db)
	require.NoError(t, err)
	assert.Nil(t, waiting)
	var first []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAnswer).Find(&first).Error)
	require.Len(t, first, 1)
	assert.False(t, first[0].Delivered)

	_, err = AnswerTaskChatQuestion(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), QuestionIndex: 1, Option: "C",
	})
	require.NoError(t, err)
	var answers []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAnswer).Order("sequence ASC").Find(&answers).Error)
	require.Len(t, answers, 2)
	assert.True(t, answers[0].Delivered)
	assert.True(t, answers[1].Delivered)
}

func TestConfirmStopSkipsBilling(t *testing.T) {
	r, factory, order := taskChatWithoutPaymentMethod(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "agent", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "agent", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStopRun, RunID: run.ID.String(),
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	var saved models.TaskChatMessage
	require.NoError(t, db.First(&saved, "id = ?", message.ID).Error)
	assert.Contains(t, string(saved.Data), `"state": "done"`)
}

func TestSendTaskChatMessageStoresTheUserText(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	factory, order := taskChatFactoryOrder(t, r, "Send a message")
	ctx := taskChatUserContext(t, r)

	response, err := SendTaskChatMessage(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Why did the build fail?",
	})
	require.NoError(t, err)
	require.NotNil(t, response.GetChat())
	require.NotEmpty(t, response.GetChat().GetMessages())
	assert.Equal(t, "Why did the build fail?", response.GetChat().GetMessages()[0].GetText())
}

func TestAnswerTaskChatQuestionOnAClosedTaskWakesTheAssistant(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Closed discussion")
	require.NoError(t, db.Model(order).Update("state", models.FactoryWorkOrderStateClosed).Error)
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{{
		Prompt:  "Which copy?",
		Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}},
	}})
	require.NoError(t, err)

	response, err := AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Short",
	})
	require.NoError(t, err)
	var answers int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND kind = ?", response.GetChat().GetId(), models.TaskChatMessageAnswer).Count(&answers).Error)
	assert.Equal(t, int64(1), answers)
	var decisions int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("kind = ?", models.TaskChatMessageDecision).Count(&decisions).Error)
	assert.Zero(t, decisions)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.TaskChatStateRunning, chat.State)
}

func TestAnswerTaskChatActionUsesTheAnswerAsInstructions(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Start from an answer")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	message, err := AskTaskChatUser(db, order, uuid.New(), "Implement", []models.TaskChatQuestionInput{{
		Prompt: "Start the work?",
		Options: []models.TaskChatQuestionOption{{
			Label:  "Implement",
			Action: &models.TaskChatOptionAction{Type: models.TaskChatActionStartAutomation, Automation: canvas.ID.String()},
		}, {Label: "Wait"}},
	}})
	require.NoError(t, err)

	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Implement",
	})
	require.NoError(t, err)

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("automation_id = ?", canvas.ID.String()).First(&request).Error)
	assert.Contains(t, request.Instructions, "Implement")
	assert.Equal(t, r.User, *request.ActingUserID)
}

func TestAnswerTaskChatActionPassesTheOptionContext(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Return to Implement")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	const instructions = "Bump the 8 Expo packages that expo-doctor reports. "
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{{
		Prompt: "How should we fix CI?",
		Options: []models.TaskChatQuestionOption{{
			Label: "Bump the packages on the open branch",
			Action: &models.TaskChatOptionAction{
				Type:         models.TaskChatActionStartAutomation,
				Automation:   canvas.ID.String(),
				Instructions: instructions + strings.Repeat("é", (models.TaskChatInstructionLimit-len(instructions))/2),
				Revision:     datatypes.JSON(`{"branch":"feat/athlete"}`),
			},
		}, {Label: "Wait"}},
	}})
	require.NoError(t, err)

	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
		Option: "Bump the packages on the open branch",
	})
	require.NoError(t, err)

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("automation_id = ?", canvas.ID.String()).First(&request).Error)
	assert.True(t, strings.HasPrefix(request.Instructions, "Bump the 8 Expo packages"))
	assert.Contains(t, request.Instructions, "Answer: Bump the packages on the open branch")
	assert.LessOrEqual(t, len(request.Instructions), models.TaskChatInstructionLimit)
	assert.NotContains(t, request.Instructions, "�")
	assert.Contains(t, string(request.Revision), "feat/athlete")
}

func TestAnswerOldTaskChatQuestionReturnsTheUpdatedCard(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Refresh an old question")
	message, err := AskTaskChatUser(db, order, uuid.New(), "Planning", []models.TaskChatQuestionInput{{
		Prompt: "Which copy?", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}},
	}})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	for range 200 {
		_, err := chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageNotice, Text: "Later", Delivered: true})
		require.NoError(t, err)
	}
	ctx := taskChatUserContext(t, r)
	answered, err := AnswerTaskChatQuestion(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Short",
	})
	require.NoError(t, err)
	polled, err := GetTaskChat(ctx, r.Organization.ID.String(), &pb.GetTaskChatRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), RefreshMessageIds: []string{message.ID.String()},
	})
	require.NoError(t, err)
	for _, body := range []*pb.TaskChat{answered.Chat, polled.Chat} {
		require.NotEmpty(t, body.Messages)
		assert.Greater(t, body.Messages[0].Sequence, message.Sequence)
		assert.Empty(t, body.OpenQuestions)
		require.Len(t, body.RefreshedMessages, 1)
		assert.Equal(t, message.ID.String(), body.RefreshedMessages[0].Id)
		var card struct {
			State     string
			Questions []struct{ Answer string }
		}
		require.NoError(t, json.Unmarshal([]byte(body.RefreshedMessages[0].DataJson), &card))
		assert.Equal(t, models.TaskChatQuestionAnswered, card.State)
		require.Len(t, card.Questions, 1)
		assert.Equal(t, "Short", card.Questions[0].Answer)
	}
}

func TestTaskChatKeepsTheQuestionOpenIfItsAnswersDoNotFit(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Keep the question open")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{{
		Prompt: "Start the work? " + strings.Repeat("context ", models.TaskChatInstructionLimit/len("context ")),
		Options: []models.TaskChatQuestionOption{{Label: "Start", Action: &models.TaskChatOptionAction{
			Type: models.TaskChatActionStartAutomation, Automation: canvas.ID.String(), Instructions: "Use this approach.",
		}}},
	}})
	require.NoError(t, err)
	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Start",
	})
	require.ErrorContains(t, err, "The collected answers are too long")
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	stored, err := chat.FindMessage(db, message.ID)
	require.NoError(t, err)
	assert.Equal(t, models.TaskChatQuestionOpen, messageState(*stored))
	var requests int64
	require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("chat_id = ?", chat.ID).Count(&requests).Error)
	assert.Zero(t, requests)
}

func TestGetTaskChatExpiresAStaleProposal(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Stale proposal")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	current := taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation, CanvasID: canvas.ID.String(),
	}
	fresh, err := recomputeTaskChatCard(db, factory, order, &current)
	require.NoError(t, err)
	current.Fingerprint = fresh
	replaced := storeProposedCard(t, db, order, r.User, current)
	latest := storeProposedCard(t, db, order, r.User, current)
	get := func() {
		_, err := GetTaskChat(taskChatUserContext(t, r), r.Organization.ID.String(), &pb.GetTaskChatRequest{
			FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
		})
		require.NoError(t, err)
	}

	get()
	assert.Equal(t, models.TaskChatActionExpired, reloadCard(t, db, replaced.ID).State, "a later card replaces it")
	assert.Equal(t, models.TaskChatActionProposed, reloadCard(t, db, latest.ID).State)

	changed := current
	changed.Fingerprint = "the task was elsewhere"
	moved := storeProposedCard(t, db, order, r.User, changed)
	get()
	assert.Equal(t, models.TaskChatActionExpired, reloadCard(t, db, moved.ID).State, "its effects changed")
}

func TestRejectTaskChatActionClosesTheCard(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Reject the card")
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionMoveTask, Stage: "missing", Fingerprint: "same",
	})

	_, err := RejectTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.RejectTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionRejected, stored.State)
}

func TestConfirmTaskChatActionKeepsAnExpiredCard(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Expire the card")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	stage := line.StagesValue()[0]
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionMoveTask, Stage: stage.Key, Fingerprint: "stale",
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.Error(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionExpired, stored.State)
}

func TestConfirmRejectsAProposalSupersededByAQuestion(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Supersede the proposal")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry}})
	require.NoError(t, err)
	stage := line.StagesValue()[0]
	preview, err := order.PreviewTaskChatMove(db, stage.Key)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionMoveTask, Stage: stage.Key,
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})
	_, err = AskTaskChatUser(db, order, uuid.New(), "Planning", []models.TaskChatQuestionInput{{
		Prompt: "Continue?", Options: []models.TaskChatQuestionOption{{Label: "Yes"}},
	}})
	require.NoError(t, err)
	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.ErrorContains(t, err, "expired")
	assert.Equal(t, models.TaskChatActionExpired, reloadCard(t, db, message.ID).State)
}

func TestConfirmStoresTheConfirmerOnTheRunRequest(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Confirm as the other user")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	proposer := support.CreateUser(t, r, r.Organization.ID)
	started, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Ship the helper", RequestID: "req-confirm",
		Intent: models.TaskChatActionIntentInferred, OriginID: uuid.New(), Actor: proposer.ID,
	})
	require.NoError(t, err)
	require.Equal(t, "proposed", started["status"])
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "req-confirm").First(&request).Error)
	require.NotNil(t, request.ActingUserID)
	assert.Equal(t, proposer.ID, *request.ActingUserID)
	assert.Nil(t, request.RunID)

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: started["card_id"].(string),
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("request_id = ?", "req-confirm").First(&request).Error)
	require.NotNil(t, request.ActingUserID)
	assert.Equal(t, r.User, *request.ActingUserID)
	assert.NotNil(t, request.RunID)
}

func TestConfirmTaskChatActionRecordsTheConfirmer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Confirm as this user")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	stageID := uuid.New()
	stage := models.FactoryLineStage{ID: stageID, Key: "custom-" + stageID.String(), Name: "Build", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, canvas.SetColumnKey(db, stage.Key))
	preview, err := order.PreviewTaskChatMove(db, stage.Key)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State:       models.TaskChatActionProposed,
		Type:        models.TaskChatActionMoveTask,
		Stage:       stage.Key,
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionDone, stored.State)
	assert.Equal(t, r.User.String(), stored.ActingUserID)
	var decisions int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("kind = ?", models.TaskChatMessageDecision).Count(&decisions).Error)
	assert.Zero(t, decisions)
	storedOrder, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, storedOrder.State)
}

func TestQueueChoiceWaitsForThePullRequestWriter(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "One writer")
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/41"})
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: writer.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State:        models.TaskChatActionProposed,
		Type:         models.TaskChatActionStartAutomation,
		Automation:   canvas.ID.String(),
		CanvasID:     canvas.ID.String(),
		Choices:      []string{"queue", "stop_and_start", "cancel"},
		Fingerprint:  models.TaskChatSideEffectFingerprint(preview.SideEffects),
		Instructions: "Keep the helper",
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Choice: "queue",
	})
	require.NoError(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionQueued, stored.State)
	assert.Equal(t, r.User.String(), stored.ActingUserID)
	assert.Equal(t, writer.ID.String(), stored.RunID)

	require.NoError(t, db.Model(pullRequest).Update("active_mutation_run_id", nil).Error)
	again := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(),
		Choices: []string{"queue"}, Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})
	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: again.ID.String(), Choice: "queue",
	})
	require.NoError(t, err)
	second := reloadCard(t, db, again.ID)
	assert.Equal(t, models.TaskChatActionQueued, second.State)
	assert.Equal(t, writer.ID.String(), second.RunID)
}

func TestQueueAfterTheWriterFinishedStartsTheBuild(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Writer finished")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(),
		Choices: []string{"queue"}, Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
		Instructions: "Keep the helper",
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Choice: "queue",
	})
	require.NoError(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionRunning, stored.State)
	assert.NotEmpty(t, stored.RunID)
}

func TestAskTaskChatUserExpiresThePreviousQuestionFromTheSameAutomation(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Ask again")
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "plan", Type: models.NodeTypeComponent,
	}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "plan", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	questions := []models.TaskChatQuestionInput{{
		Prompt: "Which copy?", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}},
	}}
	first, err := AskTaskChatUser(db, order, run.ID, "Planning", questions)
	require.NoError(t, err)
	again, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "plan", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	_, err = AskTaskChatUser(db, order, again.ID, "Planning", []models.TaskChatQuestionInput{{
		Prompt: "Which scope?", Options: []models.TaskChatQuestionOption{{Label: "API"}},
	}})
	require.NoError(t, err)
	reloaded, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	stored, err := reloaded.FindMessage(db, first.ID)
	require.NoError(t, err)
	assert.Contains(t, string(stored.Data), "expired")
	_ = factory
}

func TestRejectTaskChatActionAllowsAMissingPaymentMethod(t *testing.T) {
	r, factory, order := taskChatWithoutPaymentMethod(t)
	db := database.DB(t.Context())
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionMoveTask, Stage: "build",
	})

	_, err := RejectTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.RejectTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})

	require.NoError(t, err)
	assert.Equal(t, models.TaskChatActionRejected, reloadCard(t, db, message.ID).State)
}

func TestAnswerTaskChatActionRefusesAMissingPaymentMethod(t *testing.T) {
	r, factory, order := taskChatWithoutPaymentMethod(t)
	db := database.DB(t.Context())
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "plan", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "plan", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	message, err := chat.AskQuestions(db, run.ID, "plan", "Planning", []models.TaskChatQuestionInput{{
		Prompt: "Start the build?",
		Options: []models.TaskChatQuestionOption{{
			Label:  "Yes",
			Action: &models.TaskChatOptionAction{Type: "start_automation", Automation: uuid.NewString()},
		}},
	}})
	require.NoError(t, err)

	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Yes",
	})

	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
}

func TestConfirmRejectsAChoiceTheCardDidNotOffer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Wrong choice")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/41"})
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: writer.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(),
		Choices:     []string{"queue", "stop_and_start", "cancel"},
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})
	var before int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("work_order_id = ?", order.ID).Count(&before).Error)

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Choice: "start",
	})

	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	var after int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("work_order_id = ?", order.ID).Count(&after).Error)
	assert.Equal(t, before, after)
	assert.Equal(t, models.TaskChatActionProposed, reloadCard(t, db, message.ID).State)
}

func TestConfirmQueueKeepsTheCardOnTheRequest(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Remember the queue")
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/42"})
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: writer.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-queue", PayloadHash: models.TaskChatRunRequestHash(canvas.ID.String(), "Keep the helper", "", models.TaskChatActionIntentExplicit),
		AutomationID: canvas.ID.String(), Instructions: "Keep the helper", Status: models.TaskChatActionProposed,
		ActingUserID: &r.User,
	})
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(), RequestID: "req-queue",
		Choices: []string{"queue", "stop_and_start", "cancel"}, Instructions: "Keep the helper",
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Choice: "queue",
	})
	require.NoError(t, err)

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "req-queue").First(&request).Error)
	assert.Contains(t, string(request.Result), "Keep the helper")
	assert.Equal(t, models.TaskChatActionQueued, request.Status)
	assert.Equal(t, models.TaskChatActionQueued, reloadCard(t, db, message.ID).State)
}

func TestActionAnswerWaitsForTheRemainingQuestion(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Deliver the held answer")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	message, err := AskTaskChatUser(db, order, uuid.New(), "Implement", []models.TaskChatQuestionInput{
		{Prompt: "Start the work?", Options: []models.TaskChatQuestionOption{{
			Label:  "Implement",
			Action: &models.TaskChatOptionAction{Type: models.TaskChatActionStartAutomation, Automation: canvas.ID.String()},
		}}},
		{Prompt: "Which copy?", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}}},
	})
	require.NoError(t, err)
	ctx := taskChatUserContext(t, r)
	_, err = AnswerTaskChatQuestion(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Implement",
	})
	require.NoError(t, err)
	var requests int64
	require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("canvas_id = ?", canvas.ID).Count(&requests).Error)
	assert.Zero(t, requests)

	_, err = AnswerTaskChatQuestion(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), QuestionIndex: 1, Option: "Short",
	})
	require.NoError(t, err)

	var answers []models.TaskChatMessage
	require.NoError(t, db.Where("source_message_id = ? AND kind = ?", message.ID, models.TaskChatMessageAnswer).Order("sequence ASC").Find(&answers).Error)
	require.NotEmpty(t, answers)
	assert.True(t, answers[0].Delivered)
	assert.NotContains(t, string(answers[0].Data), `"hold"`)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("automation_id = ?", canvas.ID.String()).First(&request).Error)
	assert.Contains(t, request.Instructions, "Answer: Short")
	assert.Contains(t, request.Instructions, "Answer: Implement")
}

func TestExpiredQuestionReleasesTheHeldAnswer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	_, order := taskChatFactoryOrder(t, r, "Expire the held answer")
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "plan", Type: models.NodeTypeComponent,
	}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "plan", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	message, err := AskTaskChatUser(db, order, run.ID, "Planning", []models.TaskChatQuestionInput{
		{Prompt: "First?", Options: []models.TaskChatQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Prompt: "Second?", Options: []models.TaskChatQuestionOption{{Label: "C"}}},
	})
	require.NoError(t, err)
	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: order.FactoryID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "A",
	})
	require.NoError(t, err)
	again, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "plan", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	_, err = AskTaskChatUser(db, order, again.ID, "Planning", []models.TaskChatQuestionInput{{
		Prompt: "Which scope?", Options: []models.TaskChatQuestionOption{{Label: "API"}},
	}})
	require.NoError(t, err)

	var answer models.TaskChatMessage
	require.NoError(t, db.Where("source_message_id = ? AND kind = ?", message.ID, models.TaskChatMessageAnswer).First(&answer).Error)
	assert.NotContains(t, string(answer.Data), `"hold"`)
}

func TestAnswerStaysWhenTheAssistantCannotBill(t *testing.T) {
	r, factory, order := taskChatWithoutPaymentMethod(t)
	db := database.DB(t.Context())
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{{
		Prompt: "Which copy?", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}},
	}})
	require.NoError(t, err)

	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "Short",
	})
	require.NoError(t, err)

	var answers int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("kind = ? AND text LIKE ?", models.TaskChatMessageAnswer, "%Answer: Short%").Count(&answers).Error)
	assert.Equal(t, int64(1), answers)
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("kind = ? AND text = ?", models.TaskChatMessageNotice, "The assistant did not start.").Count(&notices).Error)
	assert.Equal(t, int64(1), notices)
}

func taskChatWithoutPaymentMethod(t *testing.T) (*support.ResourceRegistry, *models.Factory, *models.FactoryWorkOrder) {
	t.Helper()
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	plan := billingmodels.BillingPlan{
		Key: "task_chat_" + uuid.NewString()[:8], Name: "Card required", Category: "paid",
		Visibility: "private", CreditFrequency: "none", CreditExpiration: "never",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, r.Organization.ID, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"pagination":{"max_page":1}}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("POLAR_ACCESS_TOKEN", "test")
	t.Setenv("POLAR_API_BASE_URL", server.URL)
	factory, order := taskChatFactoryOrder(t, r, "Payment")
	return r, factory, order
}

func TestOldProposedCardDoesNotChangeTheNewRequest(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Keep the new turn")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	first, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Keep the first plan", RequestID: "r1",
		Intent: models.TaskChatActionIntentInferred, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Do the work", RequestID: "r1",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	require.NotNil(t, request.RunID)
	keptRun := *request.RunID
	_, err = RejectTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.RejectTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: first["card_id"].(string),
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	require.NotNil(t, request.RunID)
	assert.Equal(t, keptRun, *request.RunID)
	assert.Equal(t, "Do the work", request.Instructions)
	assert.NotEqual(t, models.TaskChatActionRejected, request.Status)

	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	effects := models.TaskChatSideEffects{}
	if preview != nil {
		effects = preview.SideEffects
	}
	extra := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(), RequestID: "r1",
		Instructions: "Keep the first plan", Fingerprint: models.TaskChatSideEffectFingerprint(effects),
		SideEffects: effects,
	})
	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: extra.ID.String(),
	})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	require.NotNil(t, request.RunID)
	assert.Equal(t, keptRun, *request.RunID)
	assert.Equal(t, "Do the work", request.Instructions)
	assert.Equal(t, models.TaskChatActionExpired, reloadCard(t, db, extra.ID).State)
}

func TestFailedWakeKeepsTheFinishedRunNotice(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Keep the finish notice")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Ship the helper", RequestID: "r-finish",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r-finish").First(&request).Error)
	require.NotNil(t, request.RunID)

	broken, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "other", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(factory).Update("assistant_canvas_id", broken.ID).Error)
	_, _, _, err = WakeTaskChatForFinishedRun(taskChatUserContext(t, r), taskChatDeps(r), db, *request.RunID)
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var notice models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND text = ?", chat.ID, "A run the chat started has finished.").First(&notice).Error)
	assert.False(t, notice.Delivered)

	require.NoError(t, db.Model(factory).Update("assistant_canvas_id", gorm.Expr("NULL")).Error)
	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.NotNil(t, chat.CanvasRunID)
}

func TestBacklogTemplateLegacyPromptGetsFiniteInstructions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	created, err := CreateFactoryAutomation(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.CreateFactoryAutomationRequest{
		FactoryId: factory.ID.String(), TemplateId: models.FactoryAppTemplateBacklogID,
	})
	require.NoError(t, err)
	canvasID, err := uuid.Parse(created.GetAutomation().GetId())
	require.NoError(t, err)
	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvasID)
	require.NoError(t, err)
	assert.Equal(t, "Backlog", canvas.Name)

	version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, backlogRefinementNodeID, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	before, err := models.TaskChatDispatchInstructions(db, run.ID)
	require.NoError(t, err)
	assert.NotContains(t, before, "Call get_task")

	nodes := setRefineTaskPrompt(t, version.Nodes, "Review and score this task\n\n{{ root().data.workOrder }}")
	require.NoError(t, db.Model(version).Update("nodes", datatypes.NewJSONSlice(nodes)).Error)
	text, err := models.TaskChatDispatchInstructions(db, run.ID)
	require.NoError(t, err)
	assert.Contains(t, text, "Call get_task")
	assert.Contains(t, text, "ask_user")
	assert.NotContains(t, text, "{{ root().data.workOrder }}")

	editedNodes := setRefineTaskPrompt(t, nodes, "Use my own planning prompt.")
	require.NoError(t, db.Model(version).Update("nodes", datatypes.NewJSONSlice(editedNodes)).Error)
	edited, err := models.TaskChatDispatchInstructions(db, run.ID)
	require.NoError(t, err)
	assert.NotContains(t, edited, "Call get_task")
}

func setRefineTaskPrompt(t *testing.T, nodes []models.Node, prompt string) []models.Node {
	t.Helper()
	found := false
	for i := range nodes {
		if nodes[i].ID != backlogRefinementNodeID {
			continue
		}
		encoded, err := json.Marshal(nodes[i].Configuration)
		require.NoError(t, err)
		var config map[string]any
		require.NoError(t, json.Unmarshal(encoded, &config))
		steps, ok := config["steps"].([]any)
		require.True(t, ok)
		for stepIndex, raw := range steps {
			step, ok := raw.(map[string]any)
			require.True(t, ok)
			if step["name"] != "Refine Task" {
				continue
			}
			step["prompt"] = prompt
			steps[stepIndex] = step
			found = true
		}
		config["steps"] = steps
		nodes[i].Configuration = config
	}
	require.True(t, found)
	return nodes
}

func TestWakeSavepointKeepsTheNoticeWhenTheFactoryRowIsLocked(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Keep the finish notice")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Ship the helper", RequestID: "r-lock",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r-lock").First(&request).Error)
	require.NotNil(t, request.RunID)

	release := make(chan struct{})
	locked := make(chan struct{})
	holderErr := make(chan error, 1)
	go func() {
		holderErr <- db.Transaction(func(tx *gorm.DB) error {
			var row models.Factory
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, "id = ?", factory.ID).Error; err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	select {
	case <-locked:
	case err := <-holderErr:
		require.NoError(t, err)
		require.Fail(t, "the factory lock ended before the wake")
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for the factory lock")
	}

	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET lock_timeout = '500ms'").Error)
		defer conn.Exec("SET lock_timeout = '0'")
		_, _, _, err := WakeTaskChatForFinishedRun(taskChatUserContext(t, r), taskChatDeps(r), conn, *request.RunID)
		return err
	}))

	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var notice models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND text = ?", chat.ID, "A run the chat started has finished.").First(&notice).Error)
	assert.False(t, notice.Delivered)
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Nil(t, reloaded.AssistantCanvasID)
	var assistants int64
	require.NoError(t, db.Model(&models.Canvas{}).Where("factory_id = ? AND name = ?", factory.ID, "Task assistant").Count(&assistants).Error)
	assert.Zero(t, assistants)
}

func TestConfirmStopCardMarksTheStartCardStopped(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Stop the start card")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Ship the helper", RequestID: "r-stop",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r-stop").First(&request).Error)
	require.NotNil(t, request.RunID)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStopRun,
		RunID: request.RunID.String(), Fingerprint: "stop",
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var started models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ? AND id <> ?", chat.ID, models.TaskChatMessageAction, message.ID).First(&started).Error)
	assert.Contains(t, string(started.Data), `"state": "cancelled"`)
}

func TestMoveThatCancelsRunsRequiresStopPermission(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Move needs stop permission")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := order.PlaceAutomation(tx, canvas.ID, &r.User)
		return placeErr
	}))
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	var execution models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("line_dispatch_id = ?", dispatch.ID).First(&execution).Error)
	require.NotNil(t, execution.RunID)
	preview, err := order.PreviewTaskChatMove(db, models.FactoryLineStageBacklog)
	require.NoError(t, err)
	require.NotEmpty(t, preview.SideEffects.CancelsRunIDs)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State:       models.TaskChatActionProposed,
		Type:        models.TaskChatActionMoveTask,
		Stage:       models.FactoryLineStageBacklog,
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
		SideEffects: preview.SideEffects,
	})
	operator := support.CreateUser(t, r, r.Organization.ID)
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", operator.ID.String()))
	_, err = ConfirmTaskChatAction(ctx, taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	var run models.CanvasRun
	require.NoError(t, db.First(&run, "id = ?", *execution.RunID).Error)
	assert.NotEqual(t, models.CanvasRunStateFinished, run.State)
}

func TestSearchTaskChatMessagesSkipsTheAssistantRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Search skips the assistant")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Assistant", "start")
	require.NoError(t, db.Model(factory).Update("assistant_canvas_id", canvas.ID).Error)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Where is the helper", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, models.RecordTaskChatRunEvent(db, order, run, "started", "Assistant", ""))

	messages, err := SearchTaskChatMessages(db, order, "helper", time.Time{}, time.Time{}, 20)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, models.TaskChatMessageUser, messages[0].Kind)

	older := time.Now().Add(-2 * time.Hour)
	middle := time.Now().Add(-time.Hour)
	newer := time.Now().Add(-time.Minute)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "older helper note", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	var rows []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND text = ?", chat.ID, "older helper note").Find(&rows).Error)
	require.Len(t, rows, 1)
	require.NoError(t, db.Model(&rows[0]).Update("created_at", older).Error)
	for i := range 2 {
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageRunEvent, Text: "helper hidden", Delivered: true,
			Data: datatypes.JSON([]byte(`{"assistant":true,"state":"started"}`)),
		})
		require.NoError(t, err, i)
	}
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, "helper hidden").Update("created_at", newer).Error)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "middle helper note", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, "middle helper note").Update("created_at", middle).Error)

	window, err := SearchTaskChatMessages(db, order, "helper", newer.Add(time.Second), older.Add(-time.Second), 1)
	require.NoError(t, err)
	require.NotEmpty(t, window)
	assert.Equal(t, "middle helper note", window[0].Text)
}

func taskChatFactoryOrder(t *testing.T, r *support.ResourceRegistry, title string) (*models.Factory, *models.FactoryWorkOrder) {
	t.Helper()
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, title, "", &r.User, nil, nil)
	require.NoError(t, err)
	return factory, order
}

func taskChatDeps(r *support.ResourceRegistry) IntakeDependencies {
	return IntakeDependencies{
		Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000",
	}
}

func taskChatUserContext(t *testing.T, r *support.ResourceRegistry) context.Context {
	t.Helper()
	return metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", r.User.String()))
}

func storeProposedCard(t *testing.T, db *gorm.DB, order *models.FactoryWorkOrder, user uuid.UUID, card taskChatCard) *models.TaskChatMessage {
	t.Helper()
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	encoded, err := json.Marshal(card)
	require.NoError(t, err)
	message, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "Proposed action", Data: datatypes.JSON(encoded), AuthorUserID: &user, Delivered: true,
	})
	require.NoError(t, err)
	return message
}

func reloadCard(t *testing.T, db *gorm.DB, id uuid.UUID) taskChatCard {
	t.Helper()
	var message models.TaskChatMessage
	require.NoError(t, db.Where("id = ?", id).First(&message).Error)
	var card taskChatCard
	require.NoError(t, json.Unmarshal(message.Data, &card))
	return card
}
