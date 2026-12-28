package factories

import (
	"maps"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/integrations/prbody"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/yaml"
)

// User-controlled agent options are separate from template-owned steps and
// environment wiring. Missing options keep their new template defaults.
// When adding a supported agent option, add its configuration key here and
// cover it through ResetOrganizationBuiltInAutomations in
// reset_built_in_automation_settings_test.go. Saving an option in the canvas
// does not make it survive admin reset automatically.
var factoryAgentSettingFields = []string{
	"model", models.AutomationRequestedModelKey, "cursorVariant", "thinkingLevel", "hostedProvider", "credentials", "llmProvider",
	"machineType", "executionTimeoutSeconds", "workingDirectory", "maxTurns",
	"includeVisualEvidence", "disabledAgentResourceIds", "disabledAgentResourceTools",
	"enabledAgentResourceTools", models.EnableReviewerField, "skipSetupCommands", "skipRepositoryCheckout", "environmentFrom",
	"additionalInstructions", "mergeConfidenceRiskRules",
	"fallbackReviewer", "reviewThreshold", "reviewChecks", "publishPRCheck", "prCheckActivationGeneration",
	"publishReviewFindings", "reviewFindingsBody", "reviewFindingsComment",
	"reviewFindingsBodyActivationGeneration", "reviewFindingsCommentActivationGeneration",
	"publishResults", "resultsBody", "resultsComment",
	"resultsBodyActivationGeneration", "resultsCommentActivationGeneration",
}

type factoryAgentSettings struct {
	component     string
	configuration map[string]any
	concurrency   *models.ConcurrencySpec
}

func normalizeFactoryAgentThinking(component, credentialSource, value string) (string, error) {
	switch component {
	case models.CursorRunnerComponent:
		if strings.TrimSpace(value) != "" {
			return "", invalidArgument("Grok Build uses the default thinking level.")
		}
		return "", nil
	case "runnerCodex":
		return runner.NormalizeCodexThinkingLevel(value)
	case "runnerClaudeCode":
		if credentialSource == runner.CredentialsSourceSubscription {
			return runner.NormalizeClaudeThinkingLevel(value)
		}
	}
	return runner.NormalizeThinkingLevel(value)
}

func factoryAgentSettingsFromNode(node *models.Node) *factoryAgentSettings {
	if node == nil || !isFactoryAgentHarness(node.ComponentName()) {
		return nil
	}
	// Normalize legacy hosted runners without modifying the saved version.
	snapshot := *node
	snapshot.Configuration = maps.Clone(node.Configuration)
	if node.Ref.Component != nil {
		component := *node.Ref.Component
		snapshot.Ref.Component = &component
	}
	models.RewriteHostedProviderRunnerToSuperPlane(&snapshot)
	if _, marked := snapshot.Configuration[models.AutomationRequestedModelKey]; !marked && configString(snapshot.Configuration, "model") != "" {
		if requested, err := models.RequestedAutomationModel(snapshot.ComponentName(), snapshot.Configuration); err == nil {
			// Preserve legacy choices when the current template inherits its model.
			snapshot.Configuration[models.AutomationRequestedModelKey] = requested
		}
	}
	settings := &factoryAgentSettings{
		component:     snapshot.ComponentName(),
		configuration: map[string]any{},
		concurrency:   snapshot.Concurrency,
	}
	for _, field := range factoryAgentSettingFields {
		if value, present := snapshot.Configuration[field]; present {
			settings.configuration[field] = value
		}
	}
	return settings
}

func (s *factoryAgentSettings) configure(node yaml.Node) yaml.Node {
	if s == nil {
		return node
	}
	// Subscription credentials come from the workspace source. An admin reset
	// must not restore a retired hosted or BYOK source from saved node options.
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	if models.SubscriptionProviderForRunner(node.Component) != "" && credentials["source"] == "subscription" {
		s = s.forSubscription(node.Component)
	}
	if s.component != "" && node.Component != s.component {
		for _, field := range []string{"credentials", "model", "maxTurns", "llmProvider", "hostedProvider"} {
			delete(node.Configuration, field)
		}
	}
	if s.component != "" {
		node.Component = s.component
	}
	if node.Configuration == nil {
		node.Configuration = map[string]any{}
	}
	maps.Copy(node.Configuration, s.configuration)
	if s.concurrency != nil {
		if node.Concurrency == nil {
			node.Concurrency = &yaml.ConcurrencySpec{}
		}
		node.Concurrency.Key = s.concurrency.Key
		if s.concurrency.Max != nil {
			max := *s.concurrency.Max
			node.Concurrency.Max = &max
		}
	}
	return node
}

// forSubscription keeps a saved model only when it was saved for the same
// subscription agent. Otherwise the template model stays.
func (s *factoryAgentSettings) forSubscription(component string) *factoryAgentSettings {
	snapshot := *s
	snapshot.component = component
	snapshot.configuration = maps.Clone(s.configuration)
	if snapshot.configuration == nil {
		snapshot.configuration = map[string]any{}
	}
	credentials, _ := s.configuration["credentials"].(map[string]any)
	if s.component != component || credentials["source"] != "subscription" {
		delete(snapshot.configuration, "model")
		delete(snapshot.configuration, "cursorVariant")
	}
	rewrite := workspaceAgentRewrite{Component: component, CredentialsSource: runner.CredentialsSourceSubscription}
	if !keepWorkspaceThinkingLevel(s.component, configString(credentials, "source"), rewrite, configString(snapshot.configuration, runner.ThinkingLevelKey)) {
		delete(snapshot.configuration, runner.ThinkingLevelKey)
	}
	for _, field := range []string{"maxTurns", "llmProvider", "hostedProvider"} {
		delete(snapshot.configuration, field)
	}
	snapshot.configuration["credentials"] = map[string]any{"source": "subscription"}
	return &snapshot
}

type factoryTriggerSettings struct {
	configuration map[string]any
	integration   *yaml.IntegrationRef
}

func factoryTriggerSettingsFromNode(node *models.Node) *factoryTriggerSettings {
	if node == nil {
		return nil
	}
	settings := &factoryTriggerSettings{configuration: maps.Clone(node.Configuration)}
	delete(settings.configuration, "customName")
	if node.IntegrationID != nil {
		settings.integration = &yaml.IntegrationRef{ID: *node.IntegrationID}
	}
	return settings
}

func (s *factoryTriggerSettings) configure(node yaml.Node) yaml.Node {
	if s == nil {
		return node
	}
	if node.Configuration == nil {
		node.Configuration = map[string]any{}
	}
	maps.Copy(node.Configuration, s.configuration)
	if s.integration != nil {
		node.Integration = s.integration
	}
	return node
}

// Admin reset supplies saved settings to the builders. A request to restore
// factory defaults supplies none, so that action still restores defaults.
type factoryAutomationSettings struct {
	agents            map[string]*factoryAgentSettings
	triggers          map[string]*factoryTriggerSettings
	draftPullRequests *bool
	agentSteps        map[string]any
	bodySections      map[string]map[string]any
}

func factoryAutomationSettingsFromVersion(version *models.CanvasVersion) *factoryAutomationSettings {
	settings := &factoryAutomationSettings{
		agents:       map[string]*factoryAgentSettings{},
		triggers:     map[string]*factoryTriggerSettings{},
		agentSteps:   map[string]any{},
		bodySections: map[string]map[string]any{},
	}
	for i := range version.Nodes {
		node := &version.Nodes[i]
		if agent := factoryAgentSettingsFromNode(node); agent != nil {
			settings.agents[node.ID] = agent
			settings.agentSteps[node.ID] = node.Configuration["steps"]
		}
		if prbody.IsComponent(node.ComponentName()) {
			if enabled, present := node.Configuration["enabled"]; present {
				settings.bodySections[node.ID] = map[string]any{"enabled": enabled}
			}
		}
		if node.Type == models.NodeTypeTrigger {
			settings.triggers[node.ID] = factoryTriggerSettingsFromNode(node)
		}
		if draft, present := factoryDraftPullRequests(node.ComponentName(), node.Configuration); present {
			settings.draftPullRequests = &draft
		}
	}
	return settings
}

// The Implement app has one "Create draft pull requests" setting. Canvas pull
// request nodes hold it in "draft". When the agent opens the pull requests,
// the agent environment variable DRAFT_PULL_REQUESTS holds it.
const factoryDraftPullRequestsEnv = "DRAFT_PULL_REQUESTS"

func isFactoryPullRequestComponent(component string) bool {
	return component == "github.createPullRequest" || component == "bitbucket.createPullRequest"
}

func factoryDraftPullRequests(component string, configuration map[string]any) (bool, bool) {
	if isFactoryPullRequestComponent(component) {
		draft, ok := configuration["draft"].(bool)
		return draft, ok
	}
	if !isFactoryAgentHarness(component) {
		return false, false
	}
	entry := factoryEnvironmentEntry(configuration, factoryDraftPullRequestsEnv)
	if entry == nil {
		return false, false
	}
	value, _ := entry["value"].(string)
	return strings.TrimSpace(value) == "true", true
}

func applyFactoryDraftPullRequests(node *yaml.Node, draft *bool) {
	if draft == nil {
		return
	}
	if isFactoryPullRequestComponent(node.Component) {
		if node.Configuration == nil {
			node.Configuration = map[string]any{}
		}
		node.Configuration["draft"] = *draft
		return
	}
	if !isFactoryAgentHarness(node.Component) {
		return
	}
	if entry := factoryEnvironmentEntry(node.Configuration, factoryDraftPullRequestsEnv); entry != nil {
		entry["value"] = strconv.FormatBool(*draft)
	}
}

func factoryEnvironmentEntry(configuration map[string]any, name string) map[string]any {
	environment, _ := configuration["environment"].([]any)
	for _, item := range environment {
		entry, ok := item.(map[string]any)
		if ok && entry["name"] == name {
			return entry
		}
	}
	return nil
}
