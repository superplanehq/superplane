package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__ResolveIntakeAgent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	t.Cleanup(func() {
		_, err := models.UpdateInstallationLLMSettings(database.Conn(), models.InstallationLLMSettings{})
		require.NoError(t, err)
	})

	newFactoryIn := func(t *testing.T, organizationID uuid.UUID) *models.Factory {
		t.Helper()
		factory, err := models.CreateFactory(db, organizationID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		return factory
	}

	t.Run("the intake scores with the agent the setup recorded", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		agentID := createReadyOnboardingIntegration(t, organization.ID, "openai")
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentIntegrationID: &agentID,
		}))

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, "runnerCodex", agent.Component)
		assert.Equal(t, runner.CredentialsSourceIntegration, agent.Credentials["source"])
		assert.Equal(t, integrationName(t, organization.ID, agentID), integrationRefName(t, agent))
	})

	t.Run("an agent on an installation still names the model it runs", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)

		for app, model := range map[string]string{"claude": "claude-opus-5-5", "openai": "gpt-5"} {
			factory := newFactoryIn(t, organization.ID)
			agentID := createReadyOnboardingIntegration(t, organization.ID, app)
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				AgentIntegrationID: &agentID,
			}))

			agent := resolveIntakeAgent(db, factory)
			require.NotNil(t, agent)
			assert.Equal(t, model, agent.Model, "installation %s", app)
		}
	})

	t.Run("planning uses the model selected on the provisioned app", func(t *testing.T) {
		factory := newFactoryIn(t, r.Organization.ID)
		agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
		app := createLineAppWithRunner(t, r, factory.ID, "runnerClaudeCode", "integration", "claude-haiku-4-5-20251001")
		version, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
		require.NoError(t, err)
		nodes := version.Nodes
		nodes[1].Configuration["credentials"] = map[string]any{
			"source":      "integration",
			"integration": map[string]any{"name": integrationName(t, r.Organization.ID, agentID)},
		}
		require.NoError(t, db.Model(version).Update("nodes", datatypes.NewJSONSlice(nodes)).Error)
		appID := app.ID.String()
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentIntegrationID: &agentID,
			ProvisionedAppID:   &appID,
		}))

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		canvas := buildBacklogCanvas(backlogCanvasRequest{Agent: agent})
		node := findYAMLNode(t, canvas, backlogRefinementNodeID)
		assert.Equal(t, "claude-haiku-4-5-20251001", node.Configuration["model"])
		assert.Equal(t, integrationName(t, r.Organization.ID, agentID), integrationRefName(t, agent))

		nodes[1].Configuration["credentials"] = map[string]any{
			"source": "integration", "integration": map[string]any{"name": "another-key"},
		}
		require.NoError(t, db.Model(version).Update("nodes", datatypes.NewJSONSlice(nodes)).Error)
		assert.Equal(t, intakeAgentSpecs[0].model, resolveIntakeAgent(db, factory).Model)
	})

	t.Run("OpenRouter needs the model the runner asks for", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		agentID := createReadyOnboardingIntegration(t, organization.ID, "openrouter")
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentIntegrationID: &agentID,
		}))

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, "runnerOpenRouter", agent.Component)
		assert.NotEmpty(t, agent.Model)
	})

	t.Run("a custom provider runs through OpenCode", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		agentID := createReadyOnboardingIntegration(t, organization.ID, models.CustomLLMAppName)
		require.NoError(t, models.EnableExperimentalFeature(organization.ID, features.FeatureOrganizationBYOK))
		require.NoError(t, models.EnableExperimentalFeature(organization.ID, features.FeatureOrganizationBYOKCustomProvider))
		_, err := models.UpsertOrganizationBYOKModelAllowlist(
			db,
			organization.ID,
			models.UsageProviderCustom,
			datatypes.JSONSlice[string]{"zeta-model", "alpha-model"},
		)
		require.NoError(t, err)
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentIntegrationID: &agentID,
		}))

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, "runnerOpenRouter", agent.Component)
		assert.Equal(t, models.UsageProviderCustom, agent.LLMProvider)
		assert.Equal(t, "alpha-model", agent.Model)
	})

	t.Run("an agent without a runner falls back to the installations", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		cursorID := createReadyOnboardingIntegration(t, organization.ID, "cursor")
		claudeID := createReadyOnboardingIntegration(t, organization.ID, "claude")
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentIntegrationID: &cursorID,
		}))

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, "runnerClaudeCode", agent.Component)
		assert.Equal(t, integrationName(t, organization.ID, claudeID), integrationRefName(t, agent))
	})

	t.Run("a setup without an agent uses the installations of the organization", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		claudeID := createReadyOnboardingIntegration(t, organization.ID, "claude")

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, "runnerClaudeCode", agent.Component)
		assert.Equal(t, integrationName(t, organization.ID, claudeID), integrationRefName(t, agent))
	})

	t.Run("a SuperPlane harness ignores organization installations", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		createReadyOnboardingIntegration(t, organization.ID, "claude")
		enableHostedSuperPlaneAgent(t, db)

		harness := models.FactoryOnboardingAgentHarnessSuperPlane
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentHarness: &harness,
		}))

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, models.SuperPlaneRunnerComponent, agent.Component)
		assert.Empty(t, agent.Credentials)
		assert.Empty(t, agent.Model)
	})

	t.Run("an organization without an installation runs on the SuperPlane agent", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		enableHostedSuperPlaneAgent(t, db)

		agent := resolveIntakeAgent(db, factory)
		require.NotNil(t, agent)
		assert.Equal(t, models.SuperPlaneRunnerComponent, agent.Component)
		assert.Empty(t, agent.Credentials)
		assert.Empty(t, agent.Model)
	})

	t.Run("hosted intake needs the instance SuperPlane agent model", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		clearHostedLLMProviders(t, db)
		_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
			Provider:      models.UsageProviderAnthropic,
			Enabled:       true,
			APIKey:        []byte("test-hosted-key"),
			AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
		})
		require.NoError(t, err)

		_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{})
		require.NoError(t, err)

		agent := resolveIntakeAgent(db, factory)
		assert.Nil(t, agent)
	})

	t.Run("a workspace with no agent at all leaves the node incomplete", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		clearHostedLLMProviders(t, db)

		assert.Nil(t, resolveIntakeAgent(db, factory))
	})

	t.Run("an installation that is not ready cannot authenticate the runner", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		clearHostedLLMProviders(t, db)
		integration, err := models.CreateIntegration(
			uuid.New(),
			organization.ID,
			"claude",
			support.RandomName("claude"),
			map[string]any{},
		)
		require.NoError(t, err)
		agentID := integration.ID.String()
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			AgentIntegrationID: &agentID,
		}))

		assert.Nil(t, resolveIntakeAgent(db, factory))
	})
}

func Test__ResolveVCSInstallationName(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	newFactoryIn := func(t *testing.T, organizationID uuid.UUID) *models.Factory {
		t.Helper()
		factory, err := models.CreateFactory(db, organizationID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		return factory
	}

	t.Run("uses the workspace VCS installation when several GitHub installs are ready", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		firstID := createReadyOnboardingIntegration(t, organization.ID, "github")
		chosenID := createReadyOnboardingIntegration(t, organization.ID, "github")
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			VCSIntegrationID: &chosenID,
		}))

		assert.Equal(t, integrationName(t, organization.ID, chosenID), resolveVCSInstallationName(db, factory))
		assert.NotEqual(t, integrationName(t, organization.ID, firstID), resolveVCSInstallationName(db, factory))
	})

	t.Run("falls back to a ready GitHub install when setup has no VCS", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		githubID := createReadyOnboardingIntegration(t, organization.ID, "github")

		assert.Equal(t, integrationName(t, organization.ID, githubID), resolveVCSInstallationName(db, factory))
	})

	t.Run("does not use another GitHub install when the workspace VCS is not ready", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		vcs, err := models.CreateIntegration(
			uuid.New(),
			organization.ID,
			"github",
			support.RandomName("github"),
			map[string]any{},
		)
		require.NoError(t, err)
		otherID := createReadyOnboardingIntegration(t, organization.ID, "github")
		vcsID := vcs.ID.String()
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			VCSIntegrationID: &vcsID,
		}))

		assert.Equal(t, intakeGitHubAppName, resolveVCSInstallationName(db, factory))
		assert.NotEqual(t, integrationName(t, organization.ID, otherID), resolveVCSInstallationName(db, factory))
	})

	t.Run("uses the Bitbucket installation for a Bitbucket workspace", func(t *testing.T) {
		organization := support.CreateOrganization(t, r, r.User)
		factory := newFactoryIn(t, organization.ID)
		createReadyOnboardingIntegration(t, organization.ID, "github")
		bitbucketID := createReadyOnboardingIntegration(t, organization.ID, "bitbucket")
		provider := models.ProviderBitbucket
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			VCSIntegrationID: &bitbucketID,
			VCSProvider:      &provider,
		}))

		assert.Equal(t, integrationName(t, organization.ID, bitbucketID), resolveVCSInstallationName(db, factory))
	})
}

func Test__IntakeAgentModel(t *testing.T) {
	t.Run("keeps the model the agent carries", func(t *testing.T) {
		agent := &intakeAgent{Component: "runnerCodex", Model: "gpt-5-mini"}
		assert.Equal(t, "gpt-5-mini", agent.model())
	})

	t.Run("takes the default of the runner when the agent names none", func(t *testing.T) {
		agent := &intakeAgent{Component: "runnerCodex"}
		assert.Equal(t, "gpt-5", agent.model())
	})

	t.Run("an intake without an agent takes the default of the default runner", func(t *testing.T) {
		var agent *intakeAgent
		assert.Equal(t, intakeAgentSpecs[0].model, agent.model())
	})

	t.Run("a runner an intake cannot score with has no model to name", func(t *testing.T) {
		agent := &intakeAgent{Component: "runnerBash"}
		assert.Empty(t, agent.model())
	})

	t.Run("a ChatGPT subscription keeps the model unset", func(t *testing.T) {
		agent := &intakeAgent{
			Component:   "runnerCodex",
			Credentials: map[string]any{"source": runner.CredentialsSourceSubscription},
			Model:       "gpt-5",
		}
		assert.Empty(t, agent.model())
		template := factoryTemplateAgentFromIntake(agent)
		require.NotNil(t, template)
		assert.Equal(t, "runnerCodex", template.component)
		assert.Equal(t, runner.CredentialsSourceSubscription, template.credentialSource)
		assert.Empty(t, template.model)
	})
}

func enableHostedSuperPlaneAgent(t *testing.T, db *gorm.DB) {
	t.Helper()

	clearHostedLLMProviders(t, db)
	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("test-hosted-key"),
		ManagementKey: []byte("test-provisioning-key"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-haiku-4-6", "claude-opus-4-6", "claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	provider := models.UsageProviderOpenRouter
	model := "claude-sonnet-4-6"
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: &provider,
		DefaultHostedModel:    &model,
	})
	require.NoError(t, err)
}

func integrationName(t *testing.T, organizationID uuid.UUID, integrationID string) string {
	t.Helper()

	integration, err := models.FindIntegrationInTransaction(
		database.DB(t.Context()),
		organizationID,
		uuid.MustParse(integrationID),
	)
	require.NoError(t, err)

	return integration.InstallationName
}

func integrationRefName(t *testing.T, agent *intakeAgent) string {
	t.Helper()

	ref, ok := agent.Credentials["integration"].(map[string]any)
	require.True(t, ok, "credentials have no integration reference")
	name, ok := ref["name"].(string)
	require.True(t, ok, "integration reference has no name")

	return name
}

func TestAssistantAgentUsesCredentialsForTheRequestedComponent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	openRouterID := createReadyOnboardingIntegration(t, r.Organization.ID, "openrouter")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AgentIntegrationID: &openRouterID}))
	claudeID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")

	require.NoError(t, db.Model(factory).Update("assistant", datatypes.JSON([]byte(`{"agent":"claude"}`))).Error)
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)

	agent := assistantAgent(db, reloaded)
	require.NotNil(t, agent)
	assert.Equal(t, "runnerClaudeCode", agent.Component)
	assert.Equal(t, integrationName(t, r.Organization.ID, claudeID), integrationRefName(t, agent))
	assert.NotEqual(t, integrationName(t, r.Organization.ID, openRouterID), integrationRefName(t, agent))
}

func TestIntakeAgentModelKeepsARequestedHostedModel(t *testing.T) {
	agent := &intakeAgent{Component: models.SuperPlaneRunnerComponent, Model: "openai/gpt-4.1"}
	assert.Equal(t, "openai/gpt-4.1", agent.model())
	configuration := intakeRunnerConfiguration(agent, "")
	assert.Equal(t, "openai/gpt-4.1", configuration["model"])
}
