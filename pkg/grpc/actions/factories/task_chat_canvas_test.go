package factories

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	"gorm.io/datatypes"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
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

	first, err := ensureTaskChatCanvas(t.Context(), deps, db, factory)
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, first)

	require.NoError(t, saveFactoryAssistant(db, factory, &factoryAssistantBlock{
		Instructions: "Prefer short answers.",
	}))
	second, err := ensureTaskChatCanvas(ctx, deps, db, factory)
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

func TestAssistantCanvasRepairsTheExplicitModelRequest(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	const model = "openai/gpt-5.4"
	require.NoError(t, saveFactoryAssistant(db, factory, &factoryAssistantBlock{Agent: "superplane", Model: model}))
	deps := taskChatDeps(r)
	canvasID, err := ensureTaskChatCanvas(t.Context(), deps, db, factory)
	require.NoError(t, err)
	var node models.CanvasNode
	require.NoError(t, db.First(&node, "workflow_id = ? AND node_id = ?", canvasID, taskChatAgentNodeID).Error)
	assert.Equal(t, model, node.Configuration.Data()[models.AutomationRequestedModelKey])
	legacy := node.Configuration.Data()
	legacy[models.AutomationRequestedModelKey] = ""
	require.NoError(t, db.Model(&node).Update("configuration", datatypes.NewJSONType(legacy)).Error)
	_, err = ensureTaskChatCanvas(t.Context(), deps, db, factory)
	require.NoError(t, err)
	require.NoError(t, db.First(&node, "workflow_id = ? AND node_id = ?", canvasID, taskChatAgentNodeID).Error)
	assert.Equal(t, model, node.Configuration.Data()[models.AutomationRequestedModelKey])
}

func TestCursorWorkspaceStartsChatWithASupportedAssistant(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Cursor assistant")
	enabled := true
	harness := models.FactoryOnboardingAgentHarnessCursor
	provider := string(models.SubscriptionProviderCursor)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &enabled, AgentHarness: &harness, MemberSubscriptionProvider: &provider}))
	_, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Summarize this task",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	require.NotNil(t, chat.CanvasID)
	node, err := models.FindCanvasNode(db, *chat.CanvasID, taskChatAgentNodeID)
	require.NoError(t, err)
	assert.Equal(t, models.SuperPlaneRunnerComponent, node.ComponentName())
}
