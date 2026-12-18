package factories

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func renderFactoryConfigurationCustom(tx *gorm.DB, factory *models.Factory, canvas *models.Canvas, version *models.CanvasVersion, placement string, authored *models.AutomationSource) (result string, resultErr error) {
	defer func() {
		if resultErr == nil {
			result, resultErr = automations.NormalizeModelSelection(result)
		}
	}()
	var document *automationspec.Document
	var public string
	var parseErr error
	if authored != nil && authored.FactoryID == factory.ID {
		document, public, parseErr = automationspec.ParseStored(authored.Source)
		if parseErr == nil && len(document.Inputs) > 0 {
			// A generated graph cannot recover templates from bound input values.
			if authored.ArtifactRevision != version.ID.String() || validateAutomationCanvasPlacement(document, placement) != nil {
				return "", unrepresentableAutomationCanvas()
			}
			return automationspec.ReplaceName(public, canvas.Name)
		}
	}
	placed := *canvas
	placed.ColumnKey = &placement
	source, err := importAutomationCanvas(tx, factory, &placed, version)
	if err != nil {
		return "", fmt.Errorf("automation %q: %w", canvas.Name, err)
	}
	if authored == nil || authored.FactoryID != factory.ID || authored.ArtifactRevision != version.ID.String() {
		return source, nil
	}
	if parseErr != nil {
		return automationspec.RestoreStoredAgentSelection(source, authored.Source)
	}
	if document.Name != canvas.Name || validateAutomationCanvasPlacement(document, placement) != nil {
		return source, nil
	}
	// The matching revision preserves authored inheritance and comments.
	return public, nil
}

func validateFactoryConfigurationCustom(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, target *factoryConfigurationTarget, current *factoryConfigurationAutomationTarget, placement, source string, supplied map[string]any, resolved map[string]string) (*automationspec.Document, error) {
	document, err := automationspec.Parse(source)
	if err != nil {
		return nil, err
	}
	if err := validateAutomationCanvasPlacement(document, placement); err != nil {
		return nil, err
	}
	factory := target.factory
	if current == nil {
		existing, err := target.findCanvasByName(tx, document.Name)
		if err != nil {
			return nil, err
		}
		if existing != nil && !target.removed[existing.ID] {
			return nil, document.Diagnostic("name", "Use a unique automation name in this workspace.")
		}
	}
	bindings, err := resolveAutomationIntegrations(tx, factory.OrganizationID, document)
	if err != nil {
		return nil, err
	}
	changed, err := factoryConfigurationCustomChanged(current, document.Definition)
	if err != nil {
		return nil, err
	}
	if !changed && !automationIntegrationBindingsChanged(current, bindings) && current.placement == placement && !factoryConfigurationSuppliedInputsChanged(current, supplied) {
		return document, nil
	}
	// Configuration requests check feature access before loading their read inputs.
	if factoryAutomationReads(tx, factory) == nil {
		feature := features.FeatureFactories
		enabled, err := models.OrganizationHasExperimentalFeatures(tx, factory.OrganizationID, feature)
		if err != nil {
			return nil, err
		}
		if !enabled {
			return nil, document.Diagnostic("$", fmt.Sprintf("Enable %s before changing this automation.", feature))
		}
	}

	if err := target.validateCustomSecrets(tx, document); err != nil {
		return nil, err
	}
	var version *models.CanvasVersion
	if current != nil {
		version = current.version
	}
	nodes, _, err := (CanvasAutomationBackend{Deps: deps}).compile(tx, automations.Placement{
		OrganizationID: factory.OrganizationID, FactoryID: factory.ID, Stage: placement,
	}, document, version, versionOwnerID(ctx), resolved)
	if err != nil {
		return nil, err
	}
	// A new custom automation can inherit a different organization connection
	// between plan and apply without changing the workspace configuration.
	if current == nil && target.reads != nil {
		if agent := intakeAgentFromCanvasNodes(nodes); agent != nil {
			state := configurationCustomAgentState{Agent: agent}
			ref, _ := agent.Credentials["integration"].(map[string]any)
			if installation := target.reads.integrationsByName[configString(ref, "name")]; installation != nil {
				state.ConnectionID = installation.ID
			}
			target.newCustomAgents = append(target.newCustomAgents, state)
		}
	}
	return document, nil
}

type publishedStepDirectory struct {
	step      int
	directory string
}

func publishedCustomStepDirectories(nodes []models.Node) []publishedStepDirectory {
	var overrides []publishedStepDirectory
	for _, node := range nodes {
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		steps, _ := node.Configuration["steps"].([]any)
		for i, value := range steps {
			step, _ := value.(map[string]any)
			directory := strings.TrimSpace(configString(step, "workingDirectory"))
			override := publishedStepDirectory{i, directory}
			// Several triggers can publish a copy of the same steps.
			if directory != "" && !slices.Contains(overrides, override) {
				overrides = append(overrides, override)
			}
		}
	}
	return overrides
}

func factoryConfigurationCustomChanged(current *factoryConfigurationAutomationTarget, desired automationspec.Definition) (bool, error) {
	if current == nil || len(current.stepDirectories) > 0 || factoryConfigurationNeedsVerifyDefaults(current) {
		return true, nil
	}
	previous, err := automationspec.Parse(current.source)
	if err != nil {
		return false, err
	}
	previous.Definition.Name = desired.Name
	return !equalCanvasJSON(previous.Definition, desired), nil
}

// Older generated graphs export the same YAML but need one publication to
// install the current GitHub Verify subscription and runner defaults.
func factoryConfigurationNeedsVerifyDefaults(current *factoryConfigurationAutomationTarget) bool {
	if current.placement != models.CanvasColumnKeyVerify || current.version == nil {
		return false
	}
	for _, trigger := range current.version.Nodes {
		template, _ := trigger.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if trigger.Type != models.NodeTypeTrigger || trigger.ComponentName() != "github.onPullRequest" ||
			template["id"] != models.FactoryAppTemplateCustomAutomationID || template["startMode"] != "automatic" {
			continue
		}
		if equalCanvasJSON(trigger.Configuration["actions"], prFeedbackTriggerActions(models.ProviderGitHub)) {
			return true
		}
		for _, edge := range current.version.Edges {
			if edge.SourceID != trigger.ID {
				continue
			}
			runner := findIntakeNode(current.version.Nodes, edge.TargetID)
			if runner != nil && isFactoryAgentHarness(runner.ComponentName()) && !hasVerifyEventHead(runner.Configuration) {
				return true
			}
		}
	}
	return false
}

func configurationAutomationSourceID(factoryID uuid.UUID, placement, id string) uuid.UUID {
	return uuid.NewSHA1(factoryID, []byte("factory-configuration\x00"+placement+"\x00"+id))
}

func createFactoryConfigurationCustom(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, target *factoryConfigurationTarget, stage *factoryConfigurationStageTarget, desired factoryConfigurationAutomation, source string, actor uuid.UUID) (func(), error) {
	placement := configurationStagePlacement(stage)
	document := desired.document
	factory := target.factory
	id := uuid.New()
	artifact, notify, err := (CanvasAutomationBackend{Deps: deps}).apply(ctx, tx, automations.Placement{
		OrganizationID: factory.OrganizationID, FactoryID: factory.ID, Stage: placement,
	}, actor, id, automations.Artifact{}, document, desired.resolvedInputs)
	if err != nil {
		return nil, err
	}
	if desired.displayKey != nil {
		canvas := &models.Canvas{ID: id}
		if err := canvas.SetDisplayColumn(tx, *desired.displayKey); err != nil {
			return nil, err
		}
	}
	if err := saveFactoryConfigurationOwnership(tx, target, stage, desired, id); err != nil {
		return nil, err
	}
	authored := models.AutomationSource{
		ID:             configurationAutomationSourceID(factory.ID, placement, desired.ID),
		OrganizationID: factory.OrganizationID, FactoryID: factory.ID,
		Name: document.Name, Source: source, Revision: 1,
		ArtifactID: artifact.ID, ArtifactRevision: artifact.Revision,
	}
	// Validation allows Save to replace a source whose previous canvas was deleted.
	if err := authored.Save(tx); err != nil {
		return nil, err
	}
	return notify, nil
}

func renameFactoryConfigurationAutomation(tx *gorm.DB, factory *models.Factory, current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation, manifest *factoryConfigurationManifest) error {
	if err := canvases.UpdateCanvasInTransaction(tx, current.canvas, &desired.Name, nil); err != nil {
		return err
	}
	if current.templateID != "" {
		return nil
	}
	source := manifest.Sources[manifest.automationPath(desired.Uses)]
	document, err := automationspec.Parse(source)
	if err != nil {
		return err
	}
	return saveFactoryConfigurationCustomSource(tx, factory, current.canvas, source, document)
}

func validateFactoryConfigurationCustomSecrets(tx *gorm.DB, organizationID uuid.UUID, document *automationspec.Document) error {
	names := make([]string, 0)
	for _, step := range document.Steps {
		names = append(names, step.Secrets...)
	}
	existing, err := models.FindExistingSecretNames(tx, models.DomainTypeOrganization, organizationID, names)
	if err != nil {
		return err
	}
	found := make(map[string]bool, len(existing))
	for _, name := range existing {
		found[name] = true
	}
	return checkFactoryConfigurationCustomSecrets(document, found)
}

func checkFactoryConfigurationCustomSecrets(document *automationspec.Document, found map[string]bool) error {
	for i, step := range document.Steps {
		for j, name := range step.Secrets {
			if !found[name] {
				return document.Diagnostic(fmt.Sprintf("steps[%d].secrets[%d]", i, j), fmt.Sprintf("Create the organization secret %q or select an existing secret.", name))
			}
		}
	}
	return nil
}

func applyFactoryConfigurationCustom(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, target *factoryConfigurationTarget, previous *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation, source string, actor uuid.UUID) (func(), error) {
	factory := target.factory
	version := previous.version
	current, err := models.LockCanvasForUpdate(tx, factory.OrganizationID, previous.canvas.ID)
	if err != nil {
		return nil, err
	}
	if current.FactoryID == nil || *current.FactoryID != factory.ID || current.LiveVersionID == nil || *current.LiveVersionID != version.ID {
		return nil, grpcerrors.FailedPrecondition(nil, "The automation changed. Run plan again before apply.")
	}
	document := desired.document
	nodes, edges, err := (CanvasAutomationBackend{Deps: deps}).compile(tx, automations.Placement{
		OrganizationID: factory.OrganizationID, FactoryID: factory.ID, Stage: desired.placement,
	}, document, version, actor, desired.resolvedInputs)
	if err != nil {
		return nil, err
	}
	if err := canvases.PublishGeneratedCanvasNodes(ctx, tx, current, actor, "Update custom automation", nodes, edges, intakePublisherOptions(deps, factory.OrganizationID)); err != nil {
		return nil, err
	}
	if err := canvases.UpdateCanvasInTransaction(tx, current, &document.Name, nil); err != nil {
		return nil, automationCanvasWriteError(document, err)
	}
	if err := saveFactoryConfigurationCustomSource(tx, factory, current, source, document); err != nil {
		return nil, err
	}
	return func() { canvases.PublishCanvasUpdated(current) }, nil
}

func saveFactoryConfigurationCustomSource(tx *gorm.DB, factory *models.Factory, canvas *models.Canvas, source string, document *automationspec.Document) error {
	authored, err := findLegacyAutomationSource(tx, canvas)
	if err != nil {
		return err
	}
	if authored == nil {
		authored = &models.AutomationSource{ID: canvas.ID, OrganizationID: factory.OrganizationID, FactoryID: factory.ID, ArtifactID: canvas.ID.String()}
	}
	live, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
	if err != nil {
		return err
	}
	if err := checkAutomationCanvasNodes(document, live.Nodes); err != nil {
		return err
	}
	authored.Name = document.Name
	authored.Source = source
	authored.Revision++
	authored.ArtifactRevision = live.ID.String()
	return authored.Save(tx)
}
