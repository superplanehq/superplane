package factories

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestEnsureTaskChatCanvasAppliesLaterInstructions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	deps := IntakeDependencies{
		Registry:       r.Registry,
		Encryptor:      r.Encryptor,
		AuthService:    r.AuthService,
		WebhookBaseURL: "http://localhost:8000",
	}
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", r.User.String()))

	first, err := ensureTaskChatCanvas(ctx, deps, db, factory)
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, first)

	require.NoError(t, saveFactoryAssistant(db, factory, &factoryAssistantBlock{
		Instructions: "Prefer short answers.",
	}))
	second, err := ensureTaskChatCanvas(t.Context(), deps, db, factory)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	node := &models.CanvasNode{}
	require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", first, taskChatAgentNodeID).First(node).Error)
	assert.Contains(t, assistantPrompt(node.Configuration.Data()), "Prefer short answers.")
}

func TestAssistantCanvasRefreshesWhenTheIntegrationChanges(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	deps := IntakeDependencies{
		Registry:       r.Registry,
		Encryptor:      r.Encryptor,
		AuthService:    r.AuthService,
		WebhookBaseURL: "http://localhost:8000",
	}
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", r.User.String()))
	canvasID, err := ensureTaskChatCanvas(ctx, deps, db, factory)
	require.NoError(t, err)
	node := &models.CanvasNode{}
	require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvasID, taskChatAgentNodeID).First(node).Error)
	config := node.Configuration.Data()
	config["credentials"] = map[string]any{"source": "integration", "integration": map[string]any{"name": "old-account"}}
	config["llmProvider"] = "old-provider"
	require.NoError(t, db.Model(node).Update("configuration", datatypes.NewJSONType(config)).Error)

	_, err = ensureTaskChatCanvas(ctx, deps, db, factory)
	require.NoError(t, err)
	require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvasID, taskChatAgentNodeID).First(node).Error)
	raw, err := json.Marshal(node.Configuration.Data())
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "old-account")
	assert.NotContains(t, string(raw), "old-provider")
}
