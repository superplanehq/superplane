package models_test

import (
	"github.com/superplanehq/superplane/pkg/features"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func Test__OrganizationBYOKModelAllowlist(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.Conn()

	empty, err := models.FindOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic)
	require.NoError(t, err)
	assert.Empty(t, empty.AllowedModels)

	exists, err := models.OrganizationBYOKModelAllowlistExists(db, r.Organization.ID, models.UsageProviderAnthropic)
	require.NoError(t, err)
	assert.False(t, exists)

	saved, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{
		"claude-sonnet-4-6",
		"claude-opus-4-6",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-sonnet-4-6", "claude-opus-4-6"}, []string(saved.AllowedModels))

	exists, err = models.OrganizationBYOKModelAllowlistExists(db, r.Organization.ID, models.UsageProviderAnthropic)
	require.NoError(t, err)
	assert.True(t, exists)

	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	exists, err = models.OrganizationBYOKModelAllowlistExists(db, r.Organization.ID, models.UsageProviderAnthropic)
	require.NoError(t, err)
	assert.True(t, exists)

	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{
		"claude-sonnet-4-6",
		"claude-sonnet-4-6",
	})
	require.Error(t, err)
}

func Test__ResolveSelectableLLMModels(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.Conn()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = database.Conn().Where("provider = ?", models.UsageProviderOpenRouter).Delete(&models.HostedLLMProvider{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationBYOKModelAllowlist{})
		_ = database.Conn().Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationHostedModelAllowlist{})
		_ = database.Conn().Where("factory_id = ?", factory.ID).Delete(&models.FactoryLLMModelAllowlist{})
	})

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		ManagementKey: []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6"},
	})
	require.NoError(t, err)

	hosted, err := models.ResolveSelectableLLMModels(db, r.Organization.ID, &factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-sonnet-4-6", "claude-opus-4-6"}, hosted)

	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, datatypes.JSONSlice[string]{
		"claude-sonnet-4-6",
		"ignored-model",
	})
	require.Error(t, err)

	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, datatypes.JSONSlice[string]{
		"claude-sonnet-4-6",
	})
	require.NoError(t, err)

	hosted, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, &factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-sonnet-4-6"}, hosted)

	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenRouter, datatypes.JSONSlice[string]{"claude-opus-4-6"})
	require.NoError(t, err)
	hosted, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, &factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted)
	require.NoError(t, err)
	assert.Empty(t, hosted)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6"})
	require.NoError(t, err, "saved IDs that the parent no longer offers stay while new available IDs are added")
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6", "new-model"})
	require.ErrorIs(t, err, models.ErrModelNotInParentList)

	otherFactory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	for _, factoryID := range []*uuid.UUID{nil, &factory.ID, &otherFactory.ID} {
		allowed, err := models.ModelIsSelectable(db, r.Organization.ID, factoryID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, "claude-sonnet-4-6")
		require.NoError(t, err)
		assert.False(t, allowed)
	}

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider: models.UsageProviderOpenRouter, Enabled: true, APIKey: []byte("encrypted"), ManagementKey: []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6", "new-model"},
	})
	require.NoError(t, err)
	hosted, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, nil, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-opus-4-6"}, hosted)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenRouter, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	hosted, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, nil, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted)
	require.NoError(t, err)
	assert.Empty(t, hosted)

	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{
		"gpt-4.1",
		"gpt-4o",
	})
	require.NoError(t, err)

	byok, err := models.ResolveSelectableLLMModels(db, r.Organization.ID, nil, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK)
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4.1", "gpt-4o"}, byok)

	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK, nil)
	require.NoError(t, err)

	byok, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, &factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK)
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4.1", "gpt-4o"}, byok)

	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	used := 0.0
	duration := int64(300)
	reset := time.Now().Add(time.Hour).Unix()
	limits := []models.CodexUsageLimit{{LimitID: "codex", Primary: &models.CodexUsageWindow{UsedPercent: &used, WindowDurationMins: &duration, ResetsAt: &reset}}}
	require.NoError(t, connection.StoreUsage(db, limits, []models.CodexModel{{Model: "gpt-5.4"}}, time.Now()))
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	byok, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, &factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK)
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4.1", "gpt-4o"}, byok)
	allowedSubscriptionModel, err := models.RunnerAcceptsModel(db, r.Organization.ID, &factory.ID, "runnerCodex", map[string]any{"credentials": map[string]any{"source": "integration"}}, "gpt-5.4")
	require.NoError(t, err)
	assert.False(t, allowedSubscriptionModel)
	allowedSubscriptionModel, err = models.RunnerAcceptsModel(db, r.Organization.ID, &factory.ID, "runnerCodex", map[string]any{"credentials": map[string]any{"source": "subscription"}}, "gpt-5.4", r.User)
	require.NoError(t, err)
	assert.True(t, allowedSubscriptionModel)
	byok, err = models.ResolveSelectableLLMModels(db, r.Organization.ID, &otherFactory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK)
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4.1", "gpt-4o"}, byok)

	allowed, err := models.ModelIsSelectable(db, r.Organization.ID, &factory.ID, models.UsageProviderAnthropic, models.UsageFundingSourceHosted, "claude-opus-4-6")
	require.NoError(t, err)
	assert.False(t, allowed)

	allowed, err = models.ModelIsSelectable(db, r.Organization.ID, &factory.ID, models.UsageProviderAnthropic, models.UsageFundingSourceHosted, "")
	require.NoError(t, err)
	assert.False(t, allowed)
}

func Test__OrganizationHostedModelAllowlist__RemovedWhenOrganizationIsDeleted(t *testing.T) {
	db := database.Conn()
	organization, err := models.CreateOrganizationInTransaction(db, support.RandomName("org"), "")
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Exec("DELETE FROM organization_hosted_model_allowlists WHERE organization_id = ?", organization.ID)
		_ = db.Exec("DELETE FROM organization_invite_links WHERE organization_id = ?", organization.ID)
		_ = db.Exec("DELETE FROM organization_billing_plans WHERE organization_id = ?", organization.ID)
		_ = db.Unscoped().Delete(organization)
	})

	_, err = models.UpsertOrganizationHostedModelAllowlist(db, organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-opus-4-6"})
	require.NoError(t, err)

	require.NoError(t, db.Exec("DELETE FROM organization_invite_links WHERE organization_id = ?", organization.ID).Error)
	require.NoError(t, db.Exec("DELETE FROM organization_billing_plans WHERE organization_id = ?", organization.ID).Error)
	require.NoError(t, db.Unscoped().Delete(organization).Error)

	row, err := models.FindOrganizationHostedModelAllowlist(db, organization.ID, models.UsageProviderAnthropic)
	require.NoError(t, err)
	assert.Nil(t, row)
}

func Test__FactoryLLMModelPolicy__InheritanceAndExplicitEmpty(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	otherFactory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	parent := []string{"native-default", "native-model"}
	for _, scenario := range []struct {
		name            string
		selected        []string
		inherit         *bool
		want            []string
		wantInheritance bool
	}{
		{name: "legacy empty inherits", want: parent, wantInheritance: true},
		{name: "legacy selection restricts", selected: []string{"native-model"}, want: []string{"native-model"}},
		{name: "explicit empty disables", inherit: boolPointer(false), want: []string{}},
		{name: "explicit selection restricts", inherit: boolPointer(false), selected: []string{"native-model"}, want: []string{"native-model"}},
		{name: "explicit inheritance restores catalog", inherit: boolPointer(true), want: parent, wantInheritance: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			saved, err := models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, datatypes.JSONSlice[string](scenario.selected), scenario.inherit)
			require.NoError(t, err)
			assert.Equal(t, scenario.wantInheritance, saved.InheritsParent())
			assert.Equal(t, scenario.inherit, saved.InheritParent)
			resolved, err := models.ApplyFactoryLLMModelPolicy(db, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, parent)
			require.NoError(t, err)
			assert.Equal(t, scenario.want, resolved)
			other, err := models.ApplyFactoryLLMModelPolicy(db, otherFactory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, parent)
			require.NoError(t, err)
			assert.Equal(t, parent, other)
			byok, err := models.ApplyFactoryLLMModelPolicy(db, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceBYOK, parent)
			require.NoError(t, err)
			assert.Equal(t, parent, byok)
		})
	}

	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, datatypes.JSONSlice[string]{"native-model"}, boolPointer(true))
	require.ErrorIs(t, err, models.ErrInheritedModelSelection)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceSubscription, nil, boolPointer(false))
	require.Error(t, err)
}

func TestFactoryLLMAllowlistRejectsCursorOutsideSubscriptions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	for _, source := range []string{models.UsageFundingSourceHosted, models.UsageFundingSourceBYOK} {
		_, err := models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderCursor, source, nil)
		require.Error(t, err)
		_, err = models.ParseSelectableLLMModelKey(source + "::cursor::native-model")
		require.Error(t, err)
	}
	parsed, err := models.ParseSelectableLLMModelKey("subscription::cursor::openai/gpt-5")
	require.NoError(t, err)
	require.Equal(t, "openai/gpt-5", parsed.Model.ID)
	portable, err := models.PortableAutomationModelID(parsed.Key, "cursor")
	require.NoError(t, err)
	require.Equal(t, "openai/gpt-5", portable)
	portable, err = models.PortableAutomationModelID(parsed.Model.ID, "cursor")
	require.NoError(t, err)
	require.Equal(t, "openai/gpt-5", portable)
}

func Test__CompactModelIDs(t *testing.T) {
	assert.Equal(t, []string{"gpt-4o", "gpt-4.1"}, models.CompactModelIDs([]string{" gpt-4o ", "", "gpt-4o", "gpt-4.1"}))
}

func Test__IntersectModelIDs(t *testing.T) {
	assert.Equal(t, []string{"b"}, models.IntersectModelIDs([]string{"a", "b", "c"}, []string{"gone", "b", "b", ""}))
}

func Test__BYOKIntegrationAppName(t *testing.T) {
	name, err := models.BYOKIntegrationAppName(models.UsageProviderAnthropic)
	require.NoError(t, err)
	assert.Equal(t, "claude", name)

	name, err = models.BYOKIntegrationAppName(models.UsageProviderCustom)
	require.NoError(t, err)
	assert.Equal(t, models.CustomLLMAppName, name)
}
