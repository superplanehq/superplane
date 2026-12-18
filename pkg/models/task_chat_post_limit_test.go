package models_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestPostRunMessageStopsAtTheLimit(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Notes", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	runID := uuid.New()
	for range models.TaskChatPostsPerRunLimit {
		_, err = chat.PostRunMessage(db, runID, "Working")
		require.NoError(t, err)
	}
	_, err = chat.PostRunMessage(db, runID, "One more")
	assert.ErrorIs(t, err, models.ErrTaskChatPostLimit)

	next, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Continue", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Update("wait_message_id", next.ID).Error)
	chat.WaitMessageID = &next.ID
	_, err = chat.PostRunMessage(db, runID, "Next turn")
	require.NoError(t, err)
}

func TestStopRunningTaskChatActionMarksThatRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Stop the run", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	stoppedRun := uuid.New()
	otherRun := uuid.New()
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction,
		Text: "Started",
		Data: []byte(`{"state":"running","run_id":"` + stoppedRun.String() + `"}`),
	})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction,
		Text: "Started",
		Data: []byte(`{"state":"running","run_id":"` + otherRun.String() + `"}`),
	})
	require.NoError(t, err)

	require.NoError(t, models.StopRunningTaskChatAction(db, stoppedRun))

	var messages []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ?", chat.ID).Find(&messages).Error)
	require.Len(t, messages, 2)
	states := map[string]string{}
	for _, message := range messages {
		payload := map[string]any{}
		require.NoError(t, json.Unmarshal(message.Data, &payload))
		runID, _ := payload["run_id"].(string)
		state, _ := payload["state"].(string)
		states[runID] = state
	}
	assert.Equal(t, "cancelled", states[stoppedRun.String()])
	assert.Equal(t, "running", states[otherRun.String()])
}

func TestAnswerTaskChatQuestionLeavesTheOtherQuestionOpen(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Two questions", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	message, err := chat.AskQuestions(db, uuid.New(), "plan-1", "Planning", []models.TaskChatQuestionInput{
		{Prompt: "Which copy?", RecommendedOption: "Short", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}}},
		{Prompt: "Start implementation?", Options: []models.TaskChatQuestionOption{{Label: "Wait"}, {Label: "Implement"}}},
	})
	require.NoError(t, err)

	closed, err := models.AnswerTaskChatQuestion(db, message, 0, "Short", r.User)
	require.NoError(t, err)
	assert.False(t, closed)
	_, err = models.AnswerTaskChatQuestion(db, message, 0, "Long", r.User)
	require.ErrorIs(t, err, models.ErrTaskChatQuestionClosed)

	reloaded, err := chat.FindMessage(db, message.ID)
	require.NoError(t, err)
	open := map[string]any{}
	require.NoError(t, json.Unmarshal(reloaded.Data, &open))
	assert.Equal(t, "open", open["state"])
	assert.Equal(t, "Planning", open["automation_name"])
	assert.Equal(t, "plan-1", open["automation_id"])

	closed, err = models.AnswerTaskChatQuestion(db, reloaded, 1, "Implement", r.User)
	require.NoError(t, err)
	assert.True(t, closed)
	reloaded, err = chat.FindMessage(db, message.ID)
	require.NoError(t, err)
	answered := map[string]any{}
	require.NoError(t, json.Unmarshal(reloaded.Data, &answered))
	assert.Equal(t, "answered", answered["state"])
}

func TestPlanningQuestionStaysAnswerableAfterTheRunFinishes(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Plan", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "plan", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "plan", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	message, err := chat.AskQuestions(db, run.ID, "planning", "Planning", []models.TaskChatQuestionInput{{
		Prompt: "Which copy?", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}},
	}})
	require.NoError(t, err)
	require.NoError(t, models.RecordTaskChatRunEvent(db, order, run, "finished", "Planning", ""))

	closed, err := models.AnswerTaskChatQuestion(db, message, 0, "Short", r.User)
	require.NoError(t, err)
	assert.True(t, closed)
}

func TestOpenTaskChatQuestionFeedsTheBoard(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Question", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageQuestion,
		Text: "Which copy?",
		Data: []byte(`{"state":"open"}`),
	})
	require.NoError(t, err)

	open, err := models.WorkOrderIDsWithOpenTaskChatQuestions(db, []uuid.UUID{order.ID})
	require.NoError(t, err)
	assert.True(t, open[order.ID])
}

func TestWorkingTaskChatFeedsTheBoard(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Working", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	working := func() bool {
		t.Helper()
		ids, err := models.WorkOrderIDsWithWorkingTaskChat(db, []uuid.UUID{order.ID})
		require.NoError(t, err)
		return ids[order.ID]
	}
	assert.False(t, working(), "an idle chat does not work")

	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "assistant", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "assistant", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"state": models.TaskChatStateRunning, "canvas_id": canvas.ID, "canvas_run_id": run.ID, "wait_state": models.TaskChatWaitIdle,
	}).Error)
	assert.True(t, working())

	require.NoError(t, db.Model(chat).Update("wait_state", models.TaskChatWaitPending).Error)
	assert.False(t, working(), "a chat that waits for the user does not work")

	require.NoError(t, db.Model(chat).Update("wait_state", models.TaskChatWaitResolved).Error)
	require.NoError(t, db.Model(run).Update("state", models.CanvasRunStateFinished).Error)
	assert.False(t, working(), "a finished run does not work, before the finalizer clears the chat")
}

func TestReleaseStaleRunningTaskChatsKeepsALiveRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Long turn", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "assistant", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "assistant", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"state": models.TaskChatStateRunning, "canvas_run_id": run.ID, "heartbeat_at": time.Now().Add(-time.Hour),
	}).Error)

	require.NoError(t, models.ReleaseStaleRunningTaskChats(db, time.Now(), 10))
	reloaded, err := models.FindTaskChat(db, chat.ID)
	require.NoError(t, err)
	assert.Equal(t, models.TaskChatStateRunning, reloaded.State)

	require.NoError(t, db.Model(run).Update("state", models.CanvasRunStateFinished).Error)
	require.NoError(t, models.ReleaseStaleRunningTaskChats(db, time.Now(), 10))
	reloaded, err = models.FindTaskChat(db, chat.ID)
	require.NoError(t, err)
	assert.Equal(t, models.TaskChatStateIdle, reloaded.State)
	assert.Nil(t, reloaded.CanvasRunID)
}

func TestBeginWaitUsesTheUserMessageAsTheOrigin(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Origin", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageNotice, Text: "Older notice"})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageUser, Text: "Why did it fail?", AuthorUserID: &r.User})
	require.NoError(t, err)

	message, err := chat.BeginWait(db)
	require.NoError(t, err)
	require.NotNil(t, message)
	assert.Contains(t, message.Text, "Older notice")
	assert.Contains(t, message.Text, "Why did it fail?")
	assert.False(t, message.Delivered)

	again, err := chat.BeginWait(db)
	require.NoError(t, err)
	require.NotNil(t, again)
	assert.Equal(t, message.ID, again.ID)

	require.NoError(t, chat.AcknowledgeWait(db, message.ID))
	next, err := chat.BeginWait(db)
	require.NoError(t, err)
	assert.Nil(t, next)
}

func TestBeginWaitDeliversTwoPendingMessagesInOneTurn(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Two messages", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageUser, Text: "First", AuthorUserID: &r.User})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageUser, Text: "Second", AuthorUserID: &r.User})
	require.NoError(t, err)

	message, err := chat.BeginWait(db)
	require.NoError(t, err)
	require.NotNil(t, message)
	assert.Contains(t, message.Text, "First")
	assert.Contains(t, message.Text, "Second")
	var waiting int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND delivered = ?", chat.ID, false).Count(&waiting).Error)
	assert.Equal(t, int64(2), waiting)
	require.NoError(t, chat.AcknowledgeWait(db, message.ID))
	next, err := chat.BeginWait(db)
	require.NoError(t, err)
	assert.Nil(t, next)
}

func TestBeginWaitReturnsAFinishNoticeWhileTheAssistantWaits(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Notice", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	waiting, err := chat.BeginWait(db)
	require.NoError(t, err)
	assert.Nil(t, waiting)

	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageNotice, Text: "Planning finished.",
	})
	require.NoError(t, err)
	message, err := chat.BeginWait(db)
	require.NoError(t, err)
	require.NotNil(t, message)
	assert.Equal(t, "Planning finished.", message.Text)
	assert.False(t, message.Delivered)
}

func TestFinishRunningTaskChatActionMarksTheCard(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Finish the card", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	runID := uuid.New()
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "running",
		Data: []byte(`{"state":"running","run_id":"` + runID.String() + `"}`),
	})
	require.NoError(t, err)
	require.NoError(t, models.FinishRunningTaskChatAction(db, runID, "finished"))
	var message models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&message).Error)
	assert.Contains(t, string(message.Data), "done")
}

func TestFinishTaskChatCardsForFinishedRuns(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Sweep the card", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "agent", Name: "Agent", Type: models.NodeTypeComponent,
	}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "agent", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "running",
		Data: []byte(`{"state":"running","run_id":"` + run.ID.String() + `"}`),
	})
	require.NoError(t, err)

	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "queued",
		Data: []byte(`{"state":"queued","run_id":"` + run.ID.String() + `"}`),
	})
	require.NoError(t, err)
	for _, state := range []string{"running", "queued"} {
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageAction, Text: state,
			Data: []byte(`{"state":"` + state + `","run_id":"------------------------------------"}`),
		})
		require.NoError(t, err)
	}
	waiting, err := models.FinishedRunsWithQueuedTaskChatCards(db, 10)
	require.NoError(t, err)
	assert.Contains(t, waiting, run.ID)

	require.NoError(t, models.FinishTaskChatCardsForFinishedRuns(db))

	var messages []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).Order("sequence ASC").Find(&messages).Error)
	require.Len(t, messages, 4)
	assert.Contains(t, string(messages[0].Data), "done")
	assert.Contains(t, string(messages[1].Data), "queued")
	assert.Contains(t, string(messages[2].Data), "running")
	assert.Contains(t, string(messages[3].Data), "queued")
}

func TestIdleTaskChatsIncludeAPendingNotice(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Only a notice", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageNotice, Text: "A run the chat started has finished.",
	})
	require.NoError(t, err)

	ids, err := models.IdleTaskChatsWithPendingMessages(db, 20)
	require.NoError(t, err)
	assert.Contains(t, ids, chat.ID)
}
