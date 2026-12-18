package factories

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func factoryConfigurationBindingFromGraph(version *models.CanvasVersion, templateID string) factoryConfigurationBinding {
	binding := factoryConfigurationBinding{}
	nodes := version.Nodes
	if source := strings.TrimPrefix(templateID, "intake:"); source != templateID {
		spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
		graph := resolveIntakeGraph(source, spec)
		if trigger := findIntakeNode(version.Nodes, graph.TriggerNodeID); trigger != nil {
			nodes = []models.Node{*trigger}
			binding.ResourceID = graph.TriggerResourceID(spec)
			if models.IsWorkspaceRepositoriesExpression(binding.ResourceID) {
				binding.ResourceID = ""
			}
			binding.TeamID = configString(trigger.Configuration, "team")
		}
	}
	for _, node := range nodes {
		if isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		if binding.IntegrationID == "" && node.IntegrationID != nil {
			binding.IntegrationID = *node.IntegrationID
		}
		if binding.ResourceID == "" {
			binding.ResourceID = staticConfigString(node.Configuration, "repository")
		}
	}
	return binding
}

func supplementFactoryConfigurationRecordSettings(automation *factoryConfigurationAutomationTarget, metadata factoryConfigurationAutomationMetadata) {
	if metadata.intake != nil {
		settings, _ := automation.settings["intake"].(map[string]any)
		settings["paused"] = metadata.intake.Paused()
		defaults, _ := automation.defaultSettings["intake"].(map[string]any)
		defaults["paused"] = false
	}
	if metadata.handler != nil && automation.templateID == prFeedbackChecksTemplateID {
		settings, _ := automation.settings["pr_feedback"].(map[string]any)
		settings["maximum_attempts"] = prFeedbackResetMaximumAttempts(metadata.handler)
		defaults, _ := automation.defaultSettings["pr_feedback"].(map[string]any)
		defaults["maximum_attempts"] = prFeedbackDefaultMaximumAttempts
	}
}

func configurationManifestReference(stage, automation string) string {
	return "__MANIFEST_AUTOMATION__" + stage + "/" + automation
}

func customReviewProducer(document *automationspec.Document) bool {
	return document != nil && slices.Contains(document.GitHubPullRequestTools, "report_pull_request_review") &&
		slices.ContainsFunc(document.Triggers, func(t automationspec.Trigger) bool { return t.Uses == automationspec.PullRequestUpdated })
}

func customReviewSource(factory *models.Factory, stage string, document *automationspec.Document) bool {
	return factoryVCSProviderOrDefault(factory) == models.ProviderGitHub && stage == models.CanvasColumnKeyVerify && customReviewProducer(document)
}

func reviewSourceTrigger(template string) string {
	switch template {
	case prFeedbackDiscussionTemplateID:
		return codeReviewTrigger
	case reviewRequestTemplateID:
		return reviewRequestTriggerNodeID
	}
	return ""
}

func configurationReviewReference(target *factoryConfigurationTarget, canvasID string, customOnly bool) map[string]any {
	for _, stage := range target.stages {
		for _, automation := range stage.automations {
			if automation.canvas.ID.String() != canvasID {
				continue
			}
			if automation.templateID == "risk-score" && !customOnly {
				return map[string]any{"stage": stage.stage.ConfigurationID, "automation": automation.id}
			}
			if automation.templateID == "" {
				document, err := automationspec.Parse(automation.source)
				if err == nil && customReviewSource(target.factory, stage.stage.Key, document) {
					return map[string]any{"stage": stage.stage.ConfigurationID, "automation": automation.id}
				}
			}
		}
	}
	return nil
}

func exportFactoryConfigurationDependencies(target *factoryConfigurationTarget, strict bool) error {
	for _, stage := range target.stages {
		for _, automation := range stage.automations {
			if reviewSourceTrigger(automation.templateID) == "" {
				continue
			}
			trigger := findIntakeNode(automation.version.Nodes, reviewSourceTrigger(automation.templateID))
			if trigger == nil && automation.templateID == prFeedbackDiscussionTemplateID {
				continue
			}
			if trigger == nil {
				return fmt.Errorf("Review request has no source trigger")
			}
			reference := configurationReviewReference(target, configString(trigger.Configuration, "app"), automation.templateID == prFeedbackDiscussionTemplateID)
			if reference == nil {
				if strict {
					return unsupportedConfigurationTarget(fmt.Sprintf("Select an eligible review source for automation %q before export.", automation.canvas.Name))
				}
				continue
			}
			section, _ := automation.settings["template"].(map[string]any)
			if section == nil {
				section = map[string]any{}
				automation.settings["template"] = section
			}
			section["merge_confidence"] = reference
		}
	}
	return nil
}

func resolveFactoryConfigurationDependencies(manifest *factoryConfigurationManifest, target *factoryConfigurationTarget) *pb.FactoryConfigurationDiagnostic {
	type candidate struct {
		stage, id, canvas string
		custom            bool
	}
	fixSources := map[string]bool{}
	candidates := map[[2]string]candidate{}
	for _, stage := range manifest.Stages {
		for _, automation := range stage.Automations {
			custom := customReviewSource(target.factory, stage.Key, automation.document)
			if !custom && (automation.prepared == nil || automation.prepared.TemplateID != "risk-score") {
				continue
			}
			canvas := configurationManifestReference(stage.Key, automation.ID)
			if current := automation.current; current != nil {
				canvas = current.canvas.ID.String()
			}
			candidates[[2]string{stage.ID, automation.ID}] = candidate{stage.ID, automation.ID, canvas, custom}
		}
	}
	for i := range manifest.Stages {
		stage := &manifest.Stages[i]
		for j := range stage.Automations {
			automation := &stage.Automations[j]
			if automation.prepared == nil || reviewSourceTrigger(automation.prepared.TemplateID) == "" || (automation.prepared.TemplateID == prFeedbackDiscussionTemplateID && !automation.dependencyPresent) {
				continue
			}
			field := fmt.Sprintf("stages[%d].automations[%d].with.template.merge_confidence", i, j)
			var selected candidate
			if automation.dependencyPresent {
				reference, ok := automation.dependency.(map[string]any)
				if !ok || len(reference) != 2 {
					return configurationDiagnostic(field, "Use a mapping with stage and automation identities.")
				}
				stageKey, stageOK := reference["stage"].(string)
				id, idOK := reference["automation"].(string)
				if !stageOK || !idOK {
					return configurationDiagnostic(field, "Use explicit stage and automation strings.")
				}
				var exists bool
				selected, exists = candidates[[2]string{stageKey, id}]
				if !exists {
					return configurationDiagnostic(field, "Select a Merge confidence automation included in this manifest.")
				}
			} else {
				builtIns := 0
				for _, c := range candidates {
					if !c.custom {
						selected = c
						builtIns++
					}
				}
				if builtIns != 1 {
					return configurationDiagnostic(field, "Select a Merge confidence automation. Inference requires exactly one candidate.")
				}
			}
			if automation.prepared.TemplateID == prFeedbackDiscussionTemplateID {
				if !selected.custom || fixSources[selected.canvas] {
					return configurationDiagnostic(field, "Choose one feedback automation per custom review source.")
				}
				fixSources[selected.canvas] = true
			}
			trigger := findIntakeNode(automation.prepared.Nodes, reviewSourceTrigger(automation.prepared.TemplateID))
			if trigger == nil {
				return configurationDiagnostic(field, "The Review request trigger is missing.")
			}
			trigger.Configuration["app"] = selected.canvas
			section, _ := automation.With["template"].(map[string]any)
			if section == nil {
				section = map[string]any{}
				automation.With["template"] = section
			}
			section["merge_confidence"] = map[string]any{"stage": selected.stage, "automation": selected.id}
		}
	}
	return nil
}

func factoryConfigurationBindingChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation) bool {
	return desired.prepared != nil && current.binding != desired.prepared.Binding
}

func factoryConfigurationReviewSourceChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation) bool {
	if desired.prepared == nil || reviewSourceTrigger(current.templateID) == "" {
		return false
	}
	previous := findIntakeNode(current.version.Nodes, reviewSourceTrigger(current.templateID))
	requested := findIntakeNode(desired.prepared.Nodes, reviewSourceTrigger(current.templateID))
	return previous != nil && requested != nil && previous.Configuration["app"] != requested.Configuration["app"]
}

func configurationTokenNodes(nodes []models.Node) []models.Node {
	snapshot := append([]models.Node(nil), nodes...)
	for i := range snapshot {
		configuration := make(map[string]any, len(snapshot[i].Configuration))
		for key, value := range snapshot[i].Configuration {
			if key != "credentials" {
				configuration[key] = value
			}
		}
		snapshot[i].Configuration = configuration
	}
	return snapshot
}

func replaceConfigurationCanvasReferences(nodes []models.Node, replacements map[string]string) ([]models.Node, error) {
	encoded, err := json.Marshal(nodes)
	if err != nil {
		return nil, err
	}
	var result []models.Node
	if err := json.Unmarshal(encoded, &result); err != nil {
		return nil, err
	}
	for i := range result {
		node := &result[i]
		app, _ := node.Configuration["app"].(string)
		if id, exists := replacements[app]; exists {
			node.Configuration["app"] = id
		}
	}
	return result, nil
}

func saveFactoryConfigurationOwnership(tx *gorm.DB, target *factoryConfigurationTarget, stage *factoryConfigurationStageTarget, desired factoryConfigurationAutomation, canvasID uuid.UUID) error {
	// Save retains an existing binding when YAML moves an automation.
	owner := models.FactoryConfigurationAutomation{OrganizationID: target.factory.OrganizationID, FactoryID: target.factory.ID, LineID: target.line.ID, StageKey: stage.key, ManifestID: desired.ID, CanvasID: canvasID}
	if desired.document != nil {
		// A non-nil empty map clears previously supplied values.
		owner.SuppliedInputs = datatypes.JSONMap(desired.With)
		if owner.SuppliedInputs == nil {
			owner.SuppliedInputs = datatypes.JSONMap{}
		}
	}
	return owner.Save(tx)
}

func publishFactoryConfigurationBuiltIn(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, target *factoryConfigurationTarget, desired factoryConfigurationAutomation, current *factoryConfigurationAutomationTarget, canvasID, actor uuid.UUID, references map[string]string) (func(), error) {
	prepared := desired.prepared
	// Publish the validated graph. Public model IDs are not runner configuration.
	nodes, edges, err := replaceConfigurationIntakeTriggerForBinding(tx, current, prepared, prepared.Nodes, prepared.Edges)
	if err != nil {
		return nil, err
	}
	replacements := map[string]string{factoryCanvasIDPlaceholder: canvasID.String()}
	for key, value := range references {
		replacements[key] = value
	}
	nodes, err = replaceConfigurationCanvasReferences(nodes, replacements)
	if err != nil {
		return nil, err
	}
	var canvas *models.Canvas
	if current == nil {
		// Setup runs only after all canvas rows exist, including dependency sources.
		canvas, err = models.FindCanvasInTransaction(tx, target.factory.OrganizationID, canvasID)
	} else {
		canvas = current.canvas
	}
	if err != nil {
		return nil, err
	}
	if err := canvases.PublishGeneratedCanvasNodes(ctx, tx, canvas, actor, "Apply workspace built-in automation", nodes, edges, intakePublisherOptions(deps, canvas.OrganizationID)); err != nil {
		return nil, err
	}
	if err := canvases.UpdateCanvasInTransaction(tx, canvas, &desired.Name, nil); err != nil {
		return nil, err
	}
	live, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
	if err != nil {
		return nil, err
	}
	canvas.LiveVersionID = &live.ID
	for _, node := range live.Nodes {
		if node.ErrorMessage == nil || node.HasHostedReadinessError() {
			continue
		}
		if current != nil {
			previous := findIntakeNode(current.version.Nodes, node.ID)
			// An unrelated settings change can retain an existing unsupported node.
			if previous != nil && previous.ErrorMessage != nil && *previous.ErrorMessage == *node.ErrorMessage && equalCanvasJSON(previous.Ref, node.Ref) {
				unboundIntake := prepared.IntakeSource != "" && current.binding.IntegrationID == "" && node.IntegrationID == nil && previous.IntegrationID == nil
				if equalCanvasJSON(previous.Configuration, node.Configuration) || unboundIntake && *node.ErrorMessage == fmt.Sprintf("integration is required for %s", node.ComponentName()) {
					continue
				}
			}
		}
		return nil, grpcerrors.FailedPrecondition(nil, fmt.Sprintf("Cannot set up %q, node %q: %s", desired.Name, node.Name, *node.ErrorMessage))
	}
	if current == nil && prepared.IntakeSource != "" {
		intake, err := target.factory.CreateIntake(tx, canvas.ID, prepared.IntakeSource)
		if err != nil {
			return nil, err
		}
		if err := intake.SkipInitialImport(tx); err != nil {
			return nil, err
		}
		if prepared.Paused {
			if err := intake.SetPaused(tx, true); err != nil {
				return nil, err
			}
		}
	}
	metadata := factoryConfigurationAutomationMetadata{}
	if current != nil {
		metadata = current.metadata.forFactory(target.factory)
	}
	if metadata.intake != nil && metadata.intake.Paused() != prepared.Paused {
		if err := metadata.intake.SetPaused(tx, prepared.Paused); err != nil {
			return nil, err
		}
	}
	handler := metadata.handler
	if current == nil && prepared.PRFeedbackSource != "" {
		handler, err = target.factory.CreatePRFeedbackHandler(tx, canvas.ID, models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest, prepared.PRFeedbackSource)
		if err != nil {
			return nil, err
		}
	}
	if handler != nil && prepared.PRFeedbackSource == models.FactoryPRFeedbackHandlerSourcePullRequestChecks && (handler.MaximumAttempts == nil || *handler.MaximumAttempts != prepared.MaximumAttempts) {
		if err := handler.SetMaximumAttempts(tx, prepared.MaximumAttempts); err != nil {
			return nil, err
		}
	}
	if current == nil {
		if template, exists := lookupFactoryAppTemplate(prepared.TemplateID, factoryVCSProviderOrDefault(target.factory)); exists {
			content, err := materializeFactoryConsole(template, canvas.ID.String(), desired.Name)
			if err != nil {
				return nil, err
			}
			console, err := yaml.ConsoleFromYML([]byte(content))
			if err != nil {
				return nil, err
			}
			if _, err := models.UpsertCanvasVersionConsoleInTransaction(tx, canvas.ID, console.Panels(), console.Layout()); err != nil {
				return nil, err
			}
		}
	}
	return func() { canvases.PublishCanvasUpdated(canvas) }, nil
}
