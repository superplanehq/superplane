package factories

import (
	"embed"
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/integrations/prbody"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	goyaml "gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

const (
	factoryTemplateMetadataKey = models.FactoryAppTemplateMetadataKey
	factoryTemplateVersion     = 1
	factoryCanvasIDPlaceholder = "__FACTORY_CANVAS_ID__"
	implementationAgentNodeID  = "implementation-agent-no-issue"
)

var installParamPattern = regexp.MustCompile(`\{\{\s*install_params\.(\w+)\s*\}\}`)

// defaultRiskScoreRules matches the setup page defaults. One line, so it stays inside the prompt block.
const defaultRiskScoreRules = "Documentation only = 1 (very_low). Tests only = 2 (low). User interface changes = 2 (low). Additive database changes = 3 (medium). Dependency updates = 3 (medium). API behavior changes = 3 (medium). Authorization changes = 4 (high). Authentication changes = 4 (high). Data deletion or migration = 4 (high). Infrastructure changes = 4 (high). Billing and payment changes = 5 (critical). Secrets and credentials = 5 (critical)."

// defaultMergeConfidenceChecks is every check, in prompt order. "none" turns them all off.
const defaultMergeConfidenceChecks = "risk, performance, security, correctness, reversibility"

//go:embed templates/github/*.yaml templates/bitbucket/*.yaml
var factoryTemplateFiles embed.FS

type factoryTemplateKey struct {
	id       string
	provider string
}

type factoryAppTemplate struct {
	id                    string
	provider              string
	entrypointNodeID      string
	canvasFile            string
	consoleFile           string
	componentIntegrations map[string]string
	// columnKey attaches the canvas to Verify or Done when the template is installed.
	columnKey string
}

func githubFactoryTemplate(template factoryAppTemplate) factoryAppTemplate {
	template.provider = models.ProviderGitHub
	return template
}

func bitbucketFactoryTemplate(template factoryAppTemplate) factoryAppTemplate {
	template.provider = models.ProviderBitbucket
	return template
}

var factoryAppTemplates = map[factoryTemplateKey]factoryAppTemplate{
	{id: scheduledIntakeTemplateID, provider: models.ProviderGitHub}:    scheduledIntakeTemplate(models.ProviderGitHub),
	{id: scheduledIntakeTemplateID, provider: models.ProviderBitbucket}: scheduledIntakeTemplate(models.ProviderBitbucket),
	{id: reviewRequestTemplateID, provider: models.ProviderGitHub}: githubFactoryTemplate(factoryAppTemplate{
		id:               reviewRequestTemplateID,
		entrypointNodeID: reviewRequestTriggerNodeID,
		canvasFile:       "templates/github/review-request.canvas.yaml",
		consoleFile:      "templates/github/review-request.console.yaml",
		columnKey:        models.CanvasColumnKeyVerify,
		componentIntegrations: map[string]string{
			"github.listPullRequestReviewCandidates": "github",
			"github.setPullRequestReviewCheck":       "github",
			"github.ensurePullRequestReviewers":      "github",
			"github.updatePullRequestBodySection":    "github",
			"github.publishPullRequestComment":       "github",
		},
	}),
	{id: "line-implementation", provider: models.ProviderGitHub}: githubFactoryTemplate(factoryAppTemplate{
		id:               "line-implementation",
		entrypointNodeID: "onrun-implement",
		canvasFile:       "templates/github/line-implementation-multi-repo.canvas.yaml",
		consoleFile:      "templates/github/line-app.console.yaml",
	}),
	{id: "line-implementation", provider: models.ProviderBitbucket}: bitbucketFactoryTemplate(factoryAppTemplate{
		id:               "line-implementation",
		entrypointNodeID: "onrun-implement",
		canvasFile:       "templates/bitbucket/line-implementation-multi-repo.canvas.yaml",
		consoleFile:      "templates/bitbucket/line-app.console.yaml",
	}),
	{id: "pr-closure", provider: models.ProviderGitHub}: githubFactoryTemplate(factoryAppTemplate{
		id:               "pr-closure",
		entrypointNodeID: "on-pr-closed",
		canvasFile:       "templates/github/pr-closure.canvas.yaml",
		consoleFile:      "templates/github/event-app.console.yaml",
		componentIntegrations: map[string]string{
			"github.createIssueComment": "github",
			"github.onPullRequest":      "github",
			"github.updateIssue":        "github",
		},
	}),
	{id: "pr-closure", provider: models.ProviderBitbucket}: bitbucketFactoryTemplate(factoryAppTemplate{
		id:               "pr-closure",
		entrypointNodeID: "on-pr-closed",
		canvasFile:       "templates/bitbucket/pr-closure.canvas.yaml",
		consoleFile:      "templates/bitbucket/event-app.console.yaml",
		componentIntegrations: map[string]string{
			"bitbucket.onPullRequest": "bitbucket",
		},
	}),
	{id: "issue-intake", provider: models.ProviderGitHub}: githubFactoryTemplate(factoryAppTemplate{
		id:               "issue-intake",
		entrypointNodeID: "on-issue-labeled",
		canvasFile:       "templates/github/issue-intake.canvas.yaml",
		consoleFile:      "templates/github/event-app.console.yaml",
		componentIntegrations: map[string]string{
			"github.onIssue": "github",
		},
	}),
	{id: "risk-score", provider: models.ProviderGitHub}: githubFactoryTemplate(factoryAppTemplate{
		id:               "risk-score",
		entrypointNodeID: "on-pr-risk",
		canvasFile:       "templates/github/risk-score.canvas.yaml",
		consoleFile:      "templates/github/risk-score.console.yaml",
		columnKey:        models.CanvasColumnKeyVerify,
		componentIntegrations: map[string]string{
			"github.onPullRequest":                "github",
			"github.updatePullRequestBodySection": "github",
			"github.setPullRequestCheckRun":       "github",
			"github.publishPullRequestComment":    "github",
		},
	}),
	{id: "visual-evidence", provider: models.ProviderGitHub}: githubFactoryTemplate(factoryAppTemplate{
		id:               "visual-evidence",
		entrypointNodeID: "on-pr-visual-evidence",
		canvasFile:       "templates/github/visual-evidence.canvas.yaml",
		consoleFile:      "templates/github/visual-evidence.console.yaml",
		columnKey:        models.CanvasColumnKeyVerify,
		componentIntegrations: map[string]string{
			"github.getIssue":          "github",
			"github.updatePullRequest": "github",
			"github.onPullRequest":     "github",
		},
	}),
	{id: "risk-score", provider: models.ProviderBitbucket}: bitbucketFactoryTemplate(factoryAppTemplate{
		id:               "risk-score",
		entrypointNodeID: "on-pr-risk",
		canvasFile:       "templates/bitbucket/risk-score.canvas.yaml",
		consoleFile:      "templates/bitbucket/risk-score.console.yaml",
		columnKey:        models.CanvasColumnKeyVerify,
		componentIntegrations: map[string]string{
			"bitbucket.onPullRequest":                "bitbucket",
			"bitbucket.updatePullRequestBodySection": "bitbucket",
		},
	}),
}

func lookupFactoryAppTemplate(id, provider string) (factoryAppTemplate, bool) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = models.ProviderGitHub
	}
	template, ok := factoryAppTemplates[factoryTemplateKey{id: id, provider: provider}]
	return template, ok
}

type factoryTemplateInput struct {
	appID                 string
	appName               string
	installParams         map[string]string
	integrations          map[string]factoryTemplateIntegration
	agent                 *factoryTemplateAgent
	includeVisualEvidence *bool
	agentSettings         map[string]*factoryAgentSettings
	triggerSettings       *factoryTriggerSettings
	draftPullRequests     *bool
	mergeCheckSteps       any
	bodySectionSettings   map[string]map[string]any
}

type factoryTemplateIntegration struct {
	id   string
	name string
}

type factoryTemplateAgent struct {
	component                 string
	requestedModel            *string
	model                     string
	planningModel             string
	credentialSource          string
	credentialIntegrationName string
	llmProvider               string
}

func factoryTemplateAgentFromIntake(agent *intakeAgent) *factoryTemplateAgent {
	if agent == nil {
		return nil
	}
	requested := agent.RequestedModel
	if requested == nil {
		inherited := ""
		requested = &inherited
	}
	if agent.Component == models.SuperPlaneRunnerComponent {
		return &factoryTemplateAgent{
			requestedModel:   requested,
			component:        models.SuperPlaneRunnerComponent,
			credentialSource: "hosted",
		}
	}
	if source, _ := agent.Credentials["source"].(string); source == runner.CredentialsSourceSubscription {
		return &factoryTemplateAgent{
			requestedModel:   requested,
			component:        agent.component(),
			credentialSource: runner.CredentialsSourceSubscription,
		}
	}

	integration, _ := agent.Credentials["integration"].(map[string]any)
	name, _ := integration["name"].(string)
	if name == "" {
		return nil
	}
	return &factoryTemplateAgent{
		requestedModel:            requested,
		component:                 agent.component(),
		model:                     agent.model(),
		credentialSource:          "integration",
		credentialIntegrationName: name,
		llmProvider:               agent.LLMProvider,
	}
}

type materializedFactoryTemplate struct {
	templateID  string
	canvasYAML  string
	consoleYAML string
}

func attachFactoryTemplateColumn(tx *gorm.DB, canvas *models.Canvas, templateID, provider string) error {
	template, ok := lookupFactoryAppTemplate(templateID, provider)
	if !ok || template.columnKey == "" || canvas == nil {
		return nil
	}
	if canvas.ColumnKey != nil && *canvas.ColumnKey == template.columnKey {
		return nil
	}
	return canvas.SetColumnKey(tx, template.columnKey)
}

func materializeFactoryTemplate(templateID, provider string, input factoryTemplateInput) (*materializedFactoryTemplate, error) {
	template, ok := lookupFactoryAppTemplate(templateID, provider)
	if !ok {
		return nil, invalidArgument("unknown factory app template")
	}

	raw, err := factoryTemplateFiles.ReadFile(template.canvasFile)
	if err != nil {
		return nil, fmt.Errorf("read factory app template: %w", err)
	}

	content := strings.ReplaceAll(string(raw), factoryCanvasIDPlaceholder, input.appID)
	params := normalizeFactoryInstallParams(input.installParams)
	content = substituteFactoryInstallParams(content, params)
	canvas, err := yaml.CanvasFromYAML([]byte(content))
	if err != nil {
		return nil, fmt.Errorf("parse factory app template: %w", err)
	}
	if template.id == "risk-score" {
		for i := range canvas.Spec.Nodes {
			node := &canvas.Spec.Nodes[i]
			if prbody.IsComponent(node.Component) {
				maps.Copy(node.Configuration, input.bodySectionSettings[node.ID])
			}
		}
		filterDisabledMergeChecks(canvas, params["enabledChecks"])
		if input.mergeCheckSteps != nil {
			for i := range canvas.Spec.Nodes {
				node := &canvas.Spec.Nodes[i]
				if isFactoryAgentHarness(node.Component) {
					if err := configureMergeConfidenceChecks(node, input.mergeCheckSteps); err != nil {
						return nil, &BuiltInAutomationSettingsError{cause: err}
					}
				}
			}
		}
	}

	if template.id == scheduledIntakeTemplateID {
		if err := configureScheduledIntake(canvas, template.provider, params); err != nil {
			if input.triggerSettings != nil {
				return nil, &BuiltInAutomationSettingsError{cause: err}
			}
			return nil, err
		}
	}
	if template.id == reviewRequestTemplateID {
		configureReviewRequest(canvas, params)
	}
	canvas.Metadata.ID = input.appID
	canvas.Metadata.Name = input.appName
	wireFactoryTemplate(canvas, template, input)
	if template.id == "risk-score" {
		if err := configureMergeConfidencePublication(canvas); err != nil {
			return nil, &BuiltInAutomationSettingsError{cause: err}
		}
	}
	if template.id == reviewRequestTemplateID {
		configureReviewRequestCheck(canvas)
		if err := configureReviewRequestFindings(canvas); err != nil {
			return nil, &BuiltInAutomationSettingsError{cause: err}
		}
	}
	markFactoryTemplate(canvas, template)

	var canvasYAML []byte
	if template.id == scheduledIntakeTemplateID {
		canvasYAML, err = marshalScheduledIntakeCanvas(canvas)
	} else {
		canvasYAML, err = goyaml.Marshal(canvas)
	}
	if err != nil {
		return nil, fmt.Errorf("encode factory app template: %w", err)
	}

	consoleYAML, err := materializeFactoryConsole(template, input.appID, input.appName)
	if err != nil {
		return nil, err
	}

	return &materializedFactoryTemplate{
		templateID:  template.id,
		canvasYAML:  string(canvasYAML),
		consoleYAML: consoleYAML,
	}, nil
}

// A check step stays only when setup turned that check on.
func filterDisabledMergeChecks(canvas *yaml.Canvas, enabled string) {
	allowed := map[string]bool{}
	if strings.TrimSpace(enabled) != "none" {
		for _, name := range strings.Split(enabled, ",") {
			name = strings.TrimSpace(name)
			if name != "" {
				allowed[name] = true
			}
		}
	}
	// Older setup clients select Correctness with the drift install parameter.
	allowed["correctness"] = allowed["correctness"] || allowed["drift"]
	for i := range canvas.Spec.Nodes {
		node := &canvas.Spec.Nodes[i]
		if node.ID != "assess-risk" {
			continue
		}
		steps, ok := node.Configuration["steps"].([]any)
		if !ok {
			return
		}
		kept := make([]any, 0, len(steps))
		for _, step := range steps {
			item, isMap := step.(map[string]any)
			if !isMap {
				kept = append(kept, step)
				continue
			}
			prompt, _ := item["prompt"].(string)
			id := mergeconfidence.MergeCheckID(prompt)
			if id == "" || allowed[id] {
				kept = append(kept, step)
			}
		}
		node.Configuration["steps"] = kept
	}
}

func normalizeFactoryInstallParams(params map[string]string) map[string]string {
	normalized := maps.Clone(params)
	if normalized == nil {
		normalized = map[string]string{}
	}
	if _, present := normalized["riskRules"]; !present {
		normalized["riskRules"] = defaultRiskScoreRules
	}
	if _, present := normalized["enabledChecks"]; !present {
		normalized["enabledChecks"] = defaultMergeConfidenceChecks
	}
	repository := strings.TrimSpace(normalized["repository"])
	if repository == "" {
		return normalized
	}
	if strings.TrimSpace(normalized["appRepository"]) == "" {
		normalized["appRepository"] = repository
	}
	if strings.TrimSpace(normalized["backlogRepository"]) == "" {
		normalized["backlogRepository"] = repository
	}
	return normalized
}

func substituteFactoryInstallParams(content string, params map[string]string) string {
	return installParamPattern.ReplaceAllStringFunc(content, func(match string) string {
		parts := installParamPattern.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		value, ok := params[parts[1]]
		if !ok {
			return match
		}
		if parts[1] == "riskRules" {
			value = strings.ReplaceAll(value, "\n", "\n              ")
		}
		return value
	})
}

func wireFactoryTemplate(canvas *yaml.Canvas, template factoryAppTemplate, input factoryTemplateInput) {
	for i := range canvas.Spec.Nodes {
		node := &canvas.Spec.Nodes[i]
		if integrationType := template.componentIntegrations[node.Component]; integrationType != "" {
			if integration, ok := input.integrations[integrationType]; ok {
				node.Integration = &yaml.IntegrationRef{ID: integration.id, Name: integration.name}
			}
		}
		rewriteFactoryIntegrationNames(node.Configuration, input.integrations)
		rewriteFactoryAgent(node, input.agent)
		if template.id == "line-implementation" {
			applyFactoryVisualEvidence(node, input.includeVisualEvidence)
		}
		if settings := input.agentSettings[node.ID]; settings != nil {
			*node = settings.configure(*node)
		}
		if node.ID == template.entrypointNodeID {
			*node = input.triggerSettings.configure(*node)
		}
		applyFactoryDraftPullRequests(node, input.draftPullRequests)
		if node.Component == "runApp" && configString(node.Configuration, "app") == input.appID {
			node.Metadata = maps.Clone(node.Metadata)
			if node.Metadata == nil {
				node.Metadata = map[string]any{}
			}
			node.Metadata["app"] = map[string]any{"id": input.appID, "name": input.appName}
		}
	}
}

func rewriteFactoryIntegrationNames(value any, integrations map[string]factoryTemplateIntegration) {
	switch current := value.(type) {
	case []any:
		for _, item := range current {
			rewriteFactoryIntegrationNames(item, integrations)
		}
	case map[string]any:
		if current["source"] == "integration" {
			if ref, ok := current["integration"].(map[string]any); ok {
				if typeName, ok := ref["name"].(string); ok {
					if integration, exists := integrations[typeName]; exists && integration.name != "" {
						ref["name"] = integration.name
					}
				}
			}
		}
		for _, child := range current {
			rewriteFactoryIntegrationNames(child, integrations)
		}
	}
}

func applyFactoryVisualEvidence(node *yaml.Node, includeVisualEvidence *bool) {
	if includeVisualEvidence == nil || node.Configuration == nil {
		return
	}
	if _, ok := node.Configuration["includeVisualEvidence"]; !ok {
		return
	}
	node.Configuration["includeVisualEvidence"] = *includeVisualEvidence
}

func rewriteFactoryAgent(node *yaml.Node, agent *factoryTemplateAgent) {
	if agent == nil {
		return
	}
	if agent.requestedModel != nil && isWorkspaceAgentComponent(node.Component) {
		if node.Configuration == nil {
			node.Configuration = map[string]any{}
		}
		node.Configuration[models.AutomationRequestedModelKey] = *agent.requestedModel
	}
	if agent.credentialSource == runner.CredentialsSourceSubscription {
		switch node.Component {
		case "runnerClaudeCode", models.SuperPlaneRunnerComponent, "runnerCodex", "runnerOpenRouter":
		default:
			return
		}
		if node.Configuration == nil {
			node.Configuration = map[string]any{}
		}
		// A ChatGPT subscription runs every agent on Codex. Only Claude Code
		// runs on a Claude subscription.
		component := "runnerCodex"
		if agent.component == "runnerClaudeCode" {
			component = "runnerClaudeCode"
		}
		model := claudeSubscriptionNodeModel(node, agent, component)
		node.Component = component
		node.Configuration["credentials"] = map[string]any{"source": runner.CredentialsSourceSubscription}
		if model == "" {
			delete(node.Configuration, "model")
		} else {
			node.Configuration["model"] = model
		}
		delete(node.Configuration, "maxTurns")
		delete(node.Configuration, "llmProvider")
		return
	}
	if node.Component != "runnerClaudeCode" && node.Component != models.SuperPlaneRunnerComponent {
		return
	}
	if node.Configuration == nil {
		node.Configuration = map[string]any{}
	}
	if agent.credentialSource == "hosted" || agent.component == models.SuperPlaneRunnerComponent {
		node.Component = models.SuperPlaneRunnerComponent
		delete(node.Configuration, "credentials")
		delete(node.Configuration, "model")
		delete(node.Configuration, "maxTurns")
		delete(node.Configuration, "llmProvider")
		return
	}
	node.Component = agent.component
	node.Configuration["credentials"] = map[string]any{
		"source":      "integration",
		"integration": map[string]any{"name": agent.credentialIntegrationName},
	}
	model := agent.model
	if node.ID == "planning-agent" && agent.planningModel != "" {
		model = agent.planningModel
	}
	node.Configuration["model"] = models.ConcreteClaudeModelID(model, nil)
	if agent.llmProvider == models.UsageProviderCustom {
		node.Configuration["llmProvider"] = models.UsageProviderCustom
	} else {
		delete(node.Configuration, "llmProvider")
	}
}

func markFactoryTemplate(canvas *yaml.Canvas, template factoryAppTemplate) {
	for i := range canvas.Spec.Nodes {
		node := &canvas.Spec.Nodes[i]
		if node.ID != template.entrypointNodeID {
			continue
		}
		node.Metadata = maps.Clone(node.Metadata)
		if node.Metadata == nil {
			node.Metadata = map[string]any{}
		}
		maps.Copy(node.Metadata, models.FactoryAppTemplateMetadataFor(template.id, factoryTemplateVersion, template.provider))
		return
	}
}

func materializeFactoryConsole(template factoryAppTemplate, appID, appName string) (string, error) {
	raw, err := factoryTemplateFiles.ReadFile(template.consoleFile)
	if err != nil {
		return "", fmt.Errorf("read factory app console template: %w", err)
	}
	console, err := yaml.ConsoleFromYML([]byte(strings.ReplaceAll(string(raw), factoryCanvasIDPlaceholder, appID)))
	if err != nil {
		return "", fmt.Errorf("parse factory app console template: %w", err)
	}
	console.Metadata.CanvasID = appID
	console.Metadata.Name = appName
	encoded, err := goyaml.Marshal(console)
	if err != nil {
		return "", fmt.Errorf("encode factory app console template: %w", err)
	}
	return string(encoded), nil
}

func factoryTemplateInputFromRequest(req *pb.MaterializeFactoryAppTemplateRequest) factoryTemplateInput {
	integrations := make(map[string]factoryTemplateIntegration, len(req.GetIntegrations()))
	for _, integration := range req.GetIntegrations() {
		integrations[integration.GetType()] = factoryTemplateIntegration{
			id:   integration.GetId(),
			name: integration.GetName(),
		}
	}
	var agent *factoryTemplateAgent
	if req.Agent != nil {
		agent = &factoryTemplateAgent{
			component:                 req.Agent.GetComponent(),
			model:                     req.Agent.GetModel(),
			planningModel:             req.Agent.GetPlanningModel(),
			credentialSource:          req.Agent.GetCredentialSource(),
			credentialIntegrationName: req.Agent.GetCredentialIntegrationName(),
		}
		custom := integrations[models.CustomLLMAppName]
		if agent.component == "runnerOpenRouter" && custom.name != "" && custom.name == agent.credentialIntegrationName {
			agent.llmProvider = models.UsageProviderCustom
		}
	}
	return factoryTemplateInput{
		appID:         req.GetAppId(),
		installParams: req.GetInstallParams(),
		integrations:  integrations,
		agent:         agent,
	}
}

func resolveFactoryTemplate(nodes []models.Node) (factoryAppTemplate, bool) {
	for _, node := range nodes {
		metadata, ok := node.Metadata[factoryTemplateMetadataKey].(map[string]any)
		if !ok {
			continue
		}
		id, _ := metadata["id"].(string)
		if id == "" {
			continue
		}
		provider, _ := metadata["provider"].(string)
		if template, found := lookupFactoryAppTemplate(id, provider); found {
			return template, true
		}
	}
	for _, node := range nodes {
		if template, found := lookupFactoryAppTemplateByEntrypoint(node.ID, models.ProviderGitHub); found {
			return template, true
		}
	}
	return factoryAppTemplate{}, false
}

func lookupFactoryAppTemplateByEntrypoint(nodeID, provider string) (factoryAppTemplate, bool) {
	for _, template := range factoryAppTemplates {
		if template.provider == provider && template.entrypointNodeID == nodeID {
			return template, true
		}
	}
	return factoryAppTemplate{}, false
}

func deriveFactoryTemplateInput(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	template factoryAppTemplate,
	settings *factoryAutomationSettings,
) factoryTemplateInput {
	includeVisualEvidence := canvasAgentIncludesVisualEvidence(version.Nodes)
	input := factoryTemplateInput{
		appID:                 canvas.ID.String(),
		appName:               canvas.Name,
		installParams:         deriveFactoryInstallParams(version.Nodes),
		integrations:          map[string]factoryTemplateIntegration{},
		agent:                 resetFactoryTemplateAgent(tx, factory, version.Nodes),
		includeVisualEvidence: &includeVisualEvidence,
	}
	if settings != nil {
		input.agentSettings = settings.agents
		input.triggerSettings = settings.triggers[template.entrypointNodeID]
		input.draftPullRequests = settings.draftPullRequests
		if template.id == "risk-score" {
			if agent := settings.agents["assess-risk"]; agent != nil {
				if rules, ok := agent.configuration["mergeConfidenceRiskRules"].(string); ok {
					input.installParams["riskRules"] = rules
				}
			}
			input.mergeCheckSteps = settings.agentSteps["assess-risk"]
			input.bodySectionSettings = settings.bodySections
		}
	}
	if template.id == reviewRequestTemplateID {
		for _, node := range version.Nodes {
			if node.ID == reviewRequestTriggerNodeID {
				input.installParams["mergeConfidenceAppId"] = configString(node.Configuration, "app")
			}
		}
	}

	if template.id == scheduledIntakeTemplateID {
		config := factory.OnboardingConfigValue()
		input.installParams["appRepository"] = config.AppRepository
		input.installParams["githubHost"] = githubHostForFactory(tx, factory)
		if settings != nil {
			input.installParams["prompt"] = scheduledIntakePromptFromSteps(settings.agentSteps["scheduled-agent"])
		}
		for _, node := range version.Nodes {
			if node.ComponentName() == "createWorkOrder" {
				input.installParams["defaultOwnerId"] = configString(node.Configuration, "defaultOwnerId")
			}
			if node.ComponentName() == "schedule" {
				for _, key := range []string{"type", "hour", "minute", "timezone", "cronExpression"} {
					if value, ok := node.Configuration[key]; ok {
						input.installParams[key] = fmt.Sprint(value)
					}
				}
			}
		}
	}
	for _, node := range version.Nodes {
		integrationType := template.componentIntegrations[node.ComponentName()]
		if integrationType != "" && node.IntegrationID != nil {
			integrationID, err := uuid.Parse(*node.IntegrationID)
			if err == nil {
				integration, findErr := factoryAutomationIntegrationByID(tx, canvas.OrganizationID, integrationID)
				if findErr == nil {
					input.integrations[integrationType] = factoryTemplateIntegration{
						id:   integration.ID.String(),
						name: integration.InstallationName,
					}
				}
			}
		}
		for _, name := range factoryIntegrationNames(node.Configuration) {
			integration, err := factoryAutomationIntegrationByName(tx, canvas.OrganizationID, name)
			if err != nil {
				continue
			}
			input.integrations[integration.AppName] = factoryTemplateIntegration{
				id:   integration.ID.String(),
				name: integration.InstallationName,
			}
		}
	}
	return input
}

func factoryIntegrationNames(value any) []string {
	names := []string{}
	var visit func(any)
	visit = func(current any) {
		switch typed := current.(type) {
		case []any:
			for _, item := range typed {
				visit(item)
			}
		case map[string]any:
			if typed["source"] == "integration" {
				if ref, ok := typed["integration"].(map[string]any); ok {
					if name, ok := ref["name"].(string); ok && name != "" {
						names = append(names, name)
					}
				}
			}
			for _, child := range typed {
				visit(child)
			}
		}
	}
	visit(value)
	return names
}

// deriveFactoryInstallParams infers install parameters from the current
// canvas nodes. Only static values qualify: template expressions such as
// "{{ root().data.repository.full_name }}" resolve during a run, so
// substituting them into trigger configurations produces webhooks that can
// never provision.
func deriveFactoryInstallParams(nodes []models.Node) map[string]string {
	params := map[string]string{}
	for _, node := range nodes {
		if value := staticConfigString(node.Configuration, "repository"); value != "" && params["appRepository"] == "" {
			params["appRepository"] = value
			params["backlogRepository"] = value
		}
		if value := staticConfigString(node.Configuration, "base"); value != "" && params["defaultBranch"] == "" {
			params["defaultBranch"] = value
		}
		environment, _ := node.Configuration["environment"].([]any)
		for _, item := range environment {
			entry, _ := item.(map[string]any)
			name, _ := entry["name"].(string)
			value, _ := entry["value"].(string)
			if containsTemplateExpression(value) {
				continue
			}
			if name == "REPO" && value != "" && params["appRepository"] == "" {
				params["appRepository"] = value
			}
			if name == "BASE" && value != "" && params["defaultBranch"] == "" {
				params["defaultBranch"] = value
			}
		}
	}
	return params
}

func resetFactoryTemplateAgent(tx *gorm.DB, factory *models.Factory, nodes []models.Node) *factoryTemplateAgent {
	if agent := subscriptionFactoryTemplateAgent(factory); agent != nil {
		return agent
	}
	if agent := hostedResetIntakeAgent(tx, factory); agent != nil {
		return &factoryTemplateAgent{
			component:        models.SuperPlaneRunnerComponent,
			credentialSource: "hosted",
		}
	}
	return deriveFactoryAgent(nodes)
}

// subscriptionFactoryTemplateAgent runs template agents on the member
// subscription of the workspace. It is nil when the workspace uses none.
func subscriptionFactoryTemplateAgent(factory *models.Factory) *factoryTemplateAgent {
	if factory == nil {
		return nil
	}
	switch factory.SubscriptionProvider() {
	case models.SubscriptionProviderClaude:
		return &factoryTemplateAgent{component: "runnerClaudeCode", credentialSource: runner.CredentialsSourceSubscription}
	case models.SubscriptionProviderCodex:
		return &factoryTemplateAgent{component: "runnerCodex", credentialSource: runner.CredentialsSourceSubscription}
	default:
		return nil
	}
}

// subscriptionIntakeAgent is the intake agent for the member subscription of
// the workspace. It is nil when the workspace uses none.
func subscriptionIntakeAgent(factory *models.Factory) *intakeAgent {
	if factory == nil {
		return nil
	}
	switch factory.SubscriptionProvider() {
	case models.SubscriptionProviderClaude:
		return &intakeAgent{
			Component:   "runnerClaudeCode",
			Credentials: map[string]any{"source": runner.CredentialsSourceSubscription},
			Model:       models.DefaultClaudeSubscriptionModel,
		}
	case models.SubscriptionProviderCodex:
		return &intakeAgent{Component: "runnerCodex", Credentials: map[string]any{"source": runner.CredentialsSourceSubscription}}
	default:
		return nil
	}
}

// claudeSubscriptionNodeModel picks the model of a template node that runs
// Claude Code on a Claude subscription: the requested model, then the Claude
// model of the template node, then the default. A ChatGPT subscription uses
// the owner's catalog, so other components get no model.
func claudeSubscriptionNodeModel(node *yaml.Node, agent *factoryTemplateAgent, component string) string {
	if component != "runnerClaudeCode" {
		return ""
	}
	requested := agent.model
	if (node.ID == "planning-agent" || node.ID == planningAgentNodeID) && agent.planningModel != "" {
		requested = agent.planningModel
	}
	if requested = strings.TrimSpace(requested); requested != "" && models.IsClaudeSubscriptionModel(requested) {
		return requested
	}
	if node.Component == "runnerClaudeCode" {
		if current := strings.TrimSpace(configString(node.Configuration, "model")); current != "" {
			return current
		}
	}
	return models.DefaultClaudeSubscriptionModel
}

func hostedResetIntakeAgent(tx *gorm.DB, factory *models.Factory) *intakeAgent {
	if tx == nil || factory == nil {
		return nil
	}
	return intakeAgentFromHostedProvider(tx, factory)
}

func resetFactoryIntakeAgent(tx *gorm.DB, factory *models.Factory, nodes []models.Node) *intakeAgent {
	if agent := subscriptionIntakeAgent(factory); agent != nil {
		return agent
	}
	if agent := hostedResetIntakeAgent(tx, factory); agent != nil {
		return agent
	}
	return intakeAgentFromCanvasNodes(nodes)
}

func deriveFactoryAgent(nodes []models.Node) *factoryTemplateAgent {
	for _, node := range nodes {
		name := node.ComponentName()
		if name == models.SuperPlaneRunnerComponent {
			return &factoryTemplateAgent{
				component:        models.SuperPlaneRunnerComponent,
				credentialSource: "hosted",
			}
		}
		if name != "runnerClaudeCode" && name != "runnerCodex" && name != "runnerOpenRouter" {
			continue
		}
		model := configString(node.Configuration, "model")
		if model == "" {
			return nil
		}
		agent := &factoryTemplateAgent{component: name, model: model}
		if provider, _ := node.Configuration["llmProvider"].(string); provider == models.UsageProviderCustom {
			agent.llmProvider = provider
		}
		credentials, _ := node.Configuration["credentials"].(map[string]any)
		agent.credentialSource, _ = credentials["source"].(string)
		if integration, ok := credentials["integration"].(map[string]any); ok {
			agent.credentialIntegrationName, _ = integration["name"].(string)
		}
		if agent.credentialSource != "integration" {
			agent.credentialSource = "hosted"
		}
		return agent
	}
	return nil
}

func configString(configuration map[string]any, key string) string {
	value, _ := configuration[key].(string)
	return value
}

// staticConfigString returns the configuration value for key, or an empty
// string when the value contains a template expression.
func staticConfigString(configuration map[string]any, key string) string {
	value := configString(configuration, key)
	if containsTemplateExpression(value) {
		return ""
	}
	return value
}

func containsTemplateExpression(value string) bool {
	return strings.Contains(value, "{{")
}

func materializeIntakeDefaults(
	tx *gorm.DB,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	intake *models.FactoryIntake,
	savedSettings *factoryAutomationSettings,
) (*materializedFactoryTemplate, error) {
	if _, ok := intakeSpecsBySource[intake.Source]; !ok {
		return nil, invalidArgument("factory app has no bundled defaults")
	}

	spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
	graph := resolveIntakeGraph(intake.Source, spec)
	if graph.TriggerNodeID == "" {
		return nil, invalidArgument("intake automation has no trigger to reset")
	}

	var trigger models.Node
	for _, node := range version.Nodes {
		if node.ID == graph.TriggerNodeID {
			trigger = node
			break
		}
	}
	binding := &intakeBinding{Configuration: maps.Clone(trigger.Configuration)}
	if trigger.IntegrationID != nil {
		integrationID, parseErr := uuid.Parse(*trigger.IntegrationID)
		if parseErr == nil {
			integration, findErr := factoryAutomationIntegrationByID(tx, canvas.OrganizationID, integrationID)
			if findErr == nil {
				binding.Integration = &yaml.IntegrationRef{ID: integration.ID.String(), Name: integration.InstallationName}
			}
		}
	}

	settings := intakeSettingsFromGraph(intake.Source, graph, spec)
	if intake.Source == models.FactoryIntakeSourceGitHubIssues {
		settings = deriveGitHubIssueListening(settings)
	}
	request := intakeCanvasRequest{
		OrganizationID: canvas.OrganizationID,
		FactoryID:      intake.FactoryID,
		Source:         intake.Source,
		Name:           canvas.Name,
		Binding:        binding,
	}
	if savedSettings != nil {
		request.Settings = settings
	} else {
		// Restoring template defaults must retain intake ownership.
		request.Settings.DefaultOwnerID = settings.DefaultOwnerID
	}
	defaults, err := buildIntakeCanvas(request)
	if err != nil {
		return nil, err
	}
	if savedSettings == nil {
		// The editor action historically keeps intake filters and GitHub event
		// choices, but otherwise restores the template-generated defaults.
		for i := range defaults.Spec.Nodes {
			node := &defaults.Spec.Nodes[i]
			if node.ID == intakeFilterNodeID {
				node.Configuration["expression"] = intakeFilterExpressionFor(intake.Source, settings)
			}
			if node.ID == intakeCreateNodeID && intake.Source == models.FactoryIntakeSourceWebhook {
				maps.Copy(node.Configuration, webhookIntakeCreateConfiguration(settings))
			}
			if node.ID == intakeTriggerNodeID {
				if intake.Source == models.FactoryIntakeSourceGitHubIssues {
					node.Configuration["actions"] = intakeTriggerActionsFor(settings)
				}
				node.Metadata = models.FactoryAppTemplateMetadata("intake:"+intake.Source, factoryTemplateVersion)
			}
		}
	}
	if savedSettings != nil && intake.Source == models.FactoryIntakeSourceGitHubIssues && settings.AuthorsWithAccess {
		// Use the same access gate as intake creation and configuration saves.
		nodes, edges, err := applyDefaultAuthorAccess(request, defaults.Nodes(), defaults.Edges())
		if err != nil {
			return nil, &BuiltInAutomationSettingsError{cause: fmt.Errorf("restore intake author-access filter: %w", err)}
		}
		encoded, err := yaml.VersionToCanvasYAML(defaults.Metadata.Name, defaults.Metadata.Description, &models.CanvasVersion{Nodes: nodes, Edges: edges})
		if err != nil {
			return nil, err
		}
		defaults, err = yaml.CanvasFromYAML([]byte(encoded))
		if err != nil {
			return nil, err
		}
	}

	stampFactoryTemplateMetadata(defaults, intakeTriggerNodeID, "intake:"+intake.Source)
	if graph.TriggerNodeID != intakeTriggerNodeID {
		ownedBinding, err := factoryConfigurationSavedBinding(tx, canvas)
		if err != nil {
			return nil, err
		}
		if ownedBinding != nil {
			// YAML rebinding retires trigger resources. Reset keeps the current
			// identity so it does not retire those resources again.
			nodes, edges := alignConfigurationIntakeTrigger(version, intake.Source, defaults.Nodes(), defaults.Edges())
			encoded, err := yaml.VersionToCanvasYAML(defaults.Metadata.Name, defaults.Metadata.Description, &models.CanvasVersion{Nodes: nodes, Edges: edges})
			if err != nil {
				return nil, err
			}
			defaults, err = yaml.CanvasFromYAML([]byte(encoded))
			if err != nil {
				return nil, err
			}
		}
	}

	defaults.Metadata.ID = canvas.ID.String()
	encoded, err := goyaml.Marshal(defaults)
	if err != nil {
		return nil, fmt.Errorf("encode intake defaults: %w", err)
	}
	return &materializedFactoryTemplate{
		templateID: "intake:" + intake.Source,
		canvasYAML: string(encoded),
	}, nil
}

func materializeBacklogDefaults(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	savedSettings *factoryAutomationSettings,
) (*materializedFactoryTemplate, error) {
	spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
	var agentSettings *factoryAgentSettings
	var triggerSettings *factoryTriggerSettings
	if savedSettings != nil {
		savedAgent, err := backlogAgentNode(spec)
		if err != nil {
			return nil, &BuiltInAutomationSettingsError{cause: err}
		}
		if savedAgent != nil {
			agentSettings = savedSettings.agents[savedAgent.ID]
		}
		triggerSettings = savedSettings.triggers[onWorkOrderNodeIDFromSpec(spec)]
	}
	defaults := buildBacklogCanvas(backlogCanvasRequest{
		AgentSettings:   agentSettings,
		TriggerSettings: triggerSettings,
		Name:            canvas.Name,
		Agent:           resetFactoryIntakeAgent(tx, factory, version.Nodes),
		VCSName:         resolveVCSInstallationName(tx, factory),
		VCSProvider:     factoryVCSProviderOrDefault(factory),
	})
	defaults.Metadata.ID = canvas.ID.String()
	for i := range defaults.Spec.Nodes {
		node := &defaults.Spec.Nodes[i]
		if node.ID != backlogTriggerNodeID {
			continue
		}
		node.Metadata = models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, backlogTemplateVersion)
	}
	encoded, err := goyaml.Marshal(defaults)
	if err != nil {
		return nil, fmt.Errorf("encode Backlog defaults: %w", err)
	}
	return &materializedFactoryTemplate{
		templateID: models.FactoryAppTemplateBacklogID,
		canvasYAML: string(encoded),
	}, nil
}

func canvasAgentIncludesVisualEvidence(nodes []models.Node) bool {
	node := findIntakeNode(nodes, implementationAgentNodeID)
	if node == nil {
		return false
	}
	value, ok := node.Configuration["includeVisualEvidence"].(bool)
	return ok && value
}

func isFactoryAgentHarness(component string) bool {
	switch component {
	case models.SuperPlaneRunnerComponent, "runnerClaudeCode", "runnerCodex", "runnerOpenRouter":
		return true
	default:
		return false
	}
}

func intakeAgentFromCanvasNodes(nodes []models.Node) *intakeAgent {
	for _, node := range nodes {
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		credentials, _ := node.Configuration["credentials"].(map[string]any)
		agent := &intakeAgent{
			Component:   node.ComponentName(),
			Credentials: maps.Clone(credentials),
			Model:       configString(node.Configuration, "model"),
		}
		if requested, ok := node.Configuration[models.AutomationRequestedModelKey].(string); ok {
			agent.RequestedModel = &requested
		}
		if provider, _ := node.Configuration["llmProvider"].(string); provider == models.UsageProviderCustom {
			agent.LLMProvider = provider
		}
		return agent
	}
	return nil
}

func materializePRFeedbackDefaults(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	handler *models.FactoryPRFeedbackHandler,
	savedSettings *factoryAutomationSettings,
) (*materializedFactoryTemplate, error) {
	spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
	graph := resolvePRFeedbackGraph(spec)
	savedBinding, err := factoryConfigurationSavedBinding(tx, canvas)
	if err != nil {
		return nil, err
	}
	settings := prFeedbackSettingsFromGraph(graph, spec).withRepositoryDefaults(factory, savedBinding)
	binding, err := resolveInstalledPRFeedbackBinding(tx, factory, settings.Repository, savedBinding)
	if err != nil {
		return nil, err
	}
	request := prFeedbackBuildRequest{
		Name:                   canvas.Name,
		Repository:             settings.Repository,
		Mention:                settings.Mention,
		IgnoreBots:             settings.IgnoreBots,
		AddressAllBots:         settings.AddressAllBots,
		IncludeVisualEvidence:  prFeedbackVisualEvidenceEnabled(graph, spec),
		AllowedBots:            settings.AllowedBots,
		CheckNames:             settings.CheckNames,
		MaximumAttempts:        prFeedbackResetMaximumAttempts(handler),
		RunnerIntegrationNames: settings.RunnerIntegrationNames,
		Binding:                binding,
		Agent:                  resetFactoryIntakeAgent(tx, factory, version.Nodes),
		VCSProvider:            factoryVCSProviderOrDefault(factory),
		AgentSettings:          prFeedbackAgentSettingsFromGraph(graph, spec, savedSettings),
		TriggerSettings:        prFeedbackTriggerSettingsFromGraph(graph, savedSettings),
	}

	templateID := prFeedbackDiscussionTemplateID
	triggerID := prFeedbackCommentTriggerNodeID
	defaults := buildDiscussionPRFeedbackCanvas(request)
	if handler.Source == models.FactoryPRFeedbackHandlerSourcePullRequestChecks {
		templateID = prFeedbackChecksTemplateID
		triggerID = prFeedbackPullRequestTriggerNodeID
		defaults = buildChecksPRFeedbackCanvas(request)
	}

	defaults.Metadata.ID = canvas.ID.String()
	stampFactoryTemplateMetadata(defaults, triggerID, templateID)
	encoded, err := goyaml.Marshal(defaults)
	if err != nil {
		return nil, fmt.Errorf("encode PR feedback defaults: %w", err)
	}
	return &materializedFactoryTemplate{
		templateID: templateID,
		canvasYAML: string(encoded),
	}, nil
}

func prFeedbackVisualEvidenceEnabled(graph prFeedbackGraph, spec models.LiveCanvasSpec) bool {
	for nodeID := range graph.discussionRunnerNodeIDs(spec) {
		node := findIntakeNode(spec.Nodes, nodeID)
		if prFeedbackNodeBool(node, "includeVisualEvidence", false) {
			return true
		}
	}
	return prFeedbackNodeBool(findIntakeNode(spec.Nodes, graph.RunnerNodeID), "includeVisualEvidence", false)
}

func prFeedbackResetMaximumAttempts(handler *models.FactoryPRFeedbackHandler) int {
	if handler != nil && handler.MaximumAttempts != nil && *handler.MaximumAttempts > 0 {
		return *handler.MaximumAttempts
	}
	return prFeedbackDefaultMaximumAttempts
}

func stampFactoryTemplateMetadata(canvas *yaml.Canvas, nodeID, templateID string) {
	if canvas == nil || canvas.Spec == nil {
		return
	}
	for i := range canvas.Spec.Nodes {
		node := &canvas.Spec.Nodes[i]
		if node.ID != nodeID {
			continue
		}
		node.Metadata = maps.Clone(node.Metadata)
		if node.Metadata == nil {
			node.Metadata = map[string]any{}
		}
		maps.Copy(node.Metadata, models.FactoryAppTemplateMetadata(templateID, factoryTemplateVersion))
		return
	}
}

func findFactoryAppForDefaults(tx *gorm.DB, organizationID, factoryID, appID uuid.UUID) (*models.Canvas, *models.CanvasVersion, error) {
	canvas, err := models.FindCanvasInTransaction(tx, organizationID, appID)
	if err != nil {
		return nil, nil, err
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != factoryID {
		return nil, nil, fmt.Errorf("canvas %s does not belong to factory %s: %w", appID, factoryID, gorm.ErrRecordNotFound)
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return nil, nil, err
	}
	return canvas, version, nil
}

func materializeNonIntakeFactoryAppDefaults(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	savedSettings *factoryAutomationSettings,
) (*materializedFactoryTemplate, error) {
	handler, err := models.FindPRFeedbackHandlerByCanvasID(tx, canvas.ID)
	if err != nil {
		return nil, err
	}
	if handler != nil && handler.FactoryID == factory.ID {
		return materializePRFeedbackDefaults(tx, factory, canvas, version, handler, savedSettings)
	}
	return materializeFactoryAppGraphDefaults(tx, factory, canvas, version, savedSettings)
}

func materializeFactoryAppGraphDefaults(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	savedSettings *factoryAutomationSettings,
) (*materializedFactoryTemplate, error) {
	// A custom automation can start from a task. That trigger is not the
	// built-in Backlog app, so reset must leave the canvas unchanged.
	if models.FactoryAppTemplateID(version.Nodes) == models.FactoryAppTemplateCustomAutomationID {
		return nil, invalidArgument("factory app has no bundled defaults")
	}
	if onWorkOrderNodeIDFromSpec(models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}) != "" {
		return materializeBacklogDefaults(tx, factory, canvas, version, savedSettings)
	}
	resolved, ok := resolveFactoryTemplate(version.Nodes)
	if !ok {
		return nil, invalidArgument("factory app has no bundled defaults")
	}
	input := deriveFactoryTemplateInput(tx, factory, canvas, version, resolved, savedSettings)
	binding, err := factoryConfigurationSavedBinding(tx, canvas)
	if err != nil {
		return nil, err
	}
	// Reset uses the provider saved on the app. A later workspace host change
	// must not select a template the app was not installed with.
	return materializeFactoryConfigurationBoundTemplate(tx, canvas, resolved, input, binding)
}
