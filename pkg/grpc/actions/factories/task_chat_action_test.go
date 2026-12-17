package factories

import (
	"testing"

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
