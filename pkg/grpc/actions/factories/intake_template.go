package factories

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	factorycomponent "github.com/superplanehq/superplane/pkg/components/factory"
	httpcomponent "github.com/superplanehq/superplane/pkg/components/http"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/integrations/sentry"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/yaml"
)

const (
	// Node identifiers of a generated intake graph. An intake owns its whole
	// canvas, so the identifiers are fixed rather than derived from the source.
	intakeTriggerNodeID             = "trigger"
	intakeFilterNodeID              = "filter"
	intakeEnrichIssueNodeID         = "enrich-issue"
	intakePrepareSlackMentionNodeID = "prepare-slack-mention"
	// Keep these IDs compatible with existing HTTP intakes.
	intakeSentryRecommendedEventRequestNodeID = "get-recommended-sentry-event"
	intakeSentryIssueRequestNodeID            = "get-sentry-issue"
	intakeSentryEventRequestNodeID            = "get-sentry-event"
	intakeSentryEventHasStackNodeID           = "latest-sentry-event-has-stack"
	intakeCreateNodeID                        = "create-work-order"

	intakeAuthorPermissionNodeID    = "get-author-permission"
	intakeAuthorFilterNodeID        = "author-has-repository-access"
	intakeAuthorPermissionCondition = `previous().data.permission in ["triage", "write", "maintain", "admin"] || (previous().data.permission == "read" && previous().data.role_name == "triage")`
	intakeAuthorFallbackUsername    = `{{ root().data.action in ["labeled", "reopened"] ? (root().data.sender?.login ?? "") : "" }}`

	// Legacy node identifiers. A graph generated before intake became
	// create-only still resolves so settings and health keep working.
	intakeAnalysisNodeID         = "analyze"
	intakeThresholdNodeID        = "threshold"
	intakeReportConfidenceNodeID = "report-confidence"

	intakeCreateNodeName = "Create Task"

	intakeFilterComponent           = "if"
	intakeAuthorPermissionComponent = "github.getRepositoryPermission"
	intakeThresholdComponent        = intakeFilterComponent
	intakeCreateComponent           = "createWorkOrder"
	intakeEnrichIssueComponent      = "sentry.enrichIssue"
	intakeHTTPRequestComponent      = "http"

	intakeAddRunErrorNodeID    = "add-run-error"
	intakeAddRunErrorNodeName  = "Record Analysis Failure"
	intakeAddRunErrorComponent = "addRunError"
	intakeAddRunErrorMessage   = "The analysis agent failed. Open the agent logs to find the cause."

	intakeAnalysisTimeoutSeconds = 1800

	// intakeConcurrencyMax is how many items an intake node works on at once.
	// A node runs one execution at a time by default, which makes a batch of
	// items wait for each other: a seeded batch, or a source that reports many
	// items in a burst, would take as long as the sum of its analyses.
	intakeConcurrencyMax = 100

	DefaultIntakeConfidencePct = 65
)

// intakeAnalysisMachineType is the machine the analysis runner asks for. The
// runner components reject a node without one, so the generated graph has to
// name it.
const intakeAnalysisMachineType = runner.MachineTypeE1LargeAMD64

// sentryRequestAuthorization keeps the credentials current when an existing
// HTTP-based intake is rebound to a different Sentry integration.
func sentryRequestAuthorization(binding *intakeBinding) map[string]any {
	integrationName := "Connect Sentry"
	if ref := binding.integrationRef(); ref != nil && strings.TrimSpace(ref.Name) != "" {
		integrationName = ref.Name
	}
	return map[string]any{
		"type":           httpcomponent.AuthorizationTypeIntegrationBearer,
		"integration":    map[string]any{"name": integrationName},
		"integrationKey": sentry.IntegrationAuthTokenKey,
	}
}

// intakeAnalysisComponents are the runners a backlog canvas can score with.
// Creation picks the runner of the workspace agent, but a graph the user
// re-pointed at another runner still has to resolve.
var intakeAnalysisComponents = intakeAgentComponents()

func intakeAgentComponents() []string {
	components := make([]string, 0, len(intakeAgentSpecs)+2)
	components = append(components, models.SuperPlaneRunnerComponent, models.CursorRunnerComponent)
	for _, spec := range intakeAgentSpecs {
		components = append(components, spec.component)
	}

	return components
}

type intakeSpec struct {
	name                 string
	description          string
	triggerComponent     string
	triggerName          string
	triggerConfiguration map[string]any
	createTitle          string
	createDescription    string
}

var intakeSpecsBySource = map[string]intakeSpec{
	models.FactoryIntakeSourceSlackMentions: {
		name:              "Slack mentions",
		description:       "Create a task when someone mentions the Slack app in a channel this intake watches.",
		triggerComponent:  "slack.onAppMention",
		triggerName:       "On App Mention",
		createTitle:       "{{ previous().data.title }}",
		createDescription: "{{ previous().data.description }}",
	},
	models.FactoryIntakeSourceGitHubIssues: {
		name:                 "GitHub issues",
		description:          "Create a work order when a GitHub issue is opened.",
		triggerComponent:     "github.onIssue",
		triggerName:          "On Issue",
		triggerConfiguration: map[string]any{"actions": intakeTriggerActionsFor(defaultIntakeSettings())},
		createTitle:          "{{ root().data.issue.title }}",
		createDescription:    "{{ root().data.issue.body ?? \"\" }}",
	},
	models.FactoryIntakeSourceSentryExceptions: {
		name:                 "Sentry exceptions",
		description:          "Create a work order when a Sentry exception is reported.",
		triggerComponent:     "sentry.onIssue",
		triggerName:          "On Issue Event",
		triggerConfiguration: map[string]any{"actions": intakeSentryActionsFor(defaultSentryIntakeSettings())},
		createTitle:          "{{ root().data.data.issue.title }}",
		createDescription:    sentryIntakeDescriptionExpression,
	},
	models.FactoryIntakeSourcePagerDutyIncidents: {
		name:             "PagerDuty incidents",
		description:      "Create a work order when a PagerDuty incident is triggered.",
		triggerComponent: "pagerduty.onIncident",
		triggerName:      "On Incident",
		triggerConfiguration: map[string]any{
			"events":    []any{"incident.triggered"},
			"urgencies": []any{"high", "low"},
		},
		createTitle:       "{{ root().data.incident.title }}",
		createDescription: "{{ root().data.incident.html_url }}",
	},
	models.FactoryIntakeSourceJiraIssues: {
		name:             "Jira issues",
		description:      "Create a work order when a Jira issue is created or updated.",
		triggerComponent: "jira.onIssue",
		triggerName:      "On Issue",
		triggerConfiguration: map[string]any{
			"events": intakeTriggerEventsFor(defaultJiraIntakeSettings()),
		},
		createTitle: `{{ root().data.issue.key }}: {{ root().data.issue.fields.summary }}`,
		// The raw description field holds an Atlassian Document Format
		// object, so the work order reads the plain text copy the trigger
		// reports next to it.
		createDescription: `{{ root().data.description }}`,
	},
	models.FactoryIntakeSourceDependabotAlerts: {
		name:             "Dependabot alerts",
		description:      "Create a task when GitHub reports a Dependabot alert.",
		triggerComponent: "github.onDependabotAlert",
		triggerName:      "On Dependabot Alert",
		triggerConfiguration: map[string]any{
			"actions": dependabotIntakeActions(),
		},
		createTitle:       dependabotAlertCreateTitle,
		createDescription: dependabotAlertCreateDescription,
	},
	models.FactoryIntakeSourceDatadog: {
		name:             "Datadog errors",
		description:      "Create a work order when Datadog reports a new Error Tracking issue.",
		triggerComponent: "datadog.onErrorTrackingAlert",
		triggerName:      "On Error Tracking Alert",
		triggerConfiguration: map[string]any{
			"alertTransitions": intakeDatadogAlertTransitions(defaultDatadogIntakeSettings()),
		},
		createTitle:       "{{ root().data.title }}",
		createDescription: "{{ root().data.description }}",
	},
	models.FactoryIntakeSourceLinearIssues: {
		name:             "Linear issues",
		description:      "Create a work order when a Linear issue is created in the selected team.",
		triggerComponent: "linear.onIssue",
		triggerName:      "On Issue",
		triggerConfiguration: map[string]any{
			"actions": []any{"create", "update"},
		},
		createTitle:       `{{ root().data.data.identifier }}: {{ root().data.data.title }}`,
		createDescription: `{{ root().data.data.description }}`,
	},
	// The task fields come from the intake settings. See
	// webhookIntakeCreateConfiguration.
	models.FactoryIntakeSourceWebhook: {
		name:                 "Webhook",
		description:          "Create a task when a workspace webhook receives a request.",
		triggerComponent:     factorycomponent.OnWebhookTriggerName,
		triggerName:          "On Workspace Webhook",
		triggerConfiguration: map[string]any{},
	},
}

// Both API errors and transport failures leave the original issue available.
const sentryIntakeDescriptionExpression = `{{ sentryIssueDescription(root().data.data.issue, $["Get Sentry Issue"].data?.body, $["Get Sentry Event"].data?.body, $["Get Recommended Sentry Event"]?.data?.body) }}`

// dependabotAlertCreateTitle names the package, not the manifest, because
// every alert for one package lands on one task. It must match
// dependabot.TaskTitle.
const dependabotAlertCreateTitle = `{{ "Fix Dependabot alerts for " + (root().data.alert.dependency.package.name ?? "a dependency") + ((root().data.alert.dependency.package.ecosystem ?? "") != "" ? " (" + root().data.alert.dependency.package.ecosystem + ")" : "") }}`

// dependabotAlertCreateDescription opens the task with the fix guidance and
// the first alert. A later alert for the same package is appended, so the
// alert block must match dependabot.AlertSection and the guidance must match
// dependabot.packageFixGuidance. One expression keeps a missing field from
// failing the whole description.
const dependabotAlertCreateDescription = `{{ "Fix every open Dependabot alert for " + (root().data.alert.dependency.package.name ?? "a dependency") + ((root().data.alert.dependency.package.ecosystem ?? "") != "" ? " (" + root().data.alert.dependency.package.ecosystem + ")" : "") + ".\nFirst check if the package is a direct dependency in the manifest.\nIf it is direct, update it to the patched version or later.\nIf it is transitive, find the direct dependency that requires it.\nUpdate that direct dependency to a release that requires the patched version.\nUse a version override or resolution only when no such release exists, and say so in the pull request.\nUpdate the lockfile so every listed manifest is fixed.\n\n## Alerts\n\n### #" + string(root().data.alert.number ?? 0) + " " + (root().data.alert.security_advisory.summary ?? "") + "\nSeverity: " + (root().data.alert.security_advisory.severity ?? "") + "\nManifest: " + (root().data.alert.dependency.manifest_path ?? "") + "\nVulnerable versions: " + (root().data.alert.security_vulnerability.vulnerable_version_range ?? "") + "\nPatched version: " + (root().data.alert.security_vulnerability.first_patched_version?.identifier ?? "") + ((root().data.alert.dependency.relationship ?? "") in ["direct", "transitive"] ? "\nRelationship: " + root().data.alert.dependency.relationship : "") + "\n" + (root().data.alert.html_url ?? "") }}`

func intakeSourceByTriggerComponent(component string) (string, bool) {
	for source, spec := range intakeSpecsBySource {
		if spec.triggerComponent == component {
			return source, true
		}
	}
	return "", false
}

func intakeDefaultName(source string) string {
	return intakeSpecsBySource[source].name
}

func intakeDefaultDescription(source string) string {
	return intakeSpecsBySource[source].description
}

// buildIntakeCanvas returns the canvas document for a new intake: listen on the
// source and create a work order. GitHub intakes keep a filter node so label
// and assignment settings have somewhere to live. Planning happens
// on the factory Backlog canvas after the work order exists.
func buildIntakeCanvas(request intakeCanvasRequest) (*yaml.Canvas, error) {
	spec, ok := intakeSpecsBySource[request.Source]
	if !ok {
		return nil, models.ErrFactoryIntakeSourceInvalid
	}

	name := strings.TrimSpace(request.Name)
	if name == "" {
		name = spec.name
	}

	nodes := []yaml.Node{
		{
			ID:            intakeTriggerNodeID,
			Name:          spec.triggerName,
			Type:          yaml.NodeTypeTrigger,
			Component:     spec.triggerComponent,
			Configuration: intakeTriggerConfiguration(spec, request),
			Metadata:      intakeTriggerMetadata(request.Source, request.Settings),
			Integration:   request.Binding.integrationRef(),
			Position:      yaml.Position{X: 160, Y: 80},
		},
	}
	edges := []yaml.Edge{}
	createY := 260

	if intakeSourceHasFilterNode(request.Source) {
		settings := intakeSettingsOrDefault(request.Source, request.Settings)
		if request.Source == models.FactoryIntakeSourceGitHubIssues {
			settings = deriveGitHubIssueListening(settings)
		}
		nodes = append(nodes, yaml.Node{
			ID:        intakeFilterNodeID,
			Name:      "Matches filters?",
			Type:      yaml.NodeTypeAction,
			Component: intakeFilterComponent,
			Configuration: map[string]any{
				"expression": intakeFilterExpressionFor(request.Source, settings),
			},
			Concurrency: intakeConcurrency(),
			Position:    yaml.Position{X: 160, Y: 260},
		})
		edges = append(edges,
			yaml.Edge{Channel: "default", SourceID: intakeTriggerNodeID, TargetID: intakeFilterNodeID},
			yaml.Edge{Channel: "true", SourceID: intakeFilterNodeID, TargetID: intakeCreateNodeID},
		)
		createY = 440
	} else {
		edges = append(edges, yaml.Edge{Channel: "default", SourceID: intakeTriggerNodeID, TargetID: intakeCreateNodeID})
	}
	if request.Source == models.FactoryIntakeSourceSentryExceptions {
		for _, requestNode := range []struct {
			id, name, url string
		}{
			{intakeSentryIssueRequestNodeID, "Get Sentry Issue", "{{ root().data.issueApiUrl }}"},
			{intakeSentryEventRequestNodeID, "Get Sentry Event", "{{ root().data.issueApiUrl }}events/latest/"},
			{intakeSentryRecommendedEventRequestNodeID, "Get Recommended Sentry Event", "{{ root().data.issueApiUrl }}events/recommended/"},
		} {
			nodes = append(nodes, yaml.Node{
				ID:        requestNode.id,
				Name:      requestNode.name,
				Type:      yaml.NodeTypeAction,
				Component: intakeHTTPRequestComponent,
				Configuration: map[string]any{
					"method":                 "GET",
					"url":                    requestNode.url,
					"authorization":          sentryRequestAuthorization(request.Binding),
					"redactSensitiveHeaders": true,
				},
				Concurrency: intakeConcurrency(),
				Position:    yaml.Position{X: 160, Y: createY},
			})
			createY += 180
			if requestNode.id == intakeSentryEventRequestNodeID {
				nodes = append(nodes, yaml.Node{
					ID:        intakeSentryEventHasStackNodeID,
					Name:      "Latest event has a stack?",
					Type:      yaml.NodeTypeAction,
					Component: intakeFilterComponent,
					Configuration: map[string]any{
						"expression": `sentryEventHasStack($["Get Sentry Event"].data?.body)`,
					},
					Concurrency: intakeConcurrency(),
					Position:    yaml.Position{X: 160, Y: createY},
				})
				createY += 180
			}
		}
		edges = slices.DeleteFunc(edges, func(edge yaml.Edge) bool {
			return edge.SourceID == intakeFilterNodeID && edge.TargetID == intakeCreateNodeID
		})
		edges = append(edges,
			yaml.Edge{Channel: "true", SourceID: intakeFilterNodeID, TargetID: intakeSentryIssueRequestNodeID},
			yaml.Edge{Channel: "success", SourceID: intakeSentryIssueRequestNodeID, TargetID: intakeSentryEventRequestNodeID},
			yaml.Edge{Channel: "failure", SourceID: intakeSentryIssueRequestNodeID, TargetID: intakeSentryEventRequestNodeID},
			yaml.Edge{Channel: "success", SourceID: intakeSentryEventRequestNodeID, TargetID: intakeSentryEventHasStackNodeID},
			yaml.Edge{Channel: "failure", SourceID: intakeSentryEventRequestNodeID, TargetID: intakeSentryEventHasStackNodeID},
			yaml.Edge{Channel: "true", SourceID: intakeSentryEventHasStackNodeID, TargetID: intakeCreateNodeID},
			yaml.Edge{Channel: "false", SourceID: intakeSentryEventHasStackNodeID, TargetID: intakeSentryRecommendedEventRequestNodeID},
			yaml.Edge{Channel: "success", SourceID: intakeSentryRecommendedEventRequestNodeID, TargetID: intakeCreateNodeID},
			yaml.Edge{Channel: "failure", SourceID: intakeSentryRecommendedEventRequestNodeID, TargetID: intakeCreateNodeID},
		)
	}

	if request.Source == models.FactoryIntakeSourceSlackMentions {
		scope := slackIntakeScopeConfiguration(slackIntakeScopeResource(nodes[0].Configuration))
		if scope == nil {
			return nil, invalidArgument("Select at least one Slack channel or select All channels.")
		}
		nodes[0].Configuration = scope
		prepareConfiguration := maps.Clone(scope)
		prepareConfiguration["mention"] = "{{ root().data }}"
		nodes = append(nodes, yaml.Node{
			ID:            intakePrepareSlackMentionNodeID,
			Name:          "Prepare Slack Mention",
			Type:          yaml.NodeTypeAction,
			Component:     slack.PrepareMentionActionName,
			Integration:   request.Binding.integrationRef(),
			Configuration: prepareConfiguration,
			Position:      yaml.Position{X: 160, Y: 260},
		})
		edges = []yaml.Edge{
			{Channel: "default", SourceID: intakeTriggerNodeID, TargetID: intakePrepareSlackMentionNodeID},
			{Channel: "default", SourceID: intakePrepareSlackMentionNodeID, TargetID: intakeCreateNodeID},
		}
		createY = 440
	}

	createConfiguration := map[string]any{
		"title":       spec.createTitle,
		"description": spec.createDescription,
	}
	if request.Source == models.FactoryIntakeSourceWebhook {
		createConfiguration = webhookIntakeCreateConfiguration(intakeSettingsOrDefault(request.Source, request.Settings))
	}
	if request.Source == models.FactoryIntakeSourceSlackMentions {
		createConfiguration["originUrl"] = "{{ previous().data.threadUrl }}"
	}
	if request.Settings.TaskLabels != nil {
		createConfiguration["labels"] = request.Settings.TaskLabels
	}
	nodes = append(nodes, yaml.Node{
		ID:            intakeCreateNodeID,
		Name:          intakeCreateNodeName,
		Type:          yaml.NodeTypeAction,
		Component:     intakeCreateComponent,
		Configuration: createConfiguration,
		Concurrency:   intakeConcurrency(),
		Position:      yaml.Position{X: 160, Y: createY},
	})

	if intakeSourceSupportsDefaultOwner(request.Source) {
		nodes[len(nodes)-1].Configuration["defaultOwnerId"] = request.Settings.DefaultOwnerID
	}

	return &yaml.Canvas{
		APIVersion: yaml.APIVersion,
		Kind:       yaml.KindCanvas,
		Metadata: &yaml.CanvasMetadata{
			Name:        name,
			Description: spec.description,
		},
		Spec: &yaml.CanvasSpec{
			Edges: edges,
			Nodes: nodes,
		},
	}, nil
}

// intakeConcurrency returns the concurrency of one intake node. Each node owns
// its spec, so a later edit to one node cannot reach the others. Only action
// nodes take a spec; a trigger has no queue to widen.
func intakeConcurrency() *yaml.ConcurrencySpec {
	max := intakeConcurrencyMax
	return &yaml.ConcurrencySpec{Max: &max}
}

func ensureIntakeFilterNode(
	nodes []models.Node,
	edges []models.Edge,
	graph intakeGraph,
) ([]models.Node, []models.Edge, intakeGraph, error) {
	if graph.FilterNodeID != "" {
		return nodes, edges, graph, nil
	}
	if graph.TriggerNodeID == "" || graph.CreateNodeID == "" {
		return nil, nil, graph, fmt.Errorf("intake automation has no filter to update")
	}

	nodes = upsertIntakeNode(nodes, models.Node{
		ID:   intakeFilterNodeID,
		Name: "Matches filters?",
		Type: models.NodeTypeComponent,
		Ref: models.NodeRef{
			Component: &models.ComponentRef{Name: intakeFilterComponent},
		},
		Configuration: map[string]any{
			"expression": "true",
		},
		Position:    models.Position{X: 160, Y: 260},
		Concurrency: intakeModelConcurrency(),
	})
	graph.FilterNodeID = intakeFilterNodeID

	edges = slices.DeleteFunc(edges, func(edge models.Edge) bool {
		return edge.SourceID == graph.TriggerNodeID && edge.TargetID == graph.CreateNodeID
	})
	edges = ensureIntakeEdge(edges, models.Edge{
		Channel:  "default",
		SourceID: graph.TriggerNodeID,
		TargetID: intakeFilterNodeID,
	})
	edges = ensureIntakeEdge(edges, models.Edge{
		Channel:  "true",
		SourceID: intakeFilterNodeID,
		TargetID: graph.CreateNodeID,
	})
	return nodes, edges, graph, nil
}

func configureIntakeAuthorAccess(
	nodes []models.Node,
	edges []models.Edge,
	graph intakeGraph,
	enabled bool,
) ([]models.Node, []models.Edge, error) {
	// Publishing can rename re-created nodes; reuse their live IDs and remove old duplicates.
	removedIDs := map[string]bool{}
	nodes = slices.DeleteFunc(nodes, func(node models.Node) bool {
		remove := (isIntakeAuthorPermissionNode(&node) && (!enabled || node.ID != graph.AuthorPermissionNodeID)) ||
			(isIntakeAuthorFilterNode(&node) && (!enabled || node.ID != graph.AuthorFilterNodeID))
		if remove {
			removedIDs[node.ID] = true
		}
		return remove
	})
	edges = slices.DeleteFunc(edges, func(edge models.Edge) bool {
		return removedIDs[edge.SourceID] || removedIDs[edge.TargetID]
	})
	if !enabled {
		return nodes, ensureIntakeEdge(edges, models.Edge{
			Channel:  "true",
			SourceID: graph.FilterNodeID,
			TargetID: graph.CreateNodeID,
		}), nil
	}

	trigger := findIntakeNode(nodes, graph.TriggerNodeID)
	if trigger == nil {
		return nil, nil, fmt.Errorf("intake automation has no GitHub trigger")
	}
	repository, _ := trigger.Configuration["repository"].(string)
	if strings.TrimSpace(repository) == "" {
		return nil, nil, fmt.Errorf("intake automation has no GitHub repository")
	}
	if trigger.IntegrationID == nil || strings.TrimSpace(*trigger.IntegrationID) == "" {
		return nil, nil, fmt.Errorf("intake automation has no GitHub integration")
	}

	permissionNode := models.Node{
		ID:   intakeAuthorPermissionNodeID,
		Name: "Get Author Repository Permission",
		Type: models.NodeTypeComponent,
		Ref: models.NodeRef{
			Component: &models.ComponentRef{Name: intakeAuthorPermissionComponent},
		},
		Configuration: map[string]any{
			"repository":       repository,
			"username":         "{{ root().data.issue.user.login }}",
			"fallbackUsername": intakeAuthorFallbackUsername,
		},
		Position:      models.Position{X: 160, Y: 440},
		Concurrency:   intakeModelConcurrency(),
		IntegrationID: trigger.IntegrationID,
	}
	if graph.AuthorPermissionNodeID != "" {
		permissionNode.ID = graph.AuthorPermissionNodeID
	}
	authorFilterNode := models.Node{
		ID:   intakeAuthorFilterNodeID,
		Name: "Author Has Repository Access?",
		Type: models.NodeTypeComponent,
		Ref: models.NodeRef{
			Component: &models.ComponentRef{Name: intakeFilterComponent},
		},
		Configuration: map[string]any{
			"expression": intakeAuthorPermissionCondition,
		},
		Position:    models.Position{X: 160, Y: 620},
		Concurrency: intakeModelConcurrency(),
	}
	if graph.AuthorFilterNodeID != "" {
		authorFilterNode.ID = graph.AuthorFilterNodeID
	}
	nodes = upsertIntakeNode(nodes, permissionNode)
	nodes = upsertIntakeNode(nodes, authorFilterNode)

	edges = slices.DeleteFunc(edges, func(edge models.Edge) bool {
		return edge.SourceID == graph.FilterNodeID &&
			(edge.TargetID == graph.CreateNodeID || edge.TargetID == permissionNode.ID)
	})
	edges = ensureIntakeEdge(edges, models.Edge{
		Channel:  "true",
		SourceID: graph.FilterNodeID,
		TargetID: permissionNode.ID,
	})
	edges = ensureIntakeEdge(edges, models.Edge{
		Channel:  "default",
		SourceID: permissionNode.ID,
		TargetID: authorFilterNode.ID,
	})
	edges = ensureIntakeEdge(edges, models.Edge{
		Channel:  "true",
		SourceID: authorFilterNode.ID,
		TargetID: graph.CreateNodeID,
	})
	return nodes, edges, nil
}

func intakeModelConcurrency() *models.ConcurrencySpec {
	max := intakeConcurrencyMax
	return &models.ConcurrencySpec{Max: &max}
}

func upsertIntakeNode(nodes []models.Node, updated models.Node) []models.Node {
	for i := range nodes {
		if nodes[i].ID == updated.ID {
			nodes[i] = updated
			return nodes
		}
	}
	return append(nodes, updated)
}

func ensureIntakeEdge(edges []models.Edge, expected models.Edge) []models.Edge {
	if slices.Contains(edges, expected) {
		return edges
	}
	return append(edges, expected)
}

// intakeTriggerConfiguration lays the binding over the template so the trigger
// listens on a concrete resource. The template map is shared between intakes,
// so it is copied rather than written to.
func intakeTriggerConfiguration(spec intakeSpec, request intakeCanvasRequest) map[string]any {
	binding := request.Binding
	configuration := make(map[string]any, len(spec.triggerConfiguration)+len(binding.configuration()))
	for name, value := range spec.triggerConfiguration {
		configuration[name] = value
	}
	for name, value := range binding.configuration() {
		configuration[name] = value
	}
	if request.Source == models.FactoryIntakeSourceGitHubIssues {
		configuration["actions"] = intakeTriggerActionsFor(deriveGitHubIssueListening(intakeSettingsOrDefault(request.Source, request.Settings)))
	}
	settings := intakeSettingsOrDefault(request.Source, request.Settings)
	switch request.Source {
	case models.FactoryIntakeSourceJiraIssues:
		configuration["events"] = intakeTriggerEventsFor(settings)
	case models.FactoryIntakeSourceSentryExceptions:
		configuration["actions"] = intakeSentryActionsFor(settings)
	case models.FactoryIntakeSourceDatadog:
		configuration["alertTransitions"] = intakeDatadogAlertTransitions(settings)
	}
	if request.Source == models.FactoryIntakeSourceLinearIssues {
		applyLinearTriggerConfiguration(configuration, linearTriggerSettings(request.Settings, configuration))
	}
	if request.Source == models.FactoryIntakeSourceSentryExceptions {
		projects := request.Settings.SentryProjectIDs
		if len(projects) == 0 {
			projects = sentryProjectIDsFromConfiguration(configuration)
		}
		if len(projects) > 0 {
			applySentryProjectConfiguration(configuration, projects)
		}
	}

	return configuration
}

func intakeTriggerMetadata(source string, settings intakeSettings) map[string]any {
	settings = intakeSettingsOrDefault(source, settings)
	metadata := map[string]any{"intakeConfidencePct": settings.ConfidencePct}
	if settings.listeningConfigured {
		metadata["intakeExplicitIssueEvents"] = true
	}
	if source == models.FactoryIntakeSourceJiraIssues {
		maps.Copy(metadata, jiraCompletionMetadata(settings))
	}
	return metadata
}

func intakeSettingsOrDefault(source string, settings intakeSettings) intakeSettings {
	if settings.configured || settings.ConfidencePct != 0 {
		return settings
	}
	if source == models.FactoryIntakeSourceJiraIssues {
		return defaultJiraIntakeSettings()
	}
	if source == models.FactoryIntakeSourceSentryExceptions {
		return defaultSentryIntakeSettings()
	}
	if source == models.FactoryIntakeSourceDependabotAlerts {
		return defaultDependabotIntakeSettings()
	}
	if source == models.FactoryIntakeSourceDatadog {
		return defaultDatadogIntakeSettings()
	}
	if source == models.FactoryIntakeSourceLinearIssues {
		return defaultLinearIntakeSettings()
	}
	if source == models.FactoryIntakeSourceWebhook {
		return defaultWebhookIntakeSettings()
	}
	return defaultIntakeSettings()
}

func intakeRefinementConfiguration(agent *intakeAgent, vcsName string) map[string]any {
	configuration := intakeRunnerConfiguration(agent, vcsName)
	configuration[runner.SkipSetupCommandsField] = true
	configuration["steps"] = []any{
		map[string]any{
			"name":             "Refine Task",
			"type":             "prompt",
			"workingDirectory": "repo",
			"prompt":           intakeRefinementPrompt(),
		},
	}
	return configuration
}

func intakeRunnerConfiguration(agent *intakeAgent, vcsName string) map[string]any {
	if strings.TrimSpace(vcsName) == "" {
		vcsName = intakeGitHubAppName
	}

	configuration := map[string]any{
		models.AutomationRequestedModelKey: "",
		"machineType":                      intakeAnalysisMachineType,
		"executionTimeoutSeconds":          intakeAnalysisTimeoutSeconds,
		"environmentFrom": []any{
			map[string]any{
				"source": "integration",
				"integration": map[string]any{
					"name": vcsName,
				},
			},
		},
		"environment": []any{
			map[string]any{
				"name":        "REPO_URL",
				"value":       "{{ root().data.workOrder.repository_url }}",
				"valueSource": "literal",
			},
			map[string]any{
				"name":        "BASE",
				"value":       "{{ root().data.workOrder.default_branch }}",
				"valueSource": "literal",
			},
		},
	}

	if credentials := agent.credentials(); credentials != nil {
		configuration["credentials"] = credentials
	}
	if model := agent.model(); model != "" {
		configuration["model"] = model
	}
	agent.applyLLMProvider(configuration)

	return configuration
}

// intakeRefinementPrompt is the finite planning run. It writes the plan and
// the checks, asks in the task chat, and stops. New and reset Backlog
// templates use this prompt. Saved canvases stay unchanged until reset.
func intakeRefinementPrompt() string {
	rules := models.FinitePlanningInstructions()
	head, rest, ok := strings.Cut(rules, "\n\n")
	if !ok {
		return rules
	}
	return head + "\n\n{{ root().data.workOrder }}\n\n" + rest
}

var intakeThresholdPattern = regexp.MustCompile(`>=\s*(\d+)`)

// intakeConfidenceFromExpression reads a legacy score gate back out of a
// generated expression. A hand-edited expression that no longer matches
// reports false so callers can leave the value alone instead of guessing.
func intakeConfidenceFromExpression(expression string) (int, bool) {
	match := intakeThresholdPattern.FindStringSubmatch(expression)
	if match == nil {
		return 0, false
	}

	confidence, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}

	return clampIntakeConfidence(confidence), true
}

func clampIntakeConfidence(confidencePct int) int {
	if confidencePct < 0 {
		return 0
	}
	if confidencePct > 100 {
		return 100
	}
	return confidencePct
}
