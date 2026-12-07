package models_test

import (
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
