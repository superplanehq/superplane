package models_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestBuildTaskChatTurnContextNamesTheCurrentMessage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Explain the failure", "The build failed.", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	older, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Earlier note", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	current, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Look at the latest run", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	chat.WaitState = models.TaskChatWaitResolved
	chat.WaitMessageID = &current.ID

	text, err := models.BuildTaskChatTurnContext(db, order, chat)
	require.NoError(t, err)
	assert.Contains(t, text, "User "+older.ID.String()+": Earlier note")
	assert.NotContains(t, text, "User "+older.ID.String()+" current")
	assert.Contains(t, text, "User "+current.ID.String()+" current: Look at the latest run")
	assert.Contains(t, text, "Use origin_message_id "+current.ID.String())
	assert.Contains(t, text, "Attachments:")
	assert.Contains(t, text, "Artifacts:")
	assert.Contains(t, text, "Checks:")
	assert.Contains(t, text, "Pull requests:")
	assert.Contains(t, text, "Runs:")
	assert.Contains(t, text, "The build failed.")
}

func TestTaskChatDispatchInstructionsIncludeARevisionWithoutInstructions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Update the branch", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-revision", PayloadHash: "hash", Status: "accepted",
		Revision: datatypes.JSON([]byte(`{"branch":"fix-refunds"}`)),
	})
	require.NoError(t, err)
	runID := uuid.New()
	require.NoError(t, request.BindRun(db, runID, "accepted", nil))

	text, err := models.TaskChatDispatchInstructions(db, runID)
	require.NoError(t, err)
	assert.Contains(t, text, "Branch: fix-refunds")
	assert.NotContains(t, text, "{")

	_, _, err = models.NormalizeTaskChatRevision(db, order, datatypes.JSON([]byte(`{"pull_request":"https://github.com/acme/app/pull/4"}`)))
	assert.ErrorIs(t, err, models.ErrTaskChatRevision)
	_, _, err = models.NormalizeTaskChatRevision(db, order, datatypes.JSON([]byte(`{"note":"paste"}`)))
	assert.ErrorIs(t, err, models.ErrTaskChatRevision)
}
