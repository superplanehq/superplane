package factories

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

var automationHarnesses = map[automationspec.Harness]string{
	automationspec.SuperPlane: models.SuperPlaneRunnerComponent,
	automationspec.ClaudeCode: "runnerClaudeCode",
	automationspec.Cursor:     models.CursorRunnerComponent,
	automationspec.Codex:      "runnerCodex",
	automationspec.OpenRouter: "runnerOpenRouter",
}

func configuredAutomationAgent(tx *gorm.DB, factory *models.Factory, live *models.CanvasVersion) *intakeAgent {
	workspace := resolveIntakeAgent(tx, factory)
	if live == nil {
		return workspace
	}
	for _, node := range live.Nodes {
		if models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
			return workspace
		}
	}
	current := intakeAgentFromCanvasNodes(live.Nodes)
	if current == nil {
		return nil
	}
	if workspace != nil && workspace.Component == current.Component && reflect.DeepEqual(workspace.Credentials, current.Credentials) {
		return workspace
	}
	// Keep the saved source. An omitted model uses that source's default.
	current.Model = ""
	return current
}

func resolveAutomationAgent(tx *gorm.DB, factory *models.Factory, source *automationspec.Document, live *models.CanvasVersion, callerID uuid.UUID) (*intakeAgent, error) {
	settings := source.Agent
	usesScriptRunner := settings == nil || ((settings.Harness == "" || settings.Harness == automationspec.SuperPlane) &&
		settings.Credentials == nil && settings.Model == "" && !settings.EnableReviewer)
	// A reviewer script needs the same model source as a prompt.
	if usesScriptRunner && !slices.ContainsFunc(source.Steps, func(s automationspec.Step) bool { return s.Prompt != "" }) {
		return &intakeAgent{Component: models.SuperPlaneRunnerComponent}, nil
	}
	agent := configuredAutomationAgent(tx, factory, live)
	if agent == nil && source.Agent != nil && source.Agent.Model != "" && factory.OnboardingConfigValue().AgentHarness == models.FactoryOnboardingAgentHarnessSuperPlane {
		agent = &intakeAgent{Component: models.SuperPlaneRunnerComponent}
	}
	if agent == nil {
		if live != nil {
			return nil, unrepresentableAutomationCanvas()
		}
		return nil, source.Diagnostic("agent", "Configure an agent for this workspace.")
	}
	configured, err := automationAgentDefinition(agent)
	if err != nil {
		return nil, err
	}
	if settings != nil {
		if settings.Harness != "" && settings.Harness != configured.Harness {
			return nil, source.Diagnostic("agent.harness", "Use the configured agent. Change the model source in workspace settings.")
		}
		if settings.Credentials != nil && (configured.Credentials == nil || *settings.Credentials != *configured.Credentials) {
			return nil, source.Diagnostic("agent.credentials", "Use the configured credentials. Change the model source in workspace settings.")
		}
	}
	if agent.Credentials["source"] == runner.CredentialsSourceIntegration {
		integration, _ := agent.Credentials["integration"].(map[string]any)
		connection, err := factoryAutomationIntegrationByName(tx, factory.OrganizationID, configString(integration, "name"))
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if connection == nil || connection.State != models.IntegrationStateReady {
			return nil, source.Diagnostic("agent", "Reconnect the configured agent in this workspace.")
		}
		installed := intakeAgentFromIntegration(connection)
		if installed == nil || installed.Component != agent.Component {
			return nil, source.Diagnostic("agent", "The configured connection must support this agent.")
		}
		agent.LLMProvider = installed.LLMProvider
	}
	if agent.LLMProvider == models.UsageProviderBedrock && settings != nil && settings.EnableReviewer {
		return nil, source.Diagnostic("agent.enableReviewer", "The optional reviewer is unavailable with Amazon Bedrock.")
	}
	if err := agent.checkSubscriptionFeature(tx, factory); err != nil {
		return nil, err
	}
	if agent.usesOtherSubscriptionProvider(factory.SubscriptionProvider()) {
		return nil, source.Diagnostic("agent", "Configure the matching subscription in workspace settings.")
	}
	requested := ""
	agent.CursorVariant = ""
	if settings != nil {
		requested = strings.TrimSpace(settings.Model)
		if settings.ThinkingLevel != "" && agent.Component == models.CursorRunnerComponent {
			return nil, source.Diagnostic("agent.thinking_level", "Select a Grok Build variant instead of a thinking level.")
		}
		agent.CursorVariant = settings.CursorVariant
	}
	if err := resolvePortableAgentModel(tx, factory, agent, requested, callerID); err != nil {
		if isAutomationModelValidationError(err) {
			return nil, source.Diagnostic("agent.model", err.Error())
		}
		return nil, err
	}
	return agent, nil
}

func resolvePortableAgentModel(tx *gorm.DB, factory *models.Factory, agent *intakeAgent, requested string, ownerID uuid.UUID) error {
	config := map[string]any{"credentials": agent.credentials()}
	agent.applyLLMProvider(config)
	portable, err := models.PortableAutomationModelID(requested, automationAgentProvider(agent))
	if err != nil {
		return err
	}
	if agent.CursorVariant != "" && (agent.Component != models.CursorRunnerComponent || portable == "") {
		return models.ErrCursorVariantUnavailable
	}
	if portable == "" && agent.subscription() {
		agent.RequestedModel = &portable
		agent.Model = ""
		return nil // The task owner supplies the subscription default at dispatch.
	}
	if agent.subscription() {
		ownerID, err = customAutomationModelOwner(tx, factory, ownerID)
		if err != nil {
			return err
		}
	}
	route, err := resolveFactoryAutomationModel(tx, factory, agent.Component, config, portable, ownerID)
	if err != nil {
		return err
	}
	if agent.CursorVariant != "" {
		selection, err := factoryAutomationCursorCatalog(tx, factory, ownerID)
		if err != nil {
			return err
		}
		if _, err := selection.Choice(route.Model, agent.CursorVariant); err != nil {
			return err
		}
	}
	agent.RequestedModel = &portable
	agent.Model = automationRouteModel(route)
	if portable == "" && agent.Component == models.SuperPlaneRunnerComponent {
		// Persist inheritance independently of the current provider default.
		agent.Model = ""
	}
	return nil
}

func customAutomationModelOwner(tx *gorm.DB, factory *models.Factory, callerID uuid.UUID) (uuid.UUID, error) {
	defaultOwner := factory.OnboardingConfigValue().CodexDefaultOwnerID
	return factoryAutomationPolicy(tx, factory, "custom-model-owner", []any{callerID, defaultOwner}, func() (uuid.UUID, error) {
		caller, err := models.FindActiveUserByIDInTransaction(tx, factory.OrganizationID.String(), callerID.String())
		if err != nil {
			return uuid.Nil, err
		}
		if !caller.IsManagedService() && factory.SubscriptionProvider() != models.SubscriptionProviderCursor {
			return callerID, nil
		}
		// Configuration sync has an audit actor, while the workspace supplies the subscription.
		ownerID, err := uuid.Parse(defaultOwner)
		if err != nil || ownerID == uuid.Nil {
			return uuid.Nil, models.ErrSubscriptionOwnerRequired
		}
		return ownerID, nil
	})
}

func resolveFactoryAutomationModel(tx *gorm.DB, factory *models.Factory, component string, configuration map[string]any, requested string, ownerID uuid.UUID) (models.AutomationModelRoute, error) {
	cachedModel := ""
	credentials, _ := configuration["credentials"].(map[string]any)
	if requested == "" && component != models.SuperPlaneRunnerComponent && (credentials["source"] == "integration" || credentials["source"] == "secret") {
		cachedModel = configString(configuration, "model")
	}
	inputs := []any{component, configuration["credentials"], configuration["llmProvider"], configuration["hostedProvider"], requested, ownerID, cachedModel}
	return factoryAutomationPolicy(tx, factory, "automation-model", inputs, func() (models.AutomationModelRoute, error) {
		return models.ResolveAutomationModel(tx, factory.OrganizationID, &factory.ID, ownerID, component, configuration, requested)
	})
}

func isAutomationModelValidationError(err error) bool {
	for _, validationError := range []error{
		models.ErrSelectableLLMModelIncomplete, models.ErrSelectableLLMModelNotAllowed,
		models.ErrAutomationModelUnavailable, models.ErrAutomationModelAmbiguous,
		models.ErrSuperPlaneRunnerNoModel, models.ErrSuperPlaneRunnerModelNotAllowed,
		models.ErrBYOKAccessDenied,
	} {
		if errors.Is(err, validationError) {
			return true
		}
	}
	return models.IsPermanentSubscriptionAdmissionError(err)
}

func automationAgentProvider(agent *intakeAgent) string {
	if agent.LLMProvider != "" {
		return agent.LLMProvider
	}
	provider, _ := runnerComponentProvider(agent.Component)
	return provider
}

func automationRouteModel(route models.AutomationModelRoute) string {
	if route.FundingSource == models.UsageFundingSourceHosted {
		return models.FormatSelectableLLMModelKey(route.FundingSource, route.Provider, route.Model)
	}
	return route.Model
}

func automationAgentDefinition(agent *intakeAgent) (*automationspec.Agent, error) {
	if agent == nil {
		return nil, unrepresentableAutomationCanvas()
	}
	for harness, component := range automationHarnesses {
		if component != agent.Component {
			continue
		}
		result := &automationspec.Agent{Harness: harness, Model: agent.Model, CursorVariant: agent.CursorVariant}
		source := configString(agent.Credentials, "source")
		switch source {
		case "", runner.CredentialsSourceIntegration:
		case runner.CredentialsSourceHosted, runner.CredentialsSourceSubscription:
			result.Credentials = &automationspec.Credentials{Source: automationspec.CredentialSource(source)}
		default:
			return nil, unrepresentableAutomationCanvas()
		}
		return result, nil
	}
	return nil, unrepresentableAutomationCanvas()
}

func exportAutomationAgent(_ *gorm.DB, _, _ uuid.UUID, agent *intakeAgent) (*automationspec.Agent, error) {
	spec, err := automationAgentDefinition(agent)
	if err != nil {
		return nil, err
	}
	if agent.RequestedModel != nil {
		spec.Model, err = models.PortableAutomationModelID(*agent.RequestedModel, automationAgentProvider(agent))
		return spec, err
	}
	spec.Model, err = models.PortableAutomationModelID(spec.Model, automationAgentProvider(agent))
	return spec, err
}
