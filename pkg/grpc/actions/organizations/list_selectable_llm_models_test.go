package organizations

import (
	"context"
	"github.com/superplanehq/superplane/pkg/features"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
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

type cursorModelCatalogTransport func(*http.Request) (*http.Response, error)

func (transport cursorModelCatalogTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestSelectableCursorModelsUseTheRequestedHarnessAndTaskOwner(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	crypto.SetProcessEncryptor(r.Encryptor)
	t.Cleanup(func() { crypto.SetProcessEncryptor(nil) })
	previous := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = previous })
	http.DefaultClient.Transport = cursorModelCatalogTransport(func(request *http.Request) (*http.Response, error) {
		key, _, _ := request.BasicAuth()
		catalogs := map[string]string{
			"caller-key": `{"items":[{"id":"caller-model","displayName":"Caller model"}]}`,
			"owner-key":  `{"items":[{"id":"owner-model","displayName":"Owner model"}]}`,
		}
		catalog, ok := catalogs[key]
		require.True(t, ok, "unexpected Cursor account key")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(catalog)), Header: http.Header{}}, nil
	})
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("hosted"), "", "")
	require.NoError(t, err)
	require.False(t, factory.OnboardingConfigValue().UsesCursorSubscription())
	owner := models.User{OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: "Task owner"}
	require.NoError(t, db.Create(&owner).Error)
	for userID, key := range map[uuid.UUID]string{r.User: "caller-key", owner.ID: "owner-key"} {
		pending, _, err := models.BeginCursorLogin(db, r.Organization.ID, userID)
		require.NoError(t, err)
		require.NoError(t, pending.Complete(db, r.Encryptor, key, time.Now().Add(time.Hour)))
	}
	order, err := factory.CreateWorkOrder(db, "Owned task", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	for _, test := range []struct {
		name, orderID, modelID, modelName string
	}{
		{name: "caller in hosted workspace", modelID: "caller-model", modelName: "Caller model"},
		{name: "assigned task owner", orderID: order.ID.String(), modelID: "owner-model", modelName: "Owner model"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := ListSelectableLLMModels(ctx, r.Registry, r.Organization.ID.String(), &pb.ListSelectableLLMModelsRequest{
				FactoryId: factory.ID.String(), Harness: "cursor", OrderId: test.orderID,
			})
			require.NoError(t, err)
			require.Len(t, response.GetModels(), 1)
			model := response.GetModels()[0]
			require.Equal(t, test.modelID, model.GetKey())
			require.Equal(t, test.modelName, model.GetModel().GetName())
			require.Equal(t, "cursor", model.GetProvider().GetId())
			require.Equal(t, "subscription", model.GetSource().GetId())
		})
	}
}

func saveEmptyHostedModelSelections(t *testing.T, db *gorm.DB, orgID uuid.UUID) {
	t.Helper()
	for _, provider := range models.KnownHostedLLMProviders() {
		_, err := models.UpsertOrganizationHostedModelAllowlist(db, orgID, provider, datatypes.JSONSlice[string]{})
		require.NoError(t, err)
	}
}
