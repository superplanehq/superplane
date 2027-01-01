package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/database"
)

func TestTaskChatContextWithholdsAnUnverifiedPlan(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	_, userID, factoryModel := setupFactoryWithUser(t, "task-chat-hidden-plan")
	db := database.DB(t.Context())
	order, err := factoryModel.CreateWorkOrder(db, "Refund retries", "", &userID, nil, nil)
	require.NoError(t, err)
	artifact, err := order.CreateArtifact(db, FactoryWorkOrderArtifactParams{
		Type: FactoryWorkOrderArtifactTypeMarkdown,
		Key:  planningSpecArtifactKey(order.ID),
		Data: map[string]any{"name": PlanningSpecArtifactTitle, "body": "Stop double charges."},
	})
	require.NoError(t, err)
	require.False(t, artifact.PlanPublicationVerified)
	chat, err := EnsureTaskChat(db, order)
	require.NoError(t, err)

	text, err := BuildTaskChatTurnContext(db, order, chat)
	require.NoError(t, err)
	assert.Contains(t, text, planningSpecArtifactKey(order.ID)+" version 1")
	assert.NotContains(t, text, "Stop double charges.")

	require.NoError(t, db.Model(artifact).Update("plan_publication_verified", true).Error)
	text, err = BuildTaskChatTurnContext(db, order, chat)
	require.NoError(t, err)
	assert.Contains(t, text, "Stop double charges.")
}
