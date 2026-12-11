package models_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestPortableAutomationModelID(t *testing.T) {
	for _, test := range []struct {
		value, provider, portable string
	}{
		{"gpt-6.2-sol", "", "gpt-6.2-sol"},
		{"hosted::openrouter::openai/gpt-6.2-sol", "", "gpt-6.2-sol"},
		{"openai::gpt-6.2-sol", "", "gpt-6.2-sol"},
		{"byok::openrouter::anthropic/claude-sonnet-4.6", "", "claude-sonnet-4-6"},
		{"anthropic/claude-opus-4.6", "openrouter", "claude-opus-4-6"},
		{"hosted::openrouter::anthropic/claude-opus-5.5", "", "claude-opus-5-5"},
		{"other-vendor/gpt-6.2-sol", "openrouter", "other-vendor/gpt-6.2-sol"},
		{"moonshotai/kimi-k2.6", "openrouter", "moonshotai/kimi-k2.6"},
		{"custom/gpt-6.2-sol", "custom", "custom/gpt-6.2-sol"},
		{"vendor/model::instruct", "custom", "vendor/model::instruct"},
		{"byok::custom::vendor/model::instruct", "custom", "vendor/model::instruct"},
		{"openai/gpt-6.2-sol", "custom", "gpt-6.2-sol"},
		{"", "openai", ""},
	} {
		t.Run(test.value, func(t *testing.T) {
			portable, err := models.PortableAutomationModelID(test.value, test.provider)
			require.NoError(t, err)
			assert.Equal(t, test.portable, portable)
		})
	}
	_, err := models.PortableAutomationModelID("hosted::openai::", "")
	require.Error(t, err)
}

func TestRequestedAutomationModelPreservesInheritanceAndReadsLegacyNodes(t *testing.T) {
	configuration := map[string]any{"model": "hosted::openrouter::openai/gpt-6.2-sol"}
	requested, err := models.RequestedAutomationModel(models.SuperPlaneRunnerComponent, configuration)
	require.NoError(t, err)
	assert.Equal(t, "gpt-6.2-sol", requested)

	configuration[models.AutomationRequestedModelKey] = ""
	requested, err = models.RequestedAutomationModel(models.SuperPlaneRunnerComponent, configuration)
	require.NoError(t, err)
	assert.Empty(t, requested)
}

func TestResolveAutomationModelUsesCurrentHostedRoute(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.WithContext(context.Background()).Where("provider IN ?", models.KnownHostedLLMProviders()).Delete(&models.HostedLLMProvider{}).Error)
	})
	for _, provider := range []models.HostedLLMProvider{
		{Provider: models.UsageProviderOpenAI, Enabled: true, APIKey: []byte("key"), AllowedModels: []string{"gpt-6.2-sol"}},
		{Provider: models.UsageProviderOpenRouter, Enabled: true, APIKey: []byte("key"), ManagementKey: []byte("key"), AllowedModels: []string{"openai/gpt-6.2-sol", "other-vendor/gpt-6.2-sol"}},
		{Provider: models.UsageProviderAnthropic, Enabled: true, APIKey: []byte("key"), AllowedModels: []string{"claude-sonnet-4-6"}},
	} {
		_, err := models.UpsertHostedLLMProvider(db, provider)
		require.NoError(t, err)
	}
	setDefault := func(provider, model string) {
		_, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{DefaultHostedProvider: &provider, DefaultHostedModel: &model})
		require.NoError(t, err)
	}
	setDefault(models.UsageProviderOpenRouter, "openai/gpt-6.2-sol")
	resolve := func(requested string) (models.AutomationModelRoute, error) {
		return models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, uuid.Nil, models.SuperPlaneRunnerComponent, nil, requested)
	}
	first, err := resolve("hosted::openai::gpt-6.2-sol")
	require.NoError(t, err)
	assert.Equal(t, models.AutomationModelRoute{Provider: "openrouter", Model: "openai/gpt-6.2-sol", FundingSource: "hosted"}, first)
	setDefault(models.UsageProviderOpenAI, "gpt-6.2-sol")
	second, err := resolve("gpt-6.2-sol")
	require.NoError(t, err)
	assert.Equal(t, models.AutomationModelRoute{Provider: "openai", Model: "gpt-6.2-sol", FundingSource: "hosted"}, second)
	assert.Equal(t, "openrouter", first.Provider)

	setDefault(models.UsageProviderAnthropic, "claude-sonnet-4-6")
	_, err = resolve("gpt-6.2-sol")
	assert.ErrorIs(t, err, models.ErrAutomationModelAmbiguous)
	qualified, err := resolve("other-vendor/gpt-6.2-sol")
	require.NoError(t, err)
	assert.Equal(t, "other-vendor/gpt-6.2-sol", qualified.Model)
	_, err = resolve("missing-model")
	assert.ErrorIs(t, err, models.ErrAutomationModelUnavailable)

	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceHosted, datatypes.JSONSlice[string]{}, &inherit)
	require.NoError(t, err)
	sole, err := resolve("gpt-6.2-sol")
	require.NoError(t, err)
	assert.Equal(t, "openrouter", sole.Provider)
	inherited, err := resolve("")
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", inherited.Model)
}

func TestResolveAutomationModelMatchesBYOKNativeCatalog(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	for _, test := range []struct {
		component, provider, requested, native string
	}{
		{"runnerCodex", "openai", "gpt-6.2-sol", "gpt-6.2-sol"},
		{"runnerOpenRouter", "openrouter", "gpt-6.2-sol", "openai/gpt-6.2-sol"},
		{"runnerClaudeCode", "anthropic", "claude-sonnet-4.6", "claude-sonnet-4-6"},
		{"runnerClaudeCode", "anthropic", "claude-opus-5.5", "claude-opus-5-5"},
		{"runnerOpenRouter", "openrouter", "claude-opus-5-5", "anthropic/claude-opus-5.5"},
		{"runnerClaudeCode", "anthropic", "sonnet", "claude-sonnet-4-6"},
		{"runnerOpenRouter", "openrouter", "anthropic/sonnet", "anthropic/claude-sonnet-4.6"},
		{"runnerClaudeCode", "anthropic", "sonnet", "sonnet"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, test.provider, []string{test.native})
			require.NoError(t, err)
			configuration := map[string]any{"credentials": map[string]any{"source": "integration"}}
			portable, err := models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, uuid.Nil, test.component, configuration, test.requested)
			require.NoError(t, err)
			legacy, err := models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, uuid.Nil, test.component, configuration, "hosted::"+test.provider+"::"+test.native)
			require.NoError(t, err)
			assert.Equal(t, portable, legacy)
			assert.Equal(t, models.AutomationModelRoute{Provider: test.provider, Model: test.native, FundingSource: "byok"}, portable)
			_, err = models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, uuid.Nil, test.component, configuration, "missing-model")
			assert.ErrorIs(t, err, models.ErrAutomationModelUnavailable)
		})
	}
	t.Run("family aliases keep vendor identity", func(t *testing.T) {
		configuration := map[string]any{"credentials": map[string]any{"source": "integration"}}
		for _, test := range []struct {
			requested string
			catalog   []string
		}{
			{"sonnet", []string{"other-vendor/claude-sonnet-9"}},
			{"other-vendor/sonnet", []string{"anthropic/claude-sonnet-4.6"}},
		} {
			_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, "openrouter", test.catalog)
			require.NoError(t, err)
			_, err = models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, uuid.Nil, "runnerOpenRouter", configuration, test.requested)
			assert.ErrorIs(t, err, models.ErrAutomationModelUnavailable)
		}
	})
}

func TestResolveAutomationModelUsesTheSubscriptionOwnerCatalog(t *testing.T) {
	db, connection, _, _ := newReadyCodexConnection(t)
	factoryID := support.CodexWorkspaceID(t, db, connection.OrganizationID)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "gpt-6.2-sol", IsDefault: true}}, time.Now()))
	configuration := map[string]any{"credentials": map[string]any{"source": "subscription"}}
	resolve := func(ownerID uuid.UUID, requested string) (models.AutomationModelRoute, error) {
		return models.ResolveAutomationModel(db, connection.OrganizationID, &factoryID, ownerID, "runnerCodex", configuration, requested)
	}
	explicit, err := resolve(connection.OwnerUserID, "hosted::openrouter::openai/gpt-6.2-sol")
	require.NoError(t, err)
	assert.Equal(t, models.AutomationModelRoute{Provider: "openai", Model: "gpt-6.2-sol", FundingSource: "subscription"}, explicit)
	_, err = resolve(uuid.New(), "gpt-6.2-sol")
	assert.ErrorIs(t, err, models.ErrAutomationModelUnavailable)
	_, err = resolve(connection.OwnerUserID, "gpt-unavailable")
	assert.ErrorIs(t, err, models.ErrAutomationModelUnavailable)
	inherited, err := resolve(connection.OwnerUserID, "")
	require.NoError(t, err)
	assert.Empty(t, inherited.Model)
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, connection.OrganizationID, factoryID, "openai", "subscription", []string{}, &inherit)
	require.NoError(t, err)
	_, err = resolve(connection.OwnerUserID, "gpt-6.2-sol")
	assert.ErrorIs(t, err, models.ErrAutomationModelUnavailable)
}

func TestResolveAutomationModelPreservesInheritedBYOKDefaults(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	for _, scenario := range []struct {
		name, component, provider, cached, want string
		catalog                                 []string
	}{
		{"configured default precedes alphabetic fallback", "runnerCodex", "openai", "gpt-5", "gpt-5", []string{"gpt-4.1", "gpt-5"}},
		{"retired default uses permitted fallback", "runnerCodex", "openai", "retired-model", "gpt-4.1", []string{"gpt-4.1", "gpt-5"}},
		{"no cached default keeps existing fallback", "runnerCodex", "openai", "", "gpt-4.1", []string{"gpt-4.1", "gpt-5"}},
		{"provider spelling keeps the selected identity", "runnerClaudeCode", "anthropic", "claude-opus-5.5", "claude-opus-5-5", []string{"claude-haiku-4-5", "claude-opus-5-5"}},
		{"legacy route keeps the selected identity", "runnerOpenRouter", "openrouter", "hosted::openrouter::openai/gpt-6.2-sol", "openai/gpt-6.2-sol", []string{"anthropic/claude-haiku-4-5", "openai/gpt-6.2-sol"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, scenario.provider, scenario.catalog)
			require.NoError(t, err)
			configuration := map[string]any{"model": scenario.cached, "credentials": map[string]any{"source": "integration"}}
			route, err := models.ResolveAutomationModel(db, r.Organization.ID, &factory.ID, uuid.Nil, scenario.component, configuration, "")
			require.NoError(t, err)
			assert.Equal(t, models.AutomationModelRoute{Provider: scenario.provider, Model: scenario.want, FundingSource: models.UsageFundingSourceBYOK}, route)
			assert.Equal(t, scenario.cached, configuration["model"])
		})
	}
}
