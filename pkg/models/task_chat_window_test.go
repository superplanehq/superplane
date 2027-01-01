package models_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestRecentWindowKeepsTheNewestMessage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Newest window", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	for _, text := range []string{"one", "two", "three"} {
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageUser, Text: text, AuthorUserID: &r.User,
		})
		require.NoError(t, err)
	}

	window, err := chat.RecentWindow(db, 20)
	require.NoError(t, err)
	require.NotEmpty(t, window.Messages)
	require.Equal(t, "three", window.Messages[len(window.Messages)-1].Text)
	require.NotEqual(t, "one", window.Messages[0].Text)
}

func TestListMessagesReturnsTheNewestPage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Window", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	for _, text := range []string{"one", "two", "three"} {
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageUser, Text: text, AuthorUserID: &r.User,
		})
		require.NoError(t, err)
	}

	page, err := chat.ListMessages(db, 2)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.Equal(t, "two", page[0].Text)
	require.Equal(t, "three", page[1].Text)

	older, err := chat.ListMessagesBeforeSequence(db, page[0].Sequence, 2)
	require.NoError(t, err)
	require.Len(t, older, 1)
	require.Equal(t, "one", older[0].Text)
}

func TestVisibleMessagesSkipHiddenRowsBeforeTheLimit(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Hidden rows", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "older", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageRunEvent, Text: "run started",
	})
	require.NoError(t, err)
	for range 3 {
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageRunEvent, Text: "assistant run",
			Data: datatypes.JSON([]byte(`{"assistant":true}`)),
		})
		require.NoError(t, err)
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageDecision, Text: "decision"})
		require.NoError(t, err)
	}
	newest, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "newest", AuthorUserID: &r.User,
	})
	require.NoError(t, err)

	page, err := chat.ListVisibleMessagesBeforeSequence(db, newest.Sequence, 2, true)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.Equal(t, "older", page[0].Text)
	require.Equal(t, "run started", page[1].Text)

	page, err = chat.ListVisibleMessagesBeforeSequence(db, newest.Sequence, 2, false)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, "older", page[0].Text)
}

func TestActingUserForOriginRefusesAnOlderMessage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Origin", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	older, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "old", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	current, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "now", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	chat.WaitState = models.TaskChatWaitResolved
	chat.WaitMessageID = &current.ID

	actor, err := chat.ActingUserForOrigin(current)
	require.NoError(t, err)
	require.Equal(t, r.User, actor)

	_, err = chat.ActingUserForOrigin(older)
	require.ErrorIs(t, err, models.ErrTaskChatOrigin)

	assistant, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAssistant, Text: "I will act as you", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	_, err = chat.ActingUserForOrigin(assistant)
	require.ErrorIs(t, err, models.ErrTaskChatOrigin)
}
