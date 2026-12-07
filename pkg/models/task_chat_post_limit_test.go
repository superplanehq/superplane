package models_test

import (
	"encoding/json"
	"testing"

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
	message, err := chat.AskQuestions(db, uuid.New(), "", "Planning", []models.TaskChatQuestionInput{
		{Prompt: "Which copy?", Options: []models.TaskChatQuestionOption{{Label: "Short"}, {Label: "Long"}}},
		{Prompt: "Start implementation?", Options: []models.TaskChatQuestionOption{{Label: "Wait"}, {Label: "Implement"}}},
	})
	require.NoError(t, err)

	require.NoError(t, models.AnswerTaskChatQuestion(db, message, 0, "Short", r.User))
	require.ErrorIs(t, models.AnswerTaskChatQuestion(db, message, 0, "Long", r.User), models.ErrTaskChatQuestionClosed)

	reloaded, err := chat.FindMessage(db, message.ID)
	require.NoError(t, err)
	open := map[string]any{}
	require.NoError(t, json.Unmarshal(reloaded.Data, &open))
	assert.Equal(t, "open", open["state"])

	require.NoError(t, models.AnswerTaskChatQuestion(db, reloaded, 1, "Implement", r.User))
	reloaded, err = chat.FindMessage(db, message.ID)
	require.NoError(t, err)
	closed := map[string]any{}
	require.NoError(t, json.Unmarshal(reloaded.Data, &closed))
	assert.Equal(t, "answered", closed["state"])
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
