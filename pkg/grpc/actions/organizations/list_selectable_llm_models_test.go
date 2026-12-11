package organizations

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
)

func Test__ListSelectableLLMModels(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.Conn()
	t.Cleanup(func() {
		_ = database.Conn().Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationBYOKModelAllowlist{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationHostedModelAllowlist{})
	})
	saveEmptyHostedModelSelections(t, db, r.Organization.ID)

	resp, err := ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{})
	require.NoError(t, err)
	assert.Empty(t, resp.Models)

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{
		"claude-sonnet-4-6",
	})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{
		"claude-sonnet-4-6",
	})
	require.NoError(t, err)

	resp, err = ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Models, 2)
	assert.Equal(t, "byok::anthropic::claude-sonnet-4-6", resp.Models[0].Key)
	assert.Equal(t, "Your keys", resp.Models[0].Source.Name)
	assert.Equal(t, "hosted::anthropic::claude-sonnet-4-6", resp.Models[1].Key)
	assert.Equal(t, "SuperPlane", resp.Models[1].Source.Name)
	assert.Equal(t, "anthropic/claude-sonnet-4-6", resp.Models[1].Label)
	assert.Equal(t, "claude-sonnet-4-6", resp.Models[1].PortableId)

	_, err = ListSelectableLLMModels(context.Background(), r.Registry, "not-a-uuid", &pb.ListSelectableLLMModelsRequest{})
	require.Error(t, err)

	_, err = ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{
		FactoryId: "not-a-uuid",
	})
	require.Error(t, err)

	_, err = ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{
		FactoryId: uuid.NewString(),
	})
	require.Error(t, err)
}

func Test__ListSelectableLLMModels__EnablesConnectedKeyModelsByDefault(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.Conn()
	t.Cleanup(func() {
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationBYOKModelAllowlist{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationHostedModelAllowlist{})
	})
	saveEmptyHostedModelSelections(t, db, r.Organization.ID)

	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "openai", support.RandomName("openai"), map[string]any{})
	require.NoError(t, err)
	require.NoError(t, db.Model(integration).Update("state", models.IntegrationStateReady).Error)
	r.Registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
			return []core.IntegrationResource{{ID: "gpt-5"}, {ID: "gpt-4.1"}}, nil
		},
	})

	resp, err := ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{})
	require.NoError(t, err)
	keys := make([]string, 0, len(resp.Models))
	for _, model := range resp.Models {
		keys = append(keys, model.Key)
	}
	assert.ElementsMatch(t, []string{"byok::openai::gpt-5", "byok::openai::gpt-4.1"}, keys)

	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	resp, err = ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{})
	require.NoError(t, err)
	assert.Empty(t, resp.Models)
}

func saveEmptyHostedModelSelections(t *testing.T, db *gorm.DB, orgID uuid.UUID) {
	t.Helper()
	for _, provider := range models.KnownHostedLLMProviders() {
		_, err := models.UpsertOrganizationHostedModelAllowlist(db, orgID, provider, datatypes.JSONSlice[string]{})
		require.NoError(t, err)
	}
}

func Test__ListSelectableLLMModels__UsesClaudeSubscriptionCatalog(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	subscription, provider := true, string(models.SubscriptionProviderClaude)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &subscription, MemberSubscriptionProvider: &provider,
	}))

	now := time.Now()
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, now)
	require.NoError(t, err)
	taskID := uuid.New()
	_, err = connection.BeginLogin(db, taskID, now)
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, taskID, connection.LoginGeneration, []byte("token-ciphertext"), "", now))
	require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{
		{ID: "default", DisplayName: "Claude Sonnet 5 (default)", ResolvedModel: "claude-sonnet-5", SupportedEffortLevels: &[]string{"low", "medium"}},
		{ID: "fable", DisplayName: "Claude Fable 5.2", ResolvedModel: "claude-fable-5-2", SupportedEffortLevels: &[]string{"high", "xhigh", "max"}},
		{ID: "sonnet", DisplayName: "Claude Sonnet 5", ResolvedModel: "claude-sonnet-5"},
		{ID: "haiku", DisplayName: "Claude Haiku 5", ResolvedModel: "claude-haiku-5", SupportedEffortLevels: &[]string{}},
	}, now))
	request := &pb.ListSelectableLLMModelsRequest{FactoryId: factory.ID.String()}
	response, err := ListSelectableLLMModels(ctx, r.Registry, r.Organization.ID.String(), request)
	require.NoError(t, err)
	assert.Equal(t, []string{"low", "medium"}, response.GetDefaultThinking().GetSupportedEffortLevels())
	listed := map[string]*pb.SelectableLLMModel{}
	for _, model := range response.Models {
		listed[model.GetKey()] = model
	}
	assert.NotContains(t, listed, "default")
	assert.Nil(t, listed["sonnet"].GetThinking())
	require.NotNil(t, listed["haiku"].GetThinking())
	assert.Empty(t, listed["haiku"].GetThinking().GetSupportedEffortLevels())

	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID,
		models.UsageProviderAnthropic, models.UsageFundingSourceSubscription, []string{"fable"}, &inherit)
	require.NoError(t, err)

	response, err = ListSelectableLLMModels(ctx, r.Registry, r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.Len(t, response.Models, 1)
	model := response.Models[0]
	assert.Equal(t, "fable", model.GetKey())
	assert.Equal(t, "fable", model.GetModel().GetId())
	assert.Equal(t, "Claude Fable 5.2", model.GetModel().GetName())
	assert.Equal(t, "Claude Fable 5.2", model.GetLabel())
	assert.Equal(t, []string{"high", "xhigh", "max"}, model.GetThinking().GetSupportedEffortLevels())
	assert.Equal(t, []string{"high", "xhigh", "max"}, response.GetDefaultThinking().GetSupportedEffortLevels())
}
