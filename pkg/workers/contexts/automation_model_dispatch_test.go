package contexts

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestAutomationDispatchSnapshotsCurrentHostedRoute(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	markup := 2_000
	require.NoError(t, billingmodels.UpsertOrganizationLLMMarkup(db, r.Organization.ID, &markup))
	pricebook.Replace(pricebook.Book{Version: "portable-routes", ExactRates: []pricebook.ExactRate{
		{Provider: models.UsageProviderOpenAI, ModelID: "gpt-6.2-sol", Rate: pricebook.Rate{Input: 100, Output: 200, CacheRead: 10, CacheWrite: 100, Reasoning: 200}},
		{Provider: models.UsageProviderOpenRouter, ModelID: "openai/gpt-6.2-sol", Rate: pricebook.Rate{Input: 500, Output: 1000, CacheRead: 50, CacheWrite: 500, Reasoning: 1000}},
	}})
	t.Cleanup(pricebook.Reset)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	for provider, model := range map[string]string{
		models.UsageProviderOpenAI: "gpt-6.2-sol", models.UsageProviderOpenRouter: "openai/gpt-6.2-sol",
	} {
		_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
			Provider: provider, Enabled: true, APIKey: []byte("encrypted"), ManagementKey: []byte("encrypted"),
			AllowedModels: datatypes.JSONSlice[string]{model},
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, db.WithContext(context.Background()).Where("provider = ?", provider).Delete(&models.HostedLLMProvider{}).Error)
		})
	}
	setDefault := func(provider, model string) {
		t.Helper()
		_, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
			DefaultHostedProvider: &provider, DefaultHostedModel: &model,
		})
		require.NoError(t, err)
	}
	canvas, event, run := setupRunnerAppExecution(t, r, factory.ID, models.SuperPlaneRunnerComponent)
	require.NoError(t, canvas.StampFactoryAppTemplate(db, "agent", models.FactoryAppTemplateCustomAutomationID, 1))
	node, err := models.FindCanvasNode(db, canvas.ID, "agent")
	require.NoError(t, err)
	// A legacy saved route must remain a requested identity after an admin changes providers.
	node.Configuration = datatypes.NewJSONType(map[string]any{"model": "hosted::openrouter::openai/gpt-6.2-sol"})
	require.NoError(t, db.Model(node).Update("configuration", node.Configuration).Error)
	dispatch := func() *models.CanvasNodeExecution {
		t.Helper()
		ctx, err := BuildProcessQueueContext(nil, db, node, &models.CanvasNodeQueueItem{
			WorkflowID: canvas.ID, NodeID: node.NodeID, RunID: run.ID, RootEventID: event.ID, EventID: event.ID,
		}, nil, nil)
		require.NoError(t, err)
		created, err := ctx.CreateExecution()
		require.NoError(t, err)
		execution, err := models.FindNodeExecutionInTransaction(db, canvas.ID, created.ID)
		require.NoError(t, err)
		return execution
	}
	t.Cleanup(func() {
		_, err := models.UpdateInstallationLLMSettings(db.WithContext(context.Background()), models.InstallationLLMSettings{})
		require.NoError(t, err)
	})
	setDefault(models.UsageProviderOpenRouter, "openai/gpt-6.2-sol")
	first := dispatch()
	setDefault(models.UsageProviderOpenAI, "gpt-6.2-sol")
	second := dispatch()

	assert.Equal(t, "openai/gpt-6.2-sol", first.Configuration.Data()["model"])
	assert.Equal(t, models.UsageProviderOpenRouter, first.Configuration.Data()["hostedProvider"])
	assert.Equal(t, "gpt-6.2-sol", second.Configuration.Data()["model"])
	assert.Equal(t, models.UsageProviderOpenAI, second.Configuration.Data()["hostedProvider"])
	assert.Equal(t, "gpt-6.2-sol", first.Configuration.Data()[models.AutomationRequestedModelKey])
	assert.Equal(t, first.Configuration.Data()[models.AutomationRequestedModelKey], second.Configuration.Data()[models.AutomationRequestedModelKey])
	storedFirst, err := models.FindNodeExecutionInTransaction(db, canvas.ID, first.ID)
	require.NoError(t, err)
	assert.Equal(t, first.Configuration.Data(), storedFirst.Configuration.Data())
	queuedTask := &models.RunnerTask{ID: uuid.New(), OrganizationID: r.Organization.ID}
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, first.NodeID, first.ID, "task_id", queuedTask.ID.String()))
	_, err = queuedTask.FindExecution(db)
	require.NoError(t, err)
	require.NoError(t, queuedTask.RequireModelPolicyAdmission(db), "a changed default must not invalidate an already resolved route")
	storedNode, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
	require.NoError(t, err)
	assert.Equal(t, "hosted::openrouter::openai/gpt-6.2-sol", storedNode.Configuration.Data()["model"])
	result := json.RawMessage(`{"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":10,"cache_creation_input_tokens":5,"reasoning_tokens":2}}`)
	// Complete the second execution first, then finish the old provider's run.
	for _, execution := range []*models.CanvasNodeExecution{second, first} {
		runner.RecordRunnerLLMUsage(NewUsageContext(r.Organization.ID, execution), nil, "runnerSuperPlane.finished", execution.Configuration.Data(), result)
		_, err := execution.PassInTransaction(db, nil)
		require.NoError(t, err)
		var entry models.WorkspaceUsageEvent
		require.NoError(t, db.Where("node_execution_id = ?", execution.ID).Take(&entry).Error)
		assert.Equal(t, execution.Configuration.Data()["hostedProvider"], entry.Provider)
		assert.Equal(t, execution.Configuration.Data()["model"], entry.Model)
		assert.EqualValues(t, 137, entry.TotalTokens)
		assert.Equal(t, "portable-routes", entry.PriceBookVersion)
		assert.Equal(t, models.UsageFundingSourceHosted, entry.FundingSource)
		providerCost, billedCost := int64(150), int64(180)
		if execution.ID == first.ID {
			providerCost, billedCost = 750, 900
		}
		assert.Equal(t, providerCost, entry.ProviderCostMicros)
		assert.Equal(t, billedCost, entry.CostMicros)
	}
}

func TestAutomationDispatchKeepsRawCanvasModelConfiguration(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, event, _ := setupRunnerAppExecution(t, r, factory.ID, models.SuperPlaneRunnerComponent)
	configuration := map[string]any{"model": "hosted::openrouter::openai/gpt-6.2-sol"}
	resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).WithNodeID("agent").WithRootEvent(&event.ID).Build(configuration)
	require.NoError(t, err)
	assert.Equal(t, configuration, resolved)
}

func TestAutomationDispatchPreservesAnExplicitLegacyModelOverride(t *testing.T) {
	const legacyModel = "hosted::openai::gpt-5"
	for _, scenario := range []struct {
		name, override, want, requested string
		managed                         bool
	}{
		{"explicit choice matches baked model", legacyModel, "gpt-5", "gpt-5", true},
		{"omitted choice inherits current default", "", "gpt-6.2-sol", "", true},
		{"raw Canvas keeps legacy override", legacyModel, legacyModel, "", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			provider, defaultModel := models.UsageProviderOpenAI, "gpt-6.2-sol"
			_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
				Provider: provider, Enabled: true, APIKey: []byte("encrypted"), AllowedModels: []string{"gpt-5", defaultModel},
			})
			require.NoError(t, err)
			_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{DefaultHostedProvider: &provider, DefaultHostedModel: &defaultModel})
			require.NoError(t, err)
			t.Cleanup(func() {
				cleanup := db.WithContext(context.Background())
				_, err := models.UpdateInstallationLLMSettings(cleanup, models.InstallationLLMSettings{})
				require.NoError(t, err)
				require.NoError(t, cleanup.Where("provider = ?", provider).Delete(&models.HostedLLMProvider{}).Error)
			})
			canvas, event, run := setupRunnerAppExecution(t, r, factory.ID, models.SuperPlaneRunnerComponent)
			if scenario.managed {
				require.NoError(t, canvas.StampFactoryAppTemplate(db, "agent", models.FactoryAppTemplateCustomAutomationID, 1))
			}
			configuration := map[string]any{"model": legacyModel}
			node, err := models.FindCanvasNode(db, canvas.ID, "agent")
			require.NoError(t, err)
			require.NoError(t, db.Model(node).Update("configuration", datatypes.NewJSONType(configuration)).Error)
			stored := &models.AutomationSource{
				ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID,
				Name: "Legacy inherited agent", Revision: 1, ArtifactID: canvas.ID.String(), ArtifactRevision: run.VersionID.String(),
				Source: "apiVersion: v2\nkind: Automation\nname: Legacy inherited agent\ntriggers: [{uses: manual}]\nsteps: [{name: Inspect, prompt: Inspect the task.}]\n",
			}
			require.NoError(t, stored.Save(db))
			order, err := factory.CreateWorkOrder(db, "Inspect", "", &r.User, nil, nil)
			require.NoError(t, err)
			linkRunToWorkOrder(t, r, factory, order.ID, run.ID)
			execution, err := models.FindWorkOrderExecutionByRunID(db, run.ID)
			require.NoError(t, err)
			dispatch, err := models.FindWorkOrderLineDispatch(db, execution.LineDispatchID)
			require.NoError(t, err)
			require.NoError(t, db.Model(dispatch).Update("model", scenario.override).Error)

			resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).WithRunID(run.ID).WithNodeID("agent").WithRootEvent(&event.ID).Build(configuration)
			require.NoError(t, err)
			assert.Equal(t, scenario.want, resolved["model"])
			if scenario.managed {
				assert.Equal(t, scenario.requested, resolved[models.AutomationRequestedModelKey])
				return
			}
			assert.NotContains(t, resolved, models.AutomationRequestedModelKey)
		})
	}
}

func TestAutomationDispatchRejectsAnUnavailableHostedOverride(t *testing.T) {
	for _, managed := range []bool{true, false} {
		name := "managed automation"
		if !managed {
			name = "raw Canvas"
		}
		t.Run(name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			provider, model := models.UsageProviderOpenAI, "gpt-6.2-sol"
			_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
				Provider: provider, Enabled: true, APIKey: []byte("encrypted"), AllowedModels: []string{model},
			})
			require.NoError(t, err)
			_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{DefaultHostedProvider: &provider, DefaultHostedModel: &model})
			require.NoError(t, err)
			t.Cleanup(func() {
				cleanup := db.WithContext(context.Background())
				_, err := models.UpdateInstallationLLMSettings(cleanup, models.InstallationLLMSettings{})
				require.NoError(t, err)
				require.NoError(t, cleanup.Where("provider = ?", provider).Delete(&models.HostedLLMProvider{}).Error)
			})
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			canvas, event, run := setupRunnerAppExecution(t, r, factory.ID, models.SuperPlaneRunnerComponent)
			if managed {
				require.NoError(t, canvas.StampFactoryAppTemplate(db, "agent", models.FactoryAppTemplateCustomAutomationID, 1))
			}
			order, err := factory.CreateWorkOrder(db, "Inspect", "", &r.User, nil, nil)
			require.NoError(t, err)
			linkRunToWorkOrder(t, r, factory, order.ID, run.ID)
			execution, err := models.FindWorkOrderExecutionByRunID(db, run.ID)
			require.NoError(t, err)
			dispatch, err := models.FindWorkOrderLineDispatch(db, execution.LineDispatchID)
			require.NoError(t, err)
			require.NoError(t, db.Model(dispatch).Update("model", "unavailable-model").Error)

			resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).WithRunID(run.ID).WithNodeID("agent").WithRootEvent(&event.ID).Build(map[string]any{})
			if managed {
				require.ErrorIs(t, err, models.ErrAutomationModelUnavailable)
				return
			}
			require.NoError(t, err)
			assert.Empty(t, resolved)
		})
	}
}

func TestAutomationDispatchAdaptsLegacyHostedExecutionComponents(t *testing.T) {
	for _, scenario := range []struct {
		component, savedModel, nativeModel string
		managed                            bool
	}{
		{"runnerCodex", "gpt-6.2-sol", "openai/gpt-6.2-sol", true},
		{"runnerClaudeCode", "claude-sonnet-4-6", "anthropic/claude-sonnet-4-6", true},
		{"runnerOpenRouter", "openai/gpt-6.2-sol", "openai/gpt-6.2-sol", true},
		{"runnerCodex", "gpt-6.2-sol", "gpt-6.2-sol", false},
	} {
		name := scenario.component
		if !scenario.managed {
			name += " raw Canvas"
		}
		t.Run(name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
				Provider: models.UsageProviderOpenRouter, Enabled: true, APIKey: []byte("encrypted"), ManagementKey: []byte("encrypted"),
				AllowedModels: []string{"openai/gpt-6.2-sol", "anthropic/claude-sonnet-4-6"},
			})
			require.NoError(t, err)
			provider, defaultModel := models.UsageProviderOpenRouter, "openai/gpt-6.2-sol"
			_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{DefaultHostedProvider: &provider, DefaultHostedModel: &defaultModel})
			require.NoError(t, err)
			t.Cleanup(func() {
				cleanup := db.WithContext(context.Background())
				_, err := models.UpdateInstallationLLMSettings(cleanup, models.InstallationLLMSettings{})
				require.NoError(t, err)
				require.NoError(t, cleanup.Where("provider = ?", models.UsageProviderOpenRouter).Delete(&models.HostedLLMProvider{}).Error)
			})
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			canvas, event, run := setupRunnerAppExecution(t, r, factory.ID, scenario.component)
			if scenario.managed {
				require.NoError(t, canvas.StampFactoryAppTemplate(db, "agent", models.FactoryAppTemplateCustomAutomationID, 1))
			}
			node, err := models.FindCanvasNode(db, canvas.ID, "agent")
			require.NoError(t, err)
			configuration := map[string]any{"model": scenario.savedModel, "credentials": map[string]any{"source": "hosted"}, "maxTurns": float64(42)}
			node.Configuration = datatypes.NewJSONType(configuration)
			require.NoError(t, db.Model(node).Update("configuration", node.Configuration).Error)

			queued, err := BuildProcessQueueContext(nil, db, node, &models.CanvasNodeQueueItem{
				WorkflowID: canvas.ID, NodeID: node.NodeID, RunID: run.ID, RootEventID: event.ID, EventID: event.ID,
			}, nil, nil)
			require.NoError(t, err)
			created, err := queued.CreateExecution()
			require.NoError(t, err)
			execution, err := models.FindNodeExecutionInTransaction(db, canvas.ID, created.ID)
			require.NoError(t, err)
			component, err := execution.ComponentName(db)
			require.NoError(t, err)
			assert.Equal(t, scenario.nativeModel, execution.Configuration.Data()["model"])
			if scenario.managed {
				assert.Equal(t, models.SuperPlaneRunnerComponent, component)
				assert.Equal(t, models.UsageProviderOpenRouter, execution.Configuration.Data()["hostedProvider"])
				assert.NotContains(t, execution.Configuration.Data(), "maxTurns")
			} else {
				assert.Equal(t, scenario.component, component)
				assert.Equal(t, configuration, execution.Configuration.Data())
			}
			stored, err := models.FindCanvasNode(db, canvas.ID, "agent")
			require.NoError(t, err)
			assert.Equal(t, scenario.component, stored.ComponentName())
			assert.Equal(t, configuration, stored.Configuration.Data())
		})
	}
}
