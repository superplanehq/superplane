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
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
)

func TestSelectableCursorModelsUsesSavedOwnerAndWorkspacePolicy(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	caller := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	owner := support.CreateUser(t, r, orgID)
	factory, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Choose a model", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	request := &pb.ListSelectableLLMModelsRequest{Provider: "cursor", FundingSource: "subscription", FactoryId: factory.ID.String(), OrderId: order.ID.String()}
	list := func(req *pb.ListSelectableLLMModelsRequest) *pb.ListSelectableLLMModelsResponse {
		t.Helper()
		result, err := ListSelectableLLMModels(caller, nil, orgID.String(), req)
		require.NoError(t, err)
		return result
	}
	resolve := func(explicit string) (string, error) {
		return models.ResolveFactoryCursorSubscriptionModel(db, factory, r.User, order.ID.String(), explicit)
	}
	connect := func(user uuid.UUID) *models.CursorConnection {
		t.Helper()
		attempt, started, err := models.BeginCursorLogin(db, orgID, user, time.Now())
		require.NoError(t, err)
		require.True(t, started)
		require.NoError(t, attempt.CompleteLogin(db, []byte("fixture-ciphertext"), time.Now().Add(time.Hour), time.Now()))
		return attempt
	}
	save := func(user uuid.UUID, catalog []cursor.Model) {
		t.Helper()
		claim, admitted, err := models.ClaimCursorCatalogRefresh(db, orgID, user)
		require.NoError(t, err)
		require.True(t, admitted)
		require.NoError(t, claim.FinishCatalogRefresh(db, catalog, nil))
	}
	connect(r.User)
	ownerConnection := connect(owner.ID)
	assert.Equal(t, "owner_refresh_required", list(request).CatalogStatus)
	assert.Equal(t, "refresh_required", list(&pb.ListSelectableLLMModelsRequest{Provider: "cursor", FundingSource: "subscription"}).CatalogStatus)
	_, err = resolve("")
	require.ErrorIs(t, err, models.ErrCursorCatalogRefreshRequired)
	_, err = resolve("gpt-shared")
	require.ErrorIs(t, err, models.ErrCursorCatalogRefreshRequired)
	save(r.User, []cursor.Model{{ID: "caller-only", Name: "Caller"}, {ID: "gpt-shared", Name: "Shared"}})
	save(owner.ID, []cursor.Model{{ID: "gpt-shared", Name: "Shared"}, {ID: "owner-only", Name: "Owner", Default: true}})
	require.NoError(t, db.Model(ownerConnection).UpdateColumn("catalog_observed_at", time.Now().Add(-24*time.Hour)).Error)
	assert.Empty(t, list(&pb.ListSelectableLLMModelsRequest{Provider: "cursor", FundingSource: "subscription"}).EffectiveDefaultModelId)
	result := list(request)
	require.Len(t, result.Models, 2)
	assert.Equal(t, "subscription::cursor::gpt-shared", result.Models[0].Key)
	assert.Equal(t, "Grok Build", result.Models[0].GetProvider().GetName())
	assert.Equal(t, "Grok Build subscription", result.Models[0].GetSource().GetName())
	assert.Equal(t, "gpt-shared", result.Models[0].PortableId)
	assert.Equal(t, "Owner", result.Models[1].Label)
	assert.Equal(t, "owner-only", result.EffectiveDefaultModelId)
	defaultID, err := resolve("")
	require.NoError(t, err)
	assert.Equal(t, "owner-only", defaultID)
	explicit, err := resolve("gpt-shared")
	require.NoError(t, err)
	assert.Equal(t, "gpt-shared", explicit)
	_, err = resolve("caller-only")
	require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)

	otherWorkspace, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	request.FactoryId = otherWorkspace.ID.String()
	_, err = ListSelectableLLMModels(caller, nil, orgID.String(), request)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	request.FactoryId = factory.ID.String()
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, orgID, factory.ID, "cursor", "subscription", []string{"gpt-shared"}, &inherit)
	require.NoError(t, err)
	assert.Empty(t, list(request).EffectiveDefaultModelId)
	_, err = resolve("")
	require.ErrorIs(t, err, models.ErrCursorModelChoiceRequired)
	explicit, err = resolve("gpt-shared")
	require.NoError(t, err)
	assert.Equal(t, "gpt-shared", explicit)
	_, err = resolve("owner-only")
	require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, orgID, factory.ID, "cursor", "subscription", nil, &inherit)
	require.NoError(t, err)
	assert.Empty(t, list(request).EffectiveDefaultModelId)
	_, err = resolve("")
	require.ErrorIs(t, err, models.ErrCursorModelChoiceRequired)
	inherit = true
	_, err = models.UpsertFactoryLLMModelAllowlist(db, orgID, factory.ID, "cursor", "subscription", nil, &inherit)
	require.NoError(t, err)
	assert.Equal(t, "owner-only", list(request).EffectiveDefaultModelId)

	// An old API can replace a credential without clearing catalog columns.
	require.NoError(t, db.Model(ownerConnection).UpdateColumn("credential_ciphertext", []byte("replacement")).Error)
	assert.Equal(t, "owner_refresh_required", list(request).CatalogStatus)
	_, err = resolve("owner-only")
	require.ErrorIs(t, err, models.ErrCursorCatalogRefreshRequired)
	save(owner.ID, []cursor.Model{{ID: "gpt-shared", Name: "Shared", Default: true}})
	explicit, err = resolve("owner-only")
	require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)
	assert.Empty(t, explicit, "a successful refresh must not substitute another model")
	save(owner.ID, []cursor.Model{})
	result = list(request)
	assert.Equal(t, "ready", result.CatalogStatus)
	assert.Empty(t, result.Models)
	save(owner.ID, []cursor.Model{{ID: "gpt-shared"}})
	assert.Empty(t, list(request).EffectiveDefaultModelId)
	account, err := models.FindAccountByID(owner.AccountID.String())
	require.NoError(t, err)
	require.NoError(t, account.Block(db, time.Now()))
	assert.Equal(t, "unavailable", list(request).CatalogStatus)
	_, err = resolve("gpt-shared")
	require.ErrorIs(t, err, models.ErrCursorModelChoiceRequired)
	require.NoError(t, order.ReplaceAssignees(db, nil))
	assert.Equal(t, "unavailable", list(request).CatalogStatus)
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{r.User, owner.ID}))
	assert.Empty(t, list(request).Models)
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{r.User}))
	assert.Empty(t, list(request).EffectiveDefaultModelId)
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(orgID, features.FeatureCursor))
	assert.Equal(t, "unavailable", list(request).CatalogStatus)
	_, err = resolve("caller-only")
	require.ErrorIs(t, err, models.ErrCursorModelChoiceRequired)
}

func TestSharedCursorCatalogRequiresItsOwnerToRefresh(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	owner := support.CreateUser(t, r, orgID)
	factory, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	subscription, provider, ownerID := true, string(models.SubscriptionProviderCursor), owner.ID.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &subscription, MemberSubscriptionProvider: &provider, CodexDefaultOwnerID: &ownerID,
	}))
	connection, started, err := models.BeginCursorLogin(db, orgID, owner.ID, time.Now())
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, connection.CompleteLogin(db, []byte("fixture"), time.Now().Add(time.Hour), time.Now()))
	for member, status := range map[uuid.UUID]string{r.User: "owner_refresh_required", owner.ID: "refresh_required"} {
		ctx := authentication.SetUserIdInMetadata(t.Context(), member.String())
		listed, err := ListSelectableLLMModels(ctx, nil, orgID.String(), &pb.ListSelectableLLMModelsRequest{FactoryId: factory.ID.String()})
		require.NoError(t, err)
		require.Equal(t, status, listed.CatalogStatus)
	}
}

func Test__ListSelectableLLMModels(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.Conn()
	t.Cleanup(func() {
		_ = database.Conn().Where("provider = ?", models.UsageProviderOpenRouter).Delete(&models.HostedLLMProvider{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationBYOKModelAllowlist{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationHostedModelAllowlist{})
	})
	saveEmptyHostedModelSelections(t, db, r.Organization.ID)

	resp, err := ListSelectableLLMModels(context.Background(), r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{})
	require.NoError(t, err)
	assert.Empty(t, resp.Models)

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		ManagementKey: []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"anthropic/claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenRouter, datatypes.JSONSlice[string]{
		"anthropic/claude-sonnet-4-6",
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
	assert.Equal(t, "hosted::openrouter::anthropic/claude-sonnet-4-6", resp.Models[1].Key)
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
