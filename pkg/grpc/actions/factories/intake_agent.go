package factories

import (
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// intakeAgentSpec pairs a BYOK runner with its integration. List order is the
// intake preference.
type intakeAgentSpec struct {
	component      string
	integrationApp string
	model          string
	llmProvider    string
}

var intakeAgentSpecs = []intakeAgentSpec{
	{
		component:      "runnerClaudeCode",
		integrationApp: "claude",
		model:          "claude-opus-5-5",
	},
	{
		component:      "runnerCodex",
		integrationApp: "openai",
		model:          "gpt-5",
	},
	{
		component:      "runnerOpenRouter",
		integrationApp: "openrouter",
		model:          "anthropic/claude-sonnet-4-6",
	},
	{
		component:      "runnerOpenRouter",
		integrationApp: models.CustomLLMAppName,
		llmProvider:    models.UsageProviderCustom,
	},
}

// intakeAgent is the runner a generated analysis node uses.
type intakeAgent struct {
	CursorVariant  string
	Component      string
	Credentials    map[string]any
	Model          string
	LLMProvider    string
	RequestedModel *string
}

func (a *intakeAgent) component() string {
	if a == nil || a.Component == "" {
		return intakeAgentSpecs[0].component
	}
	return a.Component
}

func (a *intakeAgent) credentials() map[string]any {
	if a == nil {
		return nil
	}
	return a.Credentials
}

func (a *intakeAgent) model() string {
	// Subscription models resolve against the task owner at dispatch.
	if a != nil && a.subscription() {
		return ""
	}
	if a != nil && a.Component == models.SuperPlaneRunnerComponent {
		return ""
	}
	if a != nil && a.Model != "" {
		return a.Model
	}
	if a != nil && (a.LLMProvider == models.UsageProviderCustom || a.LLMProvider == models.UsageProviderBedrock) {
		return ""
	}
	return defaultIntakeAgentModel(a.component())
}

func defaultIntakeAgentModel(component string) string {
	index := slices.IndexFunc(intakeAgentSpecs, func(spec intakeAgentSpec) bool {
		return spec.component == component
	})
	if index < 0 {
		return ""
	}
	return intakeAgentSpecs[index].model
}

func (a *intakeAgent) checkSubscriptionFeature(tx *gorm.DB, factory *models.Factory) error {
	if a.subscription() && a.Component == models.CursorRunnerComponent {
		return models.CheckCursorFeature(tx, factory.OrganizationID)
	}
	return nil
}

func (a *intakeAgent) subscription() bool {
	if a == nil {
		return false
	}
	source, _ := a.Credentials["source"].(string)
	return source == runner.CredentialsSourceSubscription
}

func (a *intakeAgent) usesOtherSubscriptionProvider(provider models.SubscriptionProvider) bool {
	return a.subscription() && models.SubscriptionProviderForRunner(a.Component) != provider
}

// resolveIntakeAgent picks the workspace agent. A SuperPlane harness from
// setup uses Run SuperPlane Agent and ignores organization BYOK keys.
// Older workspaces with no harness still fall back to those installations.
func resolveIntakeAgent(tx *gorm.DB, factory *models.Factory) *intakeAgent {
	reads := factoryAutomationReads(tx, factory)
	if reads == nil {
		return resolveIntakeAgentUncached(tx, factory)
	}
	if !reads.agentResolved {
		reads.agent = resolveIntakeAgentUncached(tx, factory)
		reads.agentResolved = true
	}
	return cloneFactoryAutomationAgent(reads.agent)
}

func resolveIntakeAgentUncached(tx *gorm.DB, factory *models.Factory) *intakeAgent {
	config := factory.OnboardingConfigValue()
	if agent := subscriptionIntakeAgent(factory); agent != nil {
		return agent
	}
	if agent := fillCustomProviderModel(tx, factory, intakeAgentFromSetup(tx, factory, config.AgentIntegrationID)); agent != nil {
		return agent
	}

	if config.AgentHarness == models.FactoryOnboardingAgentHarnessSuperPlane {
		return intakeAgentFromHostedProvider(tx, factory)
	}

	if agent := fillCustomProviderModel(tx, factory, intakeAgentFromInstallations(tx, factory)); agent != nil {
		return agent
	}

	return intakeAgentFromHostedProvider(tx, factory)
}

// intakeAgentFromSetup reads the agent recorded in workspace setup.
func intakeAgentFromSetup(tx *gorm.DB, factory *models.Factory, integrationID string) *intakeAgent {
	if strings.TrimSpace(integrationID) == "" {
		return nil
	}

	id, err := uuid.Parse(integrationID)
	if err != nil {
		log.Warnf("factory %s: intake ignores the setup agent, invalid integration id %q", factory.ID, integrationID)
		return nil
	}

	integration, err := factoryAutomationIntegrationByID(tx, factory.OrganizationID, id)
	if err != nil {
		log.Warnf("factory %s: intake ignores the setup agent, integration %s not found: %v", factory.ID, id, err)
		return nil
	}

	agent := intakeAgentFromIntegration(integration)
	if agent == nil {
		return nil
	}
	config := factory.OnboardingConfigValue()
	if config.InitialAgentModel != "" {
		agent.Model = config.InitialAgentModel
		if factory.IsAwaitingFirstApply() {
			return agent
		}
	}
	appID, err := uuid.Parse(config.ProvisionedAppID)
	if err != nil {
		return agent
	}
	var app *models.Canvas
	if reads := factoryAutomationReads(tx, factory); reads != nil {
		for i := range reads.canvases {
			if reads.canvases[i].ID == appID {
				app = &reads.canvases[i]
				break
			}
		}
		if app == nil {
			return agent
		}
	} else {
		app, err = models.FindCanvasInTransaction(tx, factory.OrganizationID, appID)
	}
	if err != nil || app.FactoryID == nil || *app.FactoryID != factory.ID || app.LiveVersionID == nil {
		return agent
	}
	var version *models.CanvasVersion
	if reads := factoryAutomationReads(tx, factory); reads != nil {
		version = reads.versions[appID]
		if version == nil {
			return agent
		}
	} else {
		version, err = models.FindLiveCanvasVersionInTransaction(tx, appID)
	}
	if err != nil {
		log.WithError(err).Warnf("factory %s: intake cannot read the provisioned agent model", factory.ID)
		return agent
	}
	provisioned := intakeAgentFromCanvasNodes(version.Nodes)
	if provisioned == nil || provisioned.Component != agent.Component || provisioned.Model == "" {
		return agent
	}
	credentials := provisioned.Credentials
	ref, _ := credentials["integration"].(map[string]any)
	if credentials["source"] == runner.CredentialsSourceIntegration && ref["name"] == integration.InstallationName {
		agent.Model = provisioned.Model
	}
	return agent
}

// intakeAgentFromInstallations takes the first ready agent installation.
func intakeAgentFromInstallations(tx *gorm.DB, factory *models.Factory) *intakeAgent {
	integrations, err := factoryAutomationIntegrations(tx, factory.OrganizationID)
	if err != nil {
		log.Warnf("factory %s: intake cannot read the installations of the organization: %v", factory.ID, err)
		return nil
	}

	selected := preferredAgentIntegration(integrations)
	if selected == nil {
		return nil
	}
	return intakeAgentFromIntegration(selected)
}

func preferredAgentIntegration(integrations []models.Integration) *models.Integration {
	for _, spec := range intakeAgentSpecs {
		for i := range integrations {
			if integrations[i].AppName == spec.integrationApp && integrations[i].State == models.IntegrationStateReady {
				return &integrations[i]
			}
		}
	}
	return nil
}

// intakeAgentFromHostedProvider uses Run SuperPlane Agent when no integration
// is available and the instance has a SuperPlane agent model.
func intakeAgentFromHostedProvider(tx *gorm.DB, factory *models.Factory) *intakeAgent {
	reads := factoryAutomationReads(tx, factory)
	if reads == nil {
		return intakeAgentFromHostedProviderUncached(tx, factory)
	}
	if !reads.hostedAgentResolved {
		reads.hostedAgent = intakeAgentFromHostedProviderUncached(tx, factory)
		reads.hostedAgentResolved = true
	}
	return cloneFactoryAutomationAgent(reads.hostedAgent)
}

func intakeAgentFromHostedProviderUncached(tx *gorm.DB, factory *models.Factory) *intakeAgent {
	defaultModel, err := models.GetInstallationDefaultHostedLLMModel(tx)
	if err != nil {
		log.Warnf("factory %s: intake cannot read the SuperPlane agent model: %v", factory.ID, err)
		return nil
	}
	if !defaultModel.IsSet() {
		return nil
	}
	if err := models.AssertDefaultHostedLLMModelAllowed(tx, defaultModel); err != nil {
		return nil
	}

	return &intakeAgent{
		Component: models.SuperPlaneRunnerComponent,
	}
}

// factoryVCSProviderOrDefault returns the workspace Git host for clone
// generation. A nil factory means GitHub, matching resolveVCSInstallationName.
func factoryVCSProviderOrDefault(factory *models.Factory) string {
	if factory == nil {
		return ""
	}
	return factory.OnboardingConfigValue().EffectiveVCSProvider()
}

// resolveVCSInstallationName returns the integration name that runner steps
// read repository credentials from.
func resolveVCSInstallationName(tx *gorm.DB, factory *models.Factory) string {
	reads := factoryAutomationReads(tx, factory)
	if reads == nil {
		return resolveVCSInstallationNameUncached(tx, factory)
	}
	if !reads.vcsResolved {
		reads.vcsName = resolveVCSInstallationNameUncached(tx, factory)
		reads.vcsResolved = true
	}
	return reads.vcsName
}

func resolveVCSInstallationNameUncached(tx *gorm.DB, factory *models.Factory) string {
	if tx == nil || factory == nil {
		return intakeGitHubAppName
	}

	if factory.OnboardingConfigValue().EffectiveVCSProvider() == models.ProviderBitbucket {
		return bitbucketInstallationNameFromVCS(tx, factory)
	}

	if strings.TrimSpace(factory.OnboardingConfigValue().VCSIntegrationID) != "" {
		if name := githubInstallationNameFromVCS(tx, factory); name != "" {
			return name
		}
		return intakeGitHubAppName
	}

	integrations, err := factoryAutomationIntegrations(tx, factory.OrganizationID)
	if err != nil {
		log.Warnf("factory %s: backlog cannot read GitHub installations: %v", factory.ID, err)
		return intakeGitHubAppName
	}

	for i := range integrations {
		if integrations[i].AppName != intakeGitHubAppName {
			continue
		}
		if integrations[i].State != models.IntegrationStateReady {
			continue
		}
		if name := strings.TrimSpace(integrations[i].InstallationName); name != "" {
			return name
		}
	}

	return intakeGitHubAppName
}

func githubInstallationNameFromVCS(tx *gorm.DB, factory *models.Factory) string {
	integrationID := strings.TrimSpace(factory.OnboardingConfigValue().VCSIntegrationID)
	if integrationID == "" {
		return ""
	}

	integration := findIntakeGitHubIntegration(tx, factory, integrationID)
	if integration == nil || integration.State != models.IntegrationStateReady {
		return ""
	}

	return strings.TrimSpace(integration.InstallationName)
}

func bitbucketInstallationNameFromVCS(tx *gorm.DB, factory *models.Factory) string {
	id, err := uuid.Parse(strings.TrimSpace(factory.OnboardingConfigValue().VCSIntegrationID))
	if err != nil {
		return models.ProviderBitbucket
	}
	integration, err := factoryAutomationIntegrationByID(tx, factory.OrganizationID, id)
	if err != nil || integration.AppName != models.ProviderBitbucket {
		return models.ProviderBitbucket
	}
	if name := strings.TrimSpace(integration.InstallationName); name != "" {
		return name
	}
	return models.ProviderBitbucket
}

func intakeAgentFromIntegration(integration *models.Integration) *intakeAgent {
	if integration.State != models.IntegrationStateReady {
		return nil
	}
	// Bedrock only runs when an operator selects it explicitly.
	if integration.AppName == models.UsageProviderBedrock {
		return &intakeAgent{Component: "runnerOpenRouter", LLMProvider: models.UsageProviderBedrock, Credentials: map[string]any{
			"source": runner.CredentialsSourceIntegration, "integration": map[string]any{"name": integration.InstallationName},
		}}
	}

	index := slices.IndexFunc(intakeAgentSpecs, func(spec intakeAgentSpec) bool {
		return spec.integrationApp == integration.AppName
	})
	if index < 0 {
		return nil
	}

	return &intakeAgent{
		Component: intakeAgentSpecs[index].component,
		Credentials: map[string]any{
			"source":      runner.CredentialsSourceIntegration,
			"integration": map[string]any{"name": integration.InstallationName},
		},
		Model:       intakeAgentSpecs[index].model,
		LLMProvider: intakeAgentSpecs[index].llmProvider,
	}
}

func (a *intakeAgent) applyLLMProvider(configuration map[string]any) {
	if a == nil || configuration == nil {
		return
	}
	if a.CursorVariant != "" {
		configuration["cursorVariant"] = a.CursorVariant
	}
	if a.RequestedModel != nil {
		configuration[models.AutomationRequestedModelKey] = *a.RequestedModel
	}
	if a.LLMProvider == models.UsageProviderCustom || a.LLMProvider == models.UsageProviderBedrock {
		configuration["llmProvider"] = a.LLMProvider
	}
}

func fillCustomProviderModel(tx *gorm.DB, factory *models.Factory, agent *intakeAgent) *intakeAgent {
	if agent == nil || (agent.LLMProvider != models.UsageProviderCustom && agent.LLMProvider != models.UsageProviderBedrock) || strings.TrimSpace(agent.Model) != "" {
		return agent
	}
	if model := explicitProviderModelFromFactory(tx, factory, agent.LLMProvider); model != "" {
		agent.Model = model
		return agent
	}
	if tx == nil || factory == nil {
		return agent
	}
	ids, err := models.ResolveSelectableLLMModels(tx, factory.OrganizationID, &factory.ID, agent.LLMProvider, models.UsageFundingSourceBYOK)
	if err != nil || len(ids) == 0 {
		return agent
	}
	sort.Strings(ids)
	agent.Model = ids[0]
	return agent
}

func explicitProviderModelFromFactory(tx *gorm.DB, factory *models.Factory, llmProvider string) string {
	if tx == nil || factory == nil {
		return ""
	}
	var canvases []models.Canvas
	if reads := factoryAutomationReads(tx, factory); reads != nil {
		canvases = reads.canvases
	} else {
		var err error
		canvases, err = factory.ListCanvases(tx)
		if err != nil {
			return ""
		}
	}
	for i := range canvases {
		if canvases[i].LiveVersionID == nil {
			continue
		}
		var version *models.CanvasVersion
		if reads := factoryAutomationReads(tx, factory); reads != nil {
			version = reads.versions[canvases[i].ID]
			if version == nil {
				continue
			}
		} else {
			var err error
			version, err = models.FindLiveCanvasVersionInTransaction(tx, canvases[i].ID)
			if err != nil {
				continue
			}
		}
		for _, node := range version.Nodes {
			if node.ComponentName() != "runnerOpenRouter" {
				continue
			}
			provider, _ := node.Configuration["llmProvider"].(string)
			if provider != llmProvider {
				continue
			}
			if model := strings.TrimSpace(configString(node.Configuration, "model")); model != "" {
				return model
			}
		}
	}
	return ""
}
