package factories

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"gopkg.in/yaml.v3"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
)

func Test__RewriteWorkspaceAgentNode__PlanningNodeKeepsPlanningModel(t *testing.T) {
	t.Parallel()

	node := models.Node{
		ID:   planningAgentNodeID,
		Type: models.NodeTypeComponent,
		Ref:  models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}},
		Configuration: map[string]any{
			"model": "old",
		},
	}
	rewrite, err := workspaceAgentRewriteFor(modelSourceAnthropic, "claude", []string{
		"claude-haiku-4-5",
		"claude-opus-4-6",
		"claude-sonnet-4-6",
	})
	require.NoError(t, err)
	require.True(t, rewriteWorkspaceAgentNode(&node, rewrite))
	assert.Equal(t, "runnerClaudeCode", node.ComponentName())
	assert.Equal(t, "claude-opus-4-6", node.Configuration["model"])
}

func Test__SwitchFactoryModelSource__RewritesAgentCanvases(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	hosted := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	provider := createLineAppWithRunner(t, r, factory.ID, "runnerCodex", "integration", "gpt-5")
	setSwitchTestRequestedModel(t, db, provider, "")
	untouched := createTriggerOnlyCanvas(t, r, factory.ID)
	hostedLive := *hosted.LiveVersionID
	providerLive := *provider.LiveVersionID
	untouchedLive := *untouched.LiveVersionID
	require.NoError(t, db.Model(&models.CanvasNode{}).
		Where("workflow_id = ? AND node_id = ?", hosted.ID, "agent").
		Update("state", models.CanvasNodeStateError).Error)
	stubProviderModels(r.Registry, "claude", []string{
		"claude-haiku-4-5",
		"claude-opus-4-6",
		"claude-sonnet-4-6",
	})

	changed, _, err := SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceAnthropic,
		"sk-test",
		"",
		"",
	)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{hosted.ID, provider.ID}, changed)

	assertAgentNode(t, db, hosted.ID, "runnerClaudeCode", "claude-sonnet-4-6", "claude")
	assertAgentNode(t, db, provider.ID, "runnerClaudeCode", "claude-sonnet-4-6", "claude")
	assertCanvasNodeReady(t, db, hosted.ID, "agent")
	assertCanvasLiveVersion(t, db, untouched.ID, untouchedLive)
	assertCanvasLiveVersionChanged(t, db, hosted.ID, hostedLive)
	assertCanvasLiveVersionChanged(t, db, provider.ID, providerLive)

	reloaded, err := findFactory(db, r.Organization.ID, factory.ID.String())
	require.NoError(t, err)
	assert.Equal(t, models.FactoryOnboardingAgentHarnessClaudeCode, reloaded.OnboardingConfigValue().AgentHarness)
	assert.NotEmpty(t, reloaded.OnboardingConfigValue().AgentIntegrationID)

	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	_, _, err = SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceHosted,
		"",
		"",
		"",
	)
	require.NoError(t, err)
	assertHostedAgentNode(t, db, hosted.ID)
	reloaded, err = findFactory(db, r.Organization.ID, factory.ID.String())
	require.NoError(t, err)
	assert.Equal(t, models.FactoryOnboardingAgentHarnessSuperPlane, reloaded.OnboardingConfigValue().AgentHarness)
	assert.Empty(t, reloaded.OnboardingConfigValue().AgentIntegrationID)
}

func createTriggerOnlyCanvas(t *testing.T, r *support.ResourceRegistry, factoryID uuid.UUID) *models.Canvas {
	t.Helper()
	now := time.Now()
	liveVersionID := uuid.New()
	canvas := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		LiveVersionID:  &liveVersionID,
		FactoryID:      &factoryID,
		Name:           support.RandomName("filter"),
		CreatedBy:      &r.User,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(canvas).Error; err != nil {
			return err
		}
		return tx.Create(&models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: canvas.ID,
			OwnerID:    &r.User,
			Nodes: datatypes.NewJSONSlice([]models.Node{{
				ID:   "start",
				Name: "start",
				Type: models.NodeTypeTrigger,
				Ref:  models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}},
			}}),
			Edges:     datatypes.NewJSONSlice([]models.Edge{}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}).Error
	}))
	return canvas
}

func assertAgentNode(t *testing.T, db *gorm.DB, canvasID uuid.UUID, component, model, installation string) {
	t.Helper()
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	var agent *models.Node
	for i := range live.Nodes {
		if live.Nodes[i].ID == "agent" {
			agent = &live.Nodes[i]
		}
	}
	require.NotNil(t, agent)
	assert.Equal(t, component, agent.ComponentName())
	assert.Equal(t, model, agent.Configuration["model"])
	credentials, _ := agent.Configuration["credentials"].(map[string]any)
	require.NotNil(t, credentials)
	assert.Equal(t, "integration", credentials["source"])
	integration, _ := credentials["integration"].(map[string]any)
	require.NotNil(t, integration)
	assert.Equal(t, installation, integration["name"])
}

func assertHostedAgentNode(t *testing.T, db *gorm.DB, canvasID uuid.UUID) {
	t.Helper()
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	for i := range live.Nodes {
		if live.Nodes[i].ID != "agent" {
			continue
		}
		assert.Equal(t, models.SuperPlaneRunnerComponent, live.Nodes[i].ComponentName())
		_, hasCredentials := live.Nodes[i].Configuration["credentials"]
		_, hasModel := live.Nodes[i].Configuration["model"]
		assert.False(t, hasCredentials)
		assert.False(t, hasModel)
		return
	}
	t.Fatal("agent node not found")
}

func assertCanvasLiveVersion(t *testing.T, db *gorm.DB, canvasID, versionID uuid.UUID) {
	t.Helper()
	var canvas models.Canvas
	require.NoError(t, db.First(&canvas, "id = ?", canvasID).Error)
	require.NotNil(t, canvas.LiveVersionID)
	assert.Equal(t, versionID, *canvas.LiveVersionID)
}

func assertCanvasLiveVersionChanged(t *testing.T, db *gorm.DB, canvasID, previous uuid.UUID) {
	t.Helper()
	var canvas models.Canvas
	require.NoError(t, db.First(&canvas, "id = ?", canvasID).Error)
	require.NotNil(t, canvas.LiveVersionID)
	assert.NotEqual(t, previous, *canvas.LiveVersionID)
}

func stubProviderModels(reg *registry.Registry, appName string, ids []string) {
	reg.Integrations[appName] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
			if resourceType != "model" {
				return nil, nil
			}
			out := make([]core.IntegrationResource, 0, len(ids))
			for _, id := range ids {
				out = append(out, core.IntegrationResource{Type: "model", ID: id, Name: id})
			}
			return out, nil
		},
	})
}

func setSwitchTestRequestedModel(t *testing.T, db *gorm.DB, canvas *models.Canvas, requested string) {
	t.Helper()
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	node := findIntakeNode(live.Nodes, "agent")
	require.NotNil(t, node)
	node.Configuration[models.AutomationRequestedModelKey] = requested
	require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
}

func TestSwitchFactoryModelSourceRejectsAllIncompatibleModelsAtomically(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	compatible := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "claude-sonnet-4-6")
	first := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "hosted::openrouter::openai/gpt-6.2-sol")
	second := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "claude-opus-4-6")
	canvases := []*models.Canvas{compatible, first, second}
	for _, canvas := range canvases {
		require.NoError(t, canvas.StampFactoryAppTemplate(db, "start", lineImplementationTemplateID, 1))
	}
	canvasIDs := []uuid.UUID{compatible.ID, first.ID, second.ID}
	var originalVersions int64
	require.NoError(t, db.Model(&models.CanvasVersion{}).Where("workflow_id IN ?", canvasIDs).Count(&originalVersions).Error)
	originalConfig := factory.OnboardingConfigValue()
	stubProviderModels(r.Registry, "claude", []string{"claude-sonnet-4-6"})

	_, _, err = SwitchFactoryModelSourceInTransaction(t.Context(), r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceAnthropic, "sk-test", "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), first.Name)
	assert.Contains(t, err.Error(), "gpt-6.2-sol")
	assert.Contains(t, err.Error(), second.Name)
	assert.Contains(t, err.Error(), "claude-opus-4-6")
	for _, canvas := range canvases {
		assertCanvasLiveVersion(t, db, canvas.ID, *canvas.LiveVersionID)
	}
	var currentVersions int64
	require.NoError(t, db.Model(&models.CanvasVersion{}).Where("workflow_id IN ?", canvasIDs).Count(&currentVersions).Error)
	assert.Equal(t, originalVersions, currentVersions)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, originalConfig, saved.OnboardingConfigValue())
	var integrationCount int64
	require.NoError(t, db.Model(&models.Integration{}).Where("organization_id = ? AND app_name = ?", r.Organization.ID, "claude").Count(&integrationCount).Error)
	assert.Zero(t, integrationCount)
	parentSaved, err := models.OrganizationBYOKModelAllowlistExists(db, r.Organization.ID, "anthropic")
	require.NoError(t, err)
	assert.False(t, parentSaved)
}

func TestSwitchFactoryModelSourcePreservesExplicitModelAndInheritance(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	explicit := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "hosted::openai::gpt-6.2-sol")
	require.NoError(t, explicit.StampFactoryAppTemplate(db, "start", lineImplementationTemplateID, 1))
	inherited := createLineAppWithRunner(t, r, factory.ID, "runnerCodex", "integration", "retired-default")
	setSwitchTestRequestedModel(t, db, inherited, "")
	stubProviderModels(r.Registry, "openrouter", []string{"anthropic/claude-sonnet-4-6", "openai/gpt-6.2-sol"})

	changed, _, err := SwitchFactoryModelSourceInTransaction(t.Context(), r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceOpenRouter, "sk-test", "", "")
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{explicit.ID, inherited.ID}, changed)
	assertAgentNode(t, db, explicit.ID, "runnerOpenRouter", "openai/gpt-6.2-sol", "openrouter")
	for _, test := range []struct {
		canvas *models.Canvas
		want   string
	}{{explicit, "gpt-6.2-sol"}, {inherited, ""}} {
		live, err := models.FindLiveCanvasVersionInTransaction(db, test.canvas.ID)
		require.NoError(t, err)
		node := findIntakeNode(live.Nodes, "agent")
		require.NotNil(t, node)
		assert.Equal(t, test.want, node.Configuration[models.AutomationRequestedModelKey])
		settings, err := exportFactoryConfigurationBuiltIn(live, lineImplementationTemplateID)
		require.NoError(t, err)
		agent, _ := settings["agent"].(map[string]any)
		if test.want == "" {
			assert.NotContains(t, agent, "model")
			continue
		}
		assert.Equal(t, test.want, agent["model"])
	}
}

func TestSwitchFactoryModelSourceUpdatesSavedThinkingLevels(t *testing.T) {
	for _, destination := range []struct {
		source, component, harness, app, model string
	}{
		{source: modelSourceHosted, component: models.SuperPlaneRunnerComponent, harness: "superplane"},
		{modelSourceOpenRouter, "runnerOpenRouter", "openrouter", "openrouter", "anthropic/claude-sonnet-4-6"},
		{modelSourceCustom, "runnerOpenRouter", "openrouter", models.CustomLLMAppName, "local-model"},
		{modelSourceOpenAI, "runnerCodex", "codex", "openai", "gpt-5"},
	} {
		t.Run(destination.source, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			db := database.DB(t.Context())
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
			baseURL, apiType := "", ""
			if destination.source == modelSourceCustom {
				require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOKCustomProvider))
				baseURL, apiType = "https://models.example/v1", "openai-compatible"
			}
			if destination.app != "" {
				stubProviderModels(r.Registry, destination.app, []string{destination.model})
			}
			cases := []struct {
				name, effort string
				explicit     bool
				canvas       *models.Canvas
			}{
				{name: "explicit xhigh", effort: "xhigh", explicit: true},
				{name: "inherited minimal", effort: "minimal"},
				{name: "supported high", effort: "high"},
				{name: "omitted"},
			}
			for i := range cases {
				tc := &cases[i]
				canvas := createLineAppWithRunner(t, r, factory.ID, "runnerCodex", "subscription", "")
				tc.canvas = canvas
				require.NoError(t, canvas.StampFactoryAppTemplate(db, "start", models.FactoryAppTemplateCustomAutomationID, 1))
				live := resetTestLiveVersion(t, canvas)
				agent := findIntakeNode(live.Nodes, "agent")
				agent.Configuration["machineType"] = "team-builds"
				agent.Configuration["steps"] = []any{map[string]any{"name": "Inspect", "type": "prompt", "prompt": "Inspect the task."}}
				source := "apiVersion: v2\nkind: Automation\nname: Inspect a task\ntriggers: [{uses: manual}]\nsteps: [{name: Inspect, prompt: Inspect the task.}]\nagent:\n  skip_setup_commands: false\n"
				if tc.explicit {
					source += "  harness: codex\n  credentials: {source: subscription}\n"
				}
				if tc.effort != "" {
					agent.Configuration[runner.ThinkingLevelKey] = tc.effort
					source += "  thinking_level: " + tc.effort + "\n"
				}
				require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
				require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, "agent").
					Update("configuration", datatypes.NewJSONType(agent.Configuration)).Error)
				stored := &models.AutomationSource{
					ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID, Name: canvas.Name,
					ArtifactID: canvas.ID.String(), ArtifactRevision: live.ID.String(), Revision: 1, Source: source,
				}
				require.NoError(t, stored.Save(db))
			}

			_, _, err := SwitchFactoryModelSourceInTransaction(t.Context(), r.Registry, r.Organization.ID.String(), factory.ID.String(), destination.source, "sk-test", baseURL, apiType)
			require.NoError(t, err)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					want := tc.effort
					if destination.source != modelSourceOpenAI && (want == "xhigh" || want == "minimal") {
						want = ""
					}
					live := resetTestLiveVersion(t, tc.canvas)
					assert.NotEqual(t, *tc.canvas.LiveVersionID, live.ID)
					agent := findIntakeNode(live.Nodes, "agent")
					require.NotNil(t, agent)
					assert.Equal(t, destination.component, agent.ComponentName())
					runtime, err := models.FindCanvasNode(db, tc.canvas.ID, "agent")
					require.NoError(t, err)
					assert.Equal(t, agent.Configuration, runtime.Configuration.Data())
					assertSwitchedEffort(t, agent.Configuration, runner.ThinkingLevelKey, want)
					action, err := r.Registry.GetAction(destination.component)
					require.NoError(t, err)
					assert.NoError(t, action.(core.NodeConfigurationValidator).ValidateNodeConfiguration(runtime.Configuration.Data()))

					stored, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, tc.canvas.ID.String())
					require.NoError(t, err)
					assert.Equal(t, live.ID.String(), stored.ArtifactRevision)
					if tc.explicit || tc.effort != want {
						assert.EqualValues(t, 2, stored.Revision)
					} else {
						assert.EqualValues(t, 1, stored.Revision)
					}
					var document struct {
						Agent map[string]any `yaml:"agent"`
					}
					require.NoError(t, yaml.Unmarshal([]byte(stored.Source), &document))
					assertSwitchedEffort(t, document.Agent, "thinking_level", want)
					assert.Equal(t, false, document.Agent["skip_setup_commands"])
					if tc.explicit {
						assert.Equal(t, destination.harness, document.Agent["harness"])
					} else {
						assert.NotContains(t, document.Agent, "harness")
					}
					assert.NotContains(t, document.Agent, "model")
					assert.NotContains(t, document.Agent, "credentials")
				})
			}
		})
	}
}

func assertSwitchedEffort(t *testing.T, config map[string]any, key, want string) {
	t.Helper()
	if want == "" {
		assert.NotContains(t, config, key)
		return
	}
	assert.Equal(t, want, config[key])
}

func TestSwitchFactoryModelSourceChecksProposedSubscriptionOwnerModels(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	canvas := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "hosted::openrouter::openai/gpt-6.2-sol")
	require.NoError(t, canvas.StampFactoryAppTemplate(db, "start", lineImplementationTemplateID, 1))
	proposed := &models.User{ID: uuid.New(), OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: support.RandomName("owner")}
	require.NoError(t, db.Create(proposed).Error)
	connect := func(ownerID uuid.UUID, model string) *models.FactoryCodexConnection {
		connection, err := models.CreateCodexConnection(db, r.Organization.ID, ownerID, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle"), "available_models": datatypes.NewJSONSlice([]models.CodexModel{{Model: model}})}).Error)
		return connection
	}
	connect(r.User, "gpt-6.2-sol")
	proposedConnection := connect(proposed.ID, "gpt-5")
	ctx := onboardingContext(r)

	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceSubscription, "", "", "", proposed.ID.String())
	require.Error(t, err)
	assert.Contains(t, err.Error(), canvas.Name)
	assert.Contains(t, err.Error(), "gpt-6.2-sol")
	assertCanvasLiveVersion(t, db, canvas.ID, *canvas.LiveVersionID)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.False(t, saved.OnboardingConfigValue().CodexSubscription)
	assert.Empty(t, saved.OnboardingConfigValue().CodexDefaultOwnerID)

	require.NoError(t, proposedConnection.StoreUsage(db, nil, []models.CodexModel{{Model: "gpt-6.2-sol"}}, time.Now()))
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceSubscription, "", "", "", proposed.ID.String())
	require.NoError(t, err)
	saved, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, proposed.ID.String(), saved.OnboardingConfigValue().CodexDefaultOwnerID)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	node := findIntakeNode(live.Nodes, "agent")
	require.NotNil(t, node)
	assert.Equal(t, "gpt-6.2-sol", node.Configuration["model"])
	assert.Equal(t, "gpt-6.2-sol", node.Configuration[models.AutomationRequestedModelKey])
}

func TestSwitchFactoryModelSourceReadsLegacyCustomModelInheritance(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(map[bool]string{false: "matching source", true: "stale source"}[stale], func(t *testing.T) {
			r := support.Setup(t)
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
			db := database.DB(t.Context())
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			canvas := createLineAppWithRunner(t, r, factory.ID, "runnerCodex", "integration", "retired-default")
			require.NoError(t, canvas.StampFactoryAppTemplate(db, "start", models.FactoryAppTemplateCustomAutomationID, 1))
			revision := canvas.LiveVersionID.String()
			if stale {
				revision = uuid.NewString()
			}
			stored := &models.AutomationSource{
				ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID, Name: canvas.Name,
				ArtifactID: canvas.ID.String(), ArtifactRevision: revision, Revision: 1,
				Source: "apiVersion: v2\nkind: Automation\nname: Inspect a task\ntriggers:\n  - uses: manual\nsteps:\n  - name: Inspect\n    bash: git status --short\n",
			}
			require.NoError(t, stored.Save(db))
			stubProviderModels(r.Registry, "claude", []string{"claude-sonnet-4-6"})

			_, _, err = SwitchFactoryModelSourceInTransaction(t.Context(), r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceAnthropic, "sk-test", "", "")
			if stale {
				require.ErrorContains(t, err, "retired-default")
				assertCanvasLiveVersion(t, db, canvas.ID, *canvas.LiveVersionID)
				return
			}
			require.NoError(t, err)
			live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
			require.NoError(t, err)
			node := findIntakeNode(live.Nodes, "agent")
			require.NotNil(t, node)
			assert.Equal(t, "", node.Configuration[models.AutomationRequestedModelKey])
			reloaded, err := models.FindAutomationSourceByArtifact(db, r.Organization.ID, canvas.ID.String())
			require.NoError(t, err)
			assert.Equal(t, live.ID.String(), reloaded.ArtifactRevision)
		})
	}
}

func Test__SwitchFactoryModelSource__StopsWhenTheKeyCannotListModels(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	live := *canvas.LiveVersionID
	r.Registry.Integrations["claude"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
			return nil, core.NewProviderAPIError(401, "credentials are invalid", errors.New("unauthorized"))
		},
	})

	_, _, err = SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceAnthropic,
		"sk-bad",
		"",
		"",
	)
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	assertCanvasLiveVersion(t, db, canvas.ID, live)

	var integrations []models.Integration
	require.NoError(t, db.Where("organization_id = ? AND app_name = ?", r.Organization.ID, "claude").Find(&integrations).Error)
	assert.Empty(t, integrations)
}

func assertCanvasNodeReady(t *testing.T, db *gorm.DB, canvasID uuid.UUID, nodeID string) {
	t.Helper()
	var node models.CanvasNode
	require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvasID, nodeID).First(&node).Error)
	assert.Equal(t, models.CanvasNodeStateReady, node.State)
	assert.Nil(t, node.StateReason)
}

func Test__ProviderModelListUsesDefaults(t *testing.T) {
	t.Parallel()

	unavailable := core.NewProviderAPIError(503, "unavailable", errors.New("unavailable"))
	rateLimited := core.NewProviderAPIError(429, "rate limited", errors.New("rate limited"))
	transport := core.NewProviderTransportError("timeout", errors.New("timeout"))
	unauthorized := core.NewProviderAPIError(401, "credentials are invalid", errors.New("unauthorized"))

	assert.True(t, providerModelListUsesDefaults(grpcerrors.FailedPrecondition(unavailable, "list models")))
	assert.True(t, providerModelListUsesDefaults(grpcerrors.ResourceExhausted(rateLimited, "list models")))
	assert.True(t, providerModelListUsesDefaults(grpcerrors.FailedPrecondition(transport, "list models")))
	assert.False(t, providerModelListUsesDefaults(grpcerrors.FailedPrecondition(unauthorized, "list models")))
	assert.False(t, providerModelListUsesDefaults(errors.New("boom")))
}

func Test__SwitchFactoryModelSource__UsesDefaultsWhenTheModelListIsUnavailable(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	r.Registry.Integrations["claude"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
			return nil, core.NewProviderAPIError(503, "unavailable", errors.New("unavailable"))
		},
	})

	changed, integrationID, err := SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceAnthropic,
		"sk-test",
		"",
		"",
	)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{canvas.ID}, changed)
	assert.NotEmpty(t, integrationID)
	assertAgentNode(t, db, canvas.ID, "runnerClaudeCode", "claude-opus-5-5", "claude")

	var integrations []models.Integration
	require.NoError(t, db.Where("organization_id = ? AND app_name = ?", r.Organization.ID, "claude").Find(&integrations).Error)
	assert.Len(t, integrations, 1)
}

func Test__SwitchFactoryModelSource__ReusesReadyIntegration(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	installation, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "claude", "claude", map[string]any{"apiKey": "kept"})
	require.NoError(t, err)
	require.NoError(t, db.Model(installation).Update("state", models.IntegrationStateReady).Error)
	createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	stubProviderModels(r.Registry, "claude", []string{"claude-sonnet-4-6", "claude-opus-4-6"})

	_, integrationID, err := SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceAnthropic,
		"sk-new",
		"",
		"",
	)
	require.NoError(t, err)
	assert.Equal(t, installation.ID.String(), integrationID)

	var saved models.Integration
	require.NoError(t, db.First(&saved, "id = ?", installation.ID).Error)
	assert.Equal(t, "kept", saved.Configuration.Data()["apiKey"])
}

func TestSwitchFactoryModelSourceKeepsPermittedAgentAndPlannerModels(t *testing.T) {
	db := database.DB(t.Context())
	catalog := []string{"claude-opus-5-5", "claude-sonnet-4-6", "native-permitted-model"}
	for _, scenario := range []struct {
		name               string
		organizationModels []string
		workspaceModels    []string
		restrictWorkspace  bool
		catalogUnavailable bool
		want               string
	}{
		{name: "first connection initializes parent", want: "claude-opus-5-5"},
		{name: "workspace subset", organizationModels: catalog, workspaceModels: []string{"native-permitted-model"}, restrictWorkspace: true, want: "native-permitted-model"},
		{name: "organization subset", organizationModels: []string{"native-permitted-model"}, want: "native-permitted-model"},
		{name: "saved empty organization policy", organizationModels: []string{}},
		{name: "disabled workspace provider", organizationModels: catalog, restrictWorkspace: true},
		{name: "unavailable catalog keeps saved restriction", organizationModels: catalog, workspaceModels: []string{"native-permitted-model"}, restrictWorkspace: true, catalogUnavailable: true, want: "native-permitted-model"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			r := support.Setup(t)
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			canvas := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
			live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
			require.NoError(t, err)
			live.Nodes = append(live.Nodes, models.Node{ID: planningAgentNodeID, Name: "Planner", Type: models.NodeTypeComponent, Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}}, Configuration: map[string]any{}})
			require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
			if scenario.organizationModels != nil {
				_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string](scenario.organizationModels))
				require.NoError(t, err)
			}
			if scenario.restrictWorkspace {
				inherit := false
				_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderAnthropic, models.UsageFundingSourceBYOK, datatypes.JSONSlice[string](scenario.workspaceModels), &inherit)
				require.NoError(t, err)
			}
			stubProviderModels(r.Registry, "claude", catalog)
			if scenario.catalogUnavailable {
				r.Registry.Integrations["claude"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
					return nil, core.NewProviderAPIError(503, "unavailable", errors.New("unavailable"))
				}})
			}
			_, _, err = SwitchFactoryModelSourceInTransaction(t.Context(), r.Registry, r.Organization.ID.String(), factory.ID.String(), modelSourceAnthropic, "sk-test", "", "")
			require.NoError(t, err)
			policy, err := ListFactoryLLMModels(t.Context(), r.Organization.ID.String(), &pb.ListFactoryLLMModelsRequest{FactoryId: factory.ID.String(), Provider: models.UsageProviderAnthropic, FundingSource: models.UsageFundingSourceBYOK})
			require.NoError(t, err)
			expectedParent := scenario.organizationModels
			if expectedParent == nil {
				expectedParent = catalog
			}
			assert.ElementsMatch(t, expectedParent, codexLineModelIDs(policy.Parent))
			current, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
			require.NoError(t, err)
			for _, nodeID := range []string{"agent", planningAgentNodeID} {
				node := findIntakeNode(current.Nodes, nodeID)
				require.NotNil(t, node)
				assert.Equal(t, "runnerClaudeCode", node.ComponentName())
				assert.Equal(t, scenario.want, node.Configuration["model"])
			}
		})
	}
}

func Test__SwitchFactoryModelSource__CustomProviderRequiresBothFlags(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	live := *canvas.LiveVersionID
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))

	_, _, err = SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceCustom,
		"token",
		"https://models.example/v1",
		"openai-compatible",
	)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	assertCanvasLiveVersion(t, db, canvas.ID, live)
}

func Test__SwitchFactoryModelSource__CustomProviderRewritesAgents(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOKCustomProvider))
	stubProviderModels(r.Registry, models.CustomLLMAppName, []string{"zeta-model", "alpha-model"})

	changed, _, err := SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceCustom,
		"token",
		"https://models.example/v1/",
		"OpenAI-Compatible",
	)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{canvas.ID}, changed)
	assertAgentNode(t, db, canvas.ID, "runnerOpenRouter", "alpha-model", models.CustomLLMAppName)

	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	for i := range live.Nodes {
		if live.Nodes[i].ID != "agent" {
			continue
		}
		assert.Equal(t, models.UsageProviderCustom, live.Nodes[i].Configuration["llmProvider"])
	}

	var saved models.Integration
	require.NoError(t, db.Where("organization_id = ? AND app_name = ?", r.Organization.ID, models.CustomLLMAppName).First(&saved).Error)
	assert.Equal(t, "https://models.example/v1", saved.Configuration.Data()["baseURL"])
	assert.Equal(t, "openai-compatible", saved.Configuration.Data()["apiType"])
}

func Test__SwitchFactoryModelSource__CustomProviderRequiresTokenWhenURLChanges(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOKCustomProvider))
	stubProviderModels(r.Registry, models.CustomLLMAppName, []string{"alpha-model"})

	_, _, err = SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceCustom,
		"token",
		"https://models.example/v1",
		"openai-compatible",
	)
	require.NoError(t, err)

	var saved models.Integration
	require.NoError(t, db.Where("organization_id = ? AND app_name = ?", r.Organization.ID, models.CustomLLMAppName).First(&saved).Error)
	keptKey := saved.Configuration.Data()["apiKey"]

	_, _, err = SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceCustom,
		"",
		"https://other.example/v1",
		"openai-compatible",
	)
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))

	require.NoError(t, db.First(&saved, "id = ?", saved.ID).Error)
	assert.Equal(t, "https://models.example/v1", saved.Configuration.Data()["baseURL"])
	assert.Equal(t, keptKey, saved.Configuration.Data()["apiKey"])

	_, _, err = SwitchFactoryModelSourceInTransaction(
		t.Context(),
		r.Registry,
		r.Organization.ID.String(),
		factory.ID.String(),
		modelSourceCustom,
		"replacement-token",
		"https://other.example/v1",
		"openai",
	)
	require.NoError(t, err)
	require.NoError(t, db.First(&saved, "id = ?", saved.ID).Error)
	assert.Equal(t, "https://other.example/v1", saved.Configuration.Data()["baseURL"])
	assert.Equal(t, "openai", saved.Configuration.Data()["apiType"])
	assert.NotEqual(t, keptKey, saved.Configuration.Data()["apiKey"])
}

func TestSwitchFactoryModelSourceRejectsClaudeAndCodexBeforeFirstApplyWithHostedDefault(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	support.SetHostedDefaultModel(t, "sonnet")
	factory, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	awaiting, harness := true, models.FactoryOnboardingAgentHarnessSuperPlane
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		AwaitingFirstApply: &awaiting,
		AgentHarness:       &harness,
	}))
	connectClaudeForTest(t, db, orgID, r.User)
	codex, err := models.CreateCodexConnection(db, orgID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(codex).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle"),
	}).Error)

	for _, source := range []string{modelSourceClaudeSubscription, modelSourceSubscription} {
		t.Run(source, func(t *testing.T) {
			_, err := SwitchFactoryModelSource(ctx, r.Registry, orgID.String(), &pb.SwitchFactoryModelSourceRequest{
				Id: factory.ID.String(), Source: source, DefaultOwnerId: r.User.String(),
			})
			require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
			require.ErrorContains(t, err, "Choose hosted models or an API key")
			saved, err := models.FindFactory(db, orgID, factory.ID)
			require.NoError(t, err)
			assert.Empty(t, saved.SubscriptionProvider())
			assert.Equal(t, harness, saved.OnboardingConfigValue().AgentHarness)
		})
	}
}

func TestSwitchFactoryModelSourceSubscriptionRequiresConnectionAndAllowsHostedReturn(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	app := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	ctx := onboardingContext(r)
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "subscription", "", "", "", r.User.String())
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	unchanged, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.False(t, unchanged.OnboardingConfigValue().CodexSubscription)
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.True(t, saved.OnboardingConfigValue().CodexSubscription)
	live, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
	require.NoError(t, err)
	node := findIntakeNode(live.Nodes, "agent")
	require.NotNil(t, node)
	assert.Equal(t, "runnerCodex", node.ComponentName())
	assert.Equal(t, map[string]any{"source": "subscription"}, node.Configuration["credentials"])
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "hosted", "", "", "")
	require.NoError(t, err)
	saved, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.False(t, saved.OnboardingConfigValue().CodexSubscription)
	assertHostedAgentNode(t, db, app.ID)
	_, err = models.FindCodexConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
}

func TestSubscriptionSwitchReplacesAllIntakeDefaultsAtomically(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	ctx := onboardingContext(r)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	app := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	makeMember := func(connected bool) uuid.UUID {
		t.Helper()
		user := &models.User{ID: uuid.New(), OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: support.RandomName("member")}
		require.NoError(t, db.Create(user).Error)
		if connected {
			connection, err := models.CreateCodexConnection(db, r.Organization.ID, user.ID, time.Now())
			require.NoError(t, err)
			require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
		}
		return user.ID
	}
	connectedOwner, disconnectedOwner := makeMember(true), makeMember(false)
	intakes := []*pb.FactoryIntake{}
	for _, owner := range []string{"", disconnectedOwner.String(), connectedOwner.String()} {
		response, err := CreateFactoryIntake(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryIntakeRequest{FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_GITHUB_ISSUES, SkipInitialImport: true, Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: &owner}})
		require.NoError(t, err)
		intakes = append(intakes, response.Intake)
	}
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "subscription", "", "", "", connectedOwner.String())
	require.NoError(t, err)
	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, connectedOwner.String(), saved.OnboardingConfigValue().CodexDefaultOwnerID)
	for _, intake := range intakes {
		version, err := models.FindLiveCanvasVersionInTransaction(db, uuid.MustParse(intake.CanvasId))
		require.NoError(t, err)
		require.NotNil(t, version.OwnerID)
		assert.Equal(t, r.User, *version.OwnerID, "the acting admin remains the audit author")
	}
	// A future intake inherits the saved default; an explicit choice still wins.
	inherited, err := CreateFactoryIntake(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryIntakeRequest{FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_GITHUB_ISSUES, SkipInitialImport: true})
	require.NoError(t, err)
	assert.Equal(t, connectedOwner.String(), inherited.Intake.GetSettings().GetDefaultOwnerId())
	explicitOwner := makeMember(true).String()
	overridden, err := CreateFactoryIntake(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryIntakeRequest{FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_GITHUB_ISSUES, SkipInitialImport: true, Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: &explicitOwner}})
	require.NoError(t, err)
	assert.Equal(t, explicitOwner, overridden.Intake.GetSettings().GetDefaultOwnerId())
	selectedConnection, err := models.FindCodexConnection(db, r.Organization.ID, connectedOwner)
	require.NoError(t, err)
	require.NoError(t, selectedConnection.Disconnect(db, time.Now()))
	_, err = CreateFactoryIntake(ctx, onboardingDeps(r), r.Organization.ID.String(), &pb.CreateFactoryIntakeRequest{FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_GITHUB_ISSUES, SkipInitialImport: true})
	require.ErrorContains(t, err, "Select a default task owner")
	// A stale Models selection cannot activate a disconnected subscription.
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "subscription", "", "", "", connectedOwner.String())
	require.Error(t, err)
	require.NoError(t, db.Model(selectedConnection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("reconnected-bundle")}).Error)

	for i, expected := range []string{connectedOwner.String(), connectedOwner.String(), connectedOwner.String()} {
		assert.Equal(t, expected, liveIntakeNode(t, r.Organization.ID, intakes[i], intakeCreateNodeID).Configuration["defaultOwnerId"])
	}
	_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "hosted", "", "", "")
	require.NoError(t, err)
	assert.Equal(t, connectedOwner.String(), liveIntakeNode(t, r.Organization.ID, intakes[2], intakeCreateNodeID).Configuration["defaultOwnerId"])
	// A malformed intake must roll back the source and every earlier rewrite.
	intakeCanvas := uuid.MustParse(intakes[2].CanvasId)
	live, err := models.FindLiveCanvasVersionInTransaction(db, intakeCanvas)
	require.NoError(t, err)
	appLive, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
	require.NoError(t, err)
	originalNodes := slices.Clone(live.Nodes)
	for _, malformed := range []string{"missing creator", "ambiguous creators"} {
		t.Run(malformed, func(t *testing.T) {
			nodes := []models.Node{}
			for _, node := range originalNodes {
				if malformed == "missing creator" && node.ComponentName() == "createWorkOrder" {
					continue
				}
				nodes = append(nodes, node)
				if malformed == "ambiguous creators" && node.ComponentName() == "createWorkOrder" {
					duplicate := node
					duplicate.ID = "another-task-creator"
					nodes = append(nodes, duplicate)
				}
			}
			require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(nodes)).Error)
			_, _, err = SwitchFactoryModelSourceInTransaction(ctx, r.Registry, r.Organization.ID.String(), factory.ID.String(), "subscription", "", "", "", connectedOwner.String())
			require.Error(t, err)
			reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
			require.NoError(t, err)
			assert.False(t, reloaded.OnboardingConfigValue().CodexSubscription)
			assertCanvasLiveVersion(t, db, app.ID, appLive.ID)
			assertHostedAgentNode(t, db, app.ID)
		})
	}
}
