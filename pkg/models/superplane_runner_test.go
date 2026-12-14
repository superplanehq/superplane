package models_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func Test__RewriteHostedProviderRunnerToSuperPlane(t *testing.T) {
	t.Parallel()

	t.Run("rewrites hosted Claude nodes", func(t *testing.T) {
		node := models.Node{
			ID:  "agent-1",
			Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerClaudeCode"}},
			Configuration: map[string]any{
				"machineType": "e1-large-amd64",
				"model":       "sonnet",
				"credentials": map[string]any{"source": "hosted"},
				"steps":       []any{map[string]any{"name": "Prompt", "type": "prompt"}},
			},
		}

		assert.True(t, models.RewriteHostedProviderRunnerToSuperPlane(&node))
		assert.Equal(t, models.SuperPlaneRunnerComponent, node.ComponentName())
		assert.NotContains(t, node.Configuration, "credentials")
		assert.Equal(t, "hosted::anthropic::sonnet", node.Configuration["model"])
		assert.Equal(t, "e1-large-amd64", node.Configuration["machineType"])
	})

	t.Run("rewrites hosted OpenRouter nodes and drops maxTurns", func(t *testing.T) {
		node := models.Node{
			Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerOpenRouter"}},
			Configuration: map[string]any{
				"model":       "anthropic/claude-sonnet-4-6",
				"maxTurns":    64,
				"credentials": map[string]any{"source": "hosted"},
			},
		}

		assert.True(t, models.RewriteHostedProviderRunnerToSuperPlane(&node))
		assert.Equal(t, models.SuperPlaneRunnerComponent, node.ComponentName())
		assert.NotContains(t, node.Configuration, "maxTurns")
		assert.Equal(t, "hosted::openrouter::anthropic/claude-sonnet-4-6", node.Configuration["model"])
	})

	t.Run("leaves integration nodes unchanged", func(t *testing.T) {
		node := models.Node{
			Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerCodex"}},
			Configuration: map[string]any{
				"model": "gpt-5",
				"credentials": map[string]any{
					"source":      "integration",
					"integration": map[string]any{"name": "openai"},
				},
			},
		}

		assert.False(t, models.RewriteHostedProviderRunnerToSuperPlane(&node))
		assert.Equal(t, "runnerCodex", node.ComponentName())
		assert.Equal(t, "gpt-5", node.Configuration["model"])
	})

	t.Run("rewrites a slice of hosted nodes", func(t *testing.T) {
		nodes := []models.Node{
			{
				Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerClaudeCode"}},
				Configuration: map[string]any{
					"credentials": map[string]any{"source": "hosted"},
				},
			},
			{
				Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerCodex"}},
				Configuration: map[string]any{
					"credentials": map[string]any{
						"source":      "integration",
						"integration": map[string]any{"name": "openai"},
					},
				},
			},
		}
		models.RewriteHostedProviderRunnerNodes(nodes)
		assert.Equal(t, models.SuperPlaneRunnerComponent, nodes[0].ComponentName())
		assert.Equal(t, "runnerCodex", nodes[1].ComponentName())
	})

	t.Run("ignores a nil node", func(t *testing.T) {
		assert.False(t, models.RewriteHostedProviderRunnerToSuperPlane(nil))
	})
}

func Test__NormalizeDefaultHostedLLMModel(t *testing.T) {
	t.Parallel()

	empty, err := models.NormalizeDefaultHostedLLMModel("", "")
	require.NoError(t, err)
	assert.False(t, empty.IsSet())

	_, err = models.NormalizeDefaultHostedLLMModel("anthropic", "")
	assert.ErrorIs(t, err, models.ErrDefaultHostedModelIncomplete)

	got, err := models.NormalizeDefaultHostedLLMModel(" Anthropic ", " claude-sonnet-4-6 ")
	require.NoError(t, err)
	assert.Equal(t, models.DefaultHostedLLMModel{Provider: "anthropic", Model: "claude-sonnet-4-6"}, got)
}

func Test__ParseHostedLLMModelKey(t *testing.T) {
	t.Parallel()

	got, err := models.ParseHostedLLMModelKey("openrouter::anthropic/claude-sonnet-4-6")
	require.NoError(t, err)
	assert.Equal(t, models.DefaultHostedLLMModel{Provider: "openrouter", Model: "anthropic/claude-sonnet-4-6"}, got)

	got, err = models.ParseHostedLLMModelKey("hosted::anthropic::claude-sonnet-4-6")
	require.NoError(t, err)
	assert.Equal(t, models.DefaultHostedLLMModel{Provider: "anthropic", Model: "claude-sonnet-4-6"}, got)

	_, err = models.ParseHostedLLMModelKey("claude-sonnet-4-6")
	assert.ErrorIs(t, err, models.ErrDefaultHostedModelIncomplete)

	assert.Equal(t, "anthropic::claude-sonnet-4-6", models.FormatHostedLLMModelKey("anthropic", "claude-sonnet-4-6"))
}

func Test__InstallationDefaultHostedLLMModel(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	db := database.DB(t.Context())
	_ = r

	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
	})

	t.Run("rejects a default that is not on an offered allowlist", func(t *testing.T) {
		_, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
			DefaultHostedProvider: stringPtr("anthropic"),
			DefaultHostedModel:    stringPtr("claude-sonnet-4-6"),
		})
		assert.ErrorIs(t, err, models.ErrDefaultHostedModelNotOnAllowlist)
	})

	t.Run("saves a default that is on an offered allowlist", func(t *testing.T) {
		_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
			Provider:      models.UsageProviderAnthropic,
			Enabled:       true,
			APIKey:        []byte("test-hosted-key"),
			AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
		})
		require.NoError(t, err)

		saved, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
			DefaultHostedProvider: stringPtr("anthropic"),
			DefaultHostedModel:    stringPtr("claude-sonnet-4-6"),
		})
		require.NoError(t, err)
		assert.Equal(t, "anthropic", stringValue(saved.DefaultHostedProvider))
		assert.Equal(t, "claude-sonnet-4-6", stringValue(saved.DefaultHostedModel))
	})

	t.Run("rejects removing the default from an allowlist when other models remain", func(t *testing.T) {
		_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
			Provider:      models.UsageProviderAnthropic,
			Enabled:       true,
			APIKey:        []byte("test-hosted-key"),
			AllowedModels: datatypes.JSONSlice[string]{"claude-opus-4-6"},
		})
		require.NoError(t, err)
		err = models.SyncDefaultHostedLLMModelAfterProviderChange(db)
		assert.ErrorIs(t, err, models.ErrDefaultHostedModelMustBeReplaced)
	})
}

func Test__SuperPlaneRunnerReadinessMessage(t *testing.T) {
	t.Parallel()

	assert.Equal(t, models.SuperPlaneRunnerNoCreditMessage, models.SuperPlaneRunnerReadinessMessage(models.ErrSuperPlaneRunnerNoCredit))
	assert.Equal(t, models.SuperPlaneRunnerNoCreditMessage, models.SuperPlaneRunnerReadinessMessage(billingmodels.ErrHostedCreditEmpty))
	assert.Equal(t, models.SuperPlaneRunnerNoFactoryBudgetMessage, models.SuperPlaneRunnerReadinessMessage(models.ErrSuperPlaneRunnerNoFactoryBudget))
	assert.Equal(t, models.SuperPlaneRunnerNoFactoryBudgetMessage, models.SuperPlaneRunnerReadinessMessage(billingmodels.ErrFactoryHostedBudgetEmpty))
	assert.Equal(t, models.SuperPlaneRunnerNoModelMessage, models.SuperPlaneRunnerReadinessMessage(models.ErrSuperPlaneRunnerNoModel))
	assert.Equal(t, models.SuperPlaneRunnerModelNotAllowedMessage, models.SuperPlaneRunnerReadinessMessage(models.ErrSuperPlaneRunnerModelNotAllowed))
	assert.Equal(t, "organization is required for hosted LLM credit", models.SuperPlaneRunnerReadinessMessage(fmt.Errorf("organization is required for hosted LLM credit")))
}

func Test__SuperPlaneRunnerReadinessError(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())

	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
	})

	err := models.SuperPlaneRunnerReadinessError(db, r.Organization.ID, nil)
	assert.ErrorIs(t, err, models.ErrSuperPlaneRunnerNoModel)

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: stringPtr("anthropic"),
		DefaultHostedModel:    stringPtr("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	require.NoError(t, models.SuperPlaneRunnerReadinessError(db, r.Organization.ID, nil))
}

func Test__ResolveRunnableHostedLLMModel__UsesAllowedModelWhenDefaultIsExcluded(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())
	t.Cleanup(func() {
		_ = db.Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationHostedModelAllowlist{})
		_ = db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
		_ = db.Where("provider = ?", models.UsageProviderOpenAI).Delete(&models.HostedLLMProvider{})
	})

	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6"},
	})
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenAI,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"gpt-5"},
	})
	require.NoError(t, err)
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: stringPtr("anthropic"),
		DefaultHostedModel:    stringPtr("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-opus-4-6"})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{"gpt-5"})
	require.NoError(t, err)

	require.NoError(t, models.SuperPlaneRunnerReadinessError(db, r.Organization.ID, nil))
	runnable, err := models.ResolveRunnableHostedLLMModel(db, r.Organization.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, models.DefaultHostedLLMModel{Provider: "anthropic", Model: "claude-opus-4-6"}, runnable)

	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	err = models.SuperPlaneRunnerReadinessError(db, r.Organization.ID, nil)
	assert.ErrorIs(t, err, models.ErrSuperPlaneRunnerModelNotAllowed)
}

func Test__ResolveRunnableHostedLLMModel__SkipsOpenRouterWithoutProvisioningKey(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())
	t.Cleanup(func() {
		_ = db.Where("organization_id = ?", r.Organization.ID).Delete(&models.OrganizationHostedModelAllowlist{})
		_ = db.Where("provider IN ?", []string{models.UsageProviderAnthropic, models.UsageProviderOpenAI, models.UsageProviderOpenRouter}).Delete(&models.HostedLLMProvider{})
	})

	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenAI,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"gpt-5"},
	})
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"openai/gpt-4.1"},
	})
	require.NoError(t, err)
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: stringPtr("anthropic"),
		DefaultHostedModel:    stringPtr("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenRouter, datatypes.JSONSlice[string]{"openai/gpt-4.1"})
	require.NoError(t, err)

	err = models.SuperPlaneRunnerReadinessError(db, r.Organization.ID, nil)
	assert.ErrorIs(t, err, models.ErrSuperPlaneRunnerModelNotAllowed)

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		ManagementKey: []byte("test-provisioning-key"),
		AllowedModels: datatypes.JSONSlice[string]{"openai/gpt-4.1"},
	})
	require.NoError(t, err)

	require.NoError(t, models.SuperPlaneRunnerReadinessError(db, r.Organization.ID, nil))
	runnable, err := models.ResolveRunnableHostedLLMModel(db, r.Organization.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, models.DefaultHostedLLMModel{Provider: "openrouter", Model: "openai/gpt-4.1"}, runnable)

	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		AllowedModels: datatypes.JSONSlice[string]{"openai/gpt-4.1", "openai/gpt-4.1-mini"},
	})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{"gpt-5"})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationHostedModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenRouter, datatypes.JSONSlice[string]{"openai/gpt-4.1-mini"})
	require.NoError(t, err)
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: stringPtr("openrouter"),
		DefaultHostedModel:    stringPtr("openai/gpt-4.1"),
	})
	require.NoError(t, err)

	runnable, err = models.ResolveRunnableHostedLLMModel(db, r.Organization.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, models.DefaultHostedLLMModel{Provider: "openai", Model: "gpt-5"}, runnable)
}

func Test__AnnotateSuperPlaneRunnerNodes(t *testing.T) {
	restoreInstallationLLMSettings(t)
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())

	t.Run("stamps a missing instance model", func(t *testing.T) {
		nodes := []models.Node{{
			ID:  "agent-1",
			Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}},
		}}
		require.NoError(t, models.AnnotateSuperPlaneRunnerNodes(db, r.Organization.ID, nil, nodes))
		require.NotNil(t, nodes[0].ErrorMessage)
		assert.Equal(t, models.SuperPlaneRunnerNoModelMessage, *nodes[0].ErrorMessage)
	})

	t.Run("returns unexpected errors instead of painting them on the node", func(t *testing.T) {
		nodes := []models.Node{{
			Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}},
		}}
		err := models.AnnotateSuperPlaneRunnerNodes(db, uuid.Nil, nil, nodes)
		require.Error(t, err)
		assert.Nil(t, nodes[0].ErrorMessage)
	})
}

func stringPtr(value string) *string {
	return &value
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func restoreInstallationLLMSettings(t *testing.T) {
	t.Helper()
	reset := func() {
		_, err := models.UpdateInstallationLLMSettings(database.Conn(), models.InstallationLLMSettings{})
		require.NoError(t, err)
	}
	reset()
	t.Cleanup(reset)
}

func TestExplicitAutomationHostedModelReadinessDoesNotRequireDefault(t *testing.T) {
	r := support.Setup(t)
	restoreInstallationLLMSettings(t)
	db := database.DB(t.Context())
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{})
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider: models.UsageProviderOpenAI, Enabled: true, APIKey: []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"gpt-6.2-sol"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, db.WithContext(context.Background()).Where("provider = ?", models.UsageProviderOpenAI).Delete(&models.HostedLLMProvider{}).Error)
	})
	message := models.SuperPlaneRunnerNoModelMessage
	nodes := []models.Node{
		{ID: "explicit", Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}},
			Configuration: map[string]any{models.AutomationRequestedModelKey: "gpt-6.2-sol"}, ErrorMessage: &message},
		{ID: "inherited", Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}},
			Configuration: map[string]any{models.AutomationRequestedModelKey: ""}},
	}
	require.NoError(t, models.AnnotateSuperPlaneRunnerNodes(db, r.Organization.ID, &factory.ID, nodes))
	assert.Nil(t, nodes[0].ErrorMessage)
	require.NotNil(t, nodes[1].ErrorMessage)
	assert.Equal(t, models.SuperPlaneRunnerNoModelMessage, *nodes[1].ErrorMessage)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "explicit", Type: models.NodeTypeComponent, State: models.CanvasNodeStateError,
		StateReason: &message, Ref: datatypes.NewJSONType(nodes[0].Ref),
		Configuration: datatypes.NewJSONType(nodes[0].Configuration),
	}}, nil)
	require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, "explicit").Updates(map[string]any{"state": models.CanvasNodeStateError, "state_reason": message}).Error)
	node, err := models.FindCanvasNode(db, canvas.ID, "explicit")
	require.NoError(t, err)
	require.NoError(t, node.RefreshHostedBillingReadiness(db, r.Organization.ID, &factory.ID))
	assert.Equal(t, models.CanvasNodeStateReady, node.State)
	assert.Nil(t, node.StateReason)
}
