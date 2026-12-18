package factories

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type configurationCustomAgentState struct {
	Agent        *intakeAgent
	ConnectionID uuid.UUID
}

type factoryConfigurationTarget struct {
	newCustomAgents []configurationCustomAgentState
	removed         map[uuid.UUID]bool
	reads           *factoryAutomationReadInputs
	validation      *factoryConfigurationValidationInputs
	factory         *models.Factory
	line            *models.FactoryLine
	stages          []*factoryConfigurationStageTarget
	ownership       []models.FactoryConfigurationAutomation
	repositories    *factoryConfigurationRepositories
}

type factoryConfigurationStageTarget struct {
	stage       models.FactoryLineStage
	key         string
	run         string
	runner      *factoryConfigurationAutomationTarget
	automations []*factoryConfigurationAutomationTarget
}

type factoryConfigurationAutomationMetadata struct {
	source  *models.AutomationSource
	intake  *models.FactoryIntake
	handler *models.FactoryPRFeedbackHandler
}

// Rendering uses workspace-owned attachments. Removal also checks the raw
// canvas attachments, including an inconsistent owner, before it deletes them.
func (m factoryConfigurationAutomationMetadata) forFactory(factory *models.Factory) factoryConfigurationAutomationMetadata {
	if m.intake != nil && (m.intake.OrganizationID != factory.OrganizationID || m.intake.FactoryID != factory.ID) {
		m.intake = nil
	}
	if m.handler != nil && (m.handler.OrganizationID != factory.OrganizationID || m.handler.FactoryID != factory.ID) {
		m.handler = nil
	}
	return m
}

type factoryConfigurationAutomationTarget struct {
	metadata        factoryConfigurationAutomationMetadata
	canvas          *models.Canvas
	version         *models.CanvasVersion
	templateID      string
	placement       string
	id              string
	uses            string
	settings        map[string]any
	suppliedInputs  map[string]any
	defaults        *models.CanvasVersion
	defaultSettings map[string]any
	source          string
	stepDirectories []publishedStepDirectory
	sourceID        uuid.UUID
	binding         factoryConfigurationBinding
	exportedBinding *factoryConfigurationBinding
	legacyReviewFix bool
}

func requireFactoryConfigurationAccess(tx *gorm.DB, orgID uuid.UUID) error {
	enabled, err := models.OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureFactories)
	if err != nil {
		return err
	}
	if !enabled {
		return grpcerrors.FailedPrecondition(nil, "Factories is not enabled for this organization.")
	}
	return nil
}

func loadFactoryConfigurationTarget(tx *gorm.DB, orgID uuid.UUID, factoryRef, lineRef string) (*factoryConfigurationTarget, error) {
	if err := requireFactoryConfigurationAccess(tx, orgID); err != nil {
		return nil, err
	}
	factory, err := findFactory(tx, orgID, factoryRef)
	if err != nil {
		return nil, err
	}
	lines, err := factory.ListLines(tx)
	if err != nil {
		return nil, err
	}
	if factory.IsAwaitingFirstApply() {
		return loadFirstApplyConfigurationTarget(tx, factory, lines, lineRef)
	}
	lineID, err := resolveConfigurationLineID(factory, lines, lineRef)
	if err != nil {
		return nil, err
	}
	var line *models.FactoryLine
	for i := range lines {
		if lines[i].ID == lineID {
			line = &lines[i]
			break
		}
	}
	if line == nil {
		return nil, gorm.ErrRecordNotFound
	}
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return nil, err
	}
	return inspectFactoryConfigurationTarget(tx, factory, line, canvases, lines)
}

func prepareFactoryConfigurationExport(tx *gorm.DB, orgID uuid.UUID, factoryRef, lineRef string) (*factoryConfigurationTarget, error) {
	if err := requireFactoryConfigurationAccess(tx, orgID); err != nil {
		return nil, err
	}
	factory, err := findFactory(tx, orgID, factoryRef)
	if err != nil {
		return nil, err
	}
	if err := factory.LockForUpdate(tx); err != nil {
		return nil, err
	}
	// Export uses read committed so every read after waiting for this lock
	// includes mappings and attachments committed by the previous writer.
	lines, err := factory.ListLines(tx)
	if err != nil {
		return nil, err
	}
	lineID, err := resolveConfigurationLineID(factory, lines, lineRef)
	if err != nil {
		return nil, err
	}
	line, err := factory.FindLineForUpdate(tx, lineID)
	if err != nil {
		return nil, err
	}
	if err := line.AssignConfigurationIDs(tx); err != nil {
		return nil, err
	}
	if err := factory.AssignConfigurationAutomationIDs(tx); err != nil {
		return nil, err
	}
	return lockFactoryConfigurationTarget(tx, orgID, factoryRef, lineRef)
}

func lockFactoryConfigurationTarget(tx *gorm.DB, orgID uuid.UUID, factoryRef, lineRef string) (*factoryConfigurationTarget, error) {
	factory, err := findFactory(tx, orgID, factoryRef)
	if err != nil {
		return nil, err
	}
	// Lock the workspace before its line and canvases. The row lock also
	// keeps new workspace attachments from appearing during application.
	if err := factory.LockForUpdate(tx); err != nil {
		return nil, err
	}
	// Hold every admission lock before locking canvases or deleting queued work.
	lines, err := factory.ListLines(tx.Clauses(clause.Locking{Strength: "UPDATE"}))
	if err != nil {
		return nil, err
	}
	if factory.IsAwaitingFirstApply() {
		if _, err := factory.ListContextRepos(tx.Clauses(clause.Locking{Strength: "UPDATE"})); err != nil {
			return nil, err
		}
		return loadFirstApplyConfigurationTarget(tx, factory, lines, lineRef)
	}
	lineID, err := resolveConfigurationLineID(factory, lines, lineRef)
	if err != nil {
		return nil, err
	}
	line, err := factory.FindLineForUpdate(tx, lineID)
	if err != nil {
		return nil, err
	}
	canvases, err := factory.ListCanvases(tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Reorder: true}))
	if err != nil {
		return nil, err
	}
	if _, err := factory.ListContextRepos(tx.Clauses(clause.Locking{Strength: "UPDATE"})); err != nil {
		return nil, err
	}
	if err := requireFactoryConfigurationAccess(tx, orgID); err != nil {
		return nil, err
	}
	return inspectFactoryConfigurationTarget(tx, factory, line, canvases, lines)
}

func resolveConfigurationLineID(factory *models.Factory, lines []models.FactoryLine, ref string) (uuid.UUID, error) {
	if strings.TrimSpace(ref) != "" {
		return parseLineID(ref)
	}
	provisioned := factory.OnboardingConfigValue().ProvisionedLineID
	for _, line := range lines {
		if line.ID.String() == provisioned {
			return line.ID, nil
		}
	}
	if len(lines) != 1 {
		return uuid.Nil, unsupportedConfigurationTarget("Select a workspace with one line or a valid onboarding line. The destination is ambiguous.")
	}
	return lines[0].ID, nil
}

func inspectFactoryConfigurationTarget(tx *gorm.DB, factory *models.Factory, line *models.FactoryLine, canvases []models.Canvas, lines []models.FactoryLine) (*factoryConfigurationTarget, error) {
	if !factory.IsOnboardingComplete() {
		return nil, unsupportedConfigurationTarget("Select an onboarded workspace.")
	}
	stages := line.StagesValue()
	if len(stages) == 0 {
		var err error
		stages, err = line.ReconcileStages(tx, line.Steps)
		if err != nil {
			return nil, err
		}
	}
	if err := validateFactoryLineSystemStages(stages); err != nil {
		return nil, err
	}
	owners, err := models.ListFactoryConfigurationAutomations(tx, factory.OrganizationID, factory.ID)
	if err != nil {
		return nil, err
	}
	target := &factoryConfigurationTarget{factory: factory, line: line, ownership: owners}
	byKey := make(map[string]*factoryConfigurationStageTarget, len(stages))
	for _, stage := range stages {
		key := stage.Key
		if key == "phase-0" {
			key = "implementation"
		}
		if stage.ConfigurationID == "" {
			return nil, unsupportedConfigurationTarget("Export this workspace before planning or applying YAML to assign missing public IDs.")
		}
		entry := &factoryConfigurationStageTarget{stage: stage, key: key}
		target.stages = append(target.stages, entry)
		byKey[stage.Key] = entry
	}
	placements := map[uuid.UUID]string{}
	metadata := map[uuid.UUID]factoryConfigurationAutomationMetadata{}
	canvasIDs := make([]uuid.UUID, 0, len(canvases))
	for _, canvas := range canvases {
		canvasIDs = append(canvasIDs, canvas.ID)
	}
	intakes, err := models.FindFactoryIntakesByCanvasIDs(tx, canvasIDs)
	if err != nil {
		return nil, err
	}
	for _, intake := range intakes {
		metadata[intake.CanvasID] = factoryConfigurationAutomationMetadata{intake: &intake}
		if intake.OrganizationID == factory.OrganizationID && intake.FactoryID == factory.ID {
			placements[intake.CanvasID] = models.CanvasColumnKeyBacklog
		}
	}
	handlers, err := models.FindFactoryPRFeedbackHandlersByCanvasIDs(tx, canvasIDs)
	if err != nil {
		return nil, err
	}
	for _, handler := range handlers {
		entry := metadata[handler.CanvasID]
		entry.handler = &handler
		metadata[handler.CanvasID] = entry
		if handler.OrganizationID == factory.OrganizationID && handler.FactoryID == factory.ID {
			placements[handler.CanvasID] = models.CanvasColumnKeyVerify
		}
	}
	slices.SortFunc(canvases, func(a, b models.Canvas) int {
		if name := strings.Compare(a.Name, b.Name); name != 0 {
			return name
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	byCanvas := make(map[uuid.UUID]*models.Canvas, len(canvases))
	artifactIDs := make([]string, 0, len(canvases))
	for i := range canvases {
		byCanvas[canvases[i].ID] = &canvases[i]
		artifactIDs = append(artifactIDs, canvases[i].ID.String())
	}
	sources, err := models.FindAutomationSourcesByArtifacts(tx, factory.OrganizationID, artifactIDs)
	if err != nil {
		return nil, err
	}
	for i := range sources {
		source := &sources[i]
		canvasID, err := uuid.Parse(source.ArtifactID)
		if err != nil {
			return nil, err
		}
		entry := metadata[canvasID]
		entry.source = source
		metadata[canvasID] = entry
	}
	versions, err := models.FindLiveCanvasVersions(tx, canvases)
	if err != nil {
		return nil, err
	}
	reads, err := newFactoryAutomationReadInputs(tx, factory, canvases, versions, lines)
	if err != nil {
		return nil, err
	}
	reads.configurationMetadata = metadata
	target.reads = reads
	tx = withFactoryAutomationReadInputs(tx, reads)
	if err := loadFactoryConfigurationRepositories(tx, target); err != nil {
		return nil, err
	}
	phaseRunners := map[uuid.UUID]*factoryConfigurationAutomationTarget{}
	for _, stage := range target.stages {
		if stage.stage.Kind != models.FactoryLineStagePhase || stage.stage.StepIndex == nil {
			continue
		}
		index := stage.stage.StepIndex
		if *index < 0 || *index >= len(line.Steps) {
			return nil, unsupportedConfigurationTarget("A phase has an invalid runner binding.")
		}
		step := line.Steps[*index]
		canvas := byCanvas[step.AppID]
		if step.Type != models.FactoryLineStepTypeRunApp || canvas == nil {
			return nil, unsupportedConfigurationTarget("A phase must have a workspace automation runner.")
		}
		automation := phaseRunners[canvas.ID]
		if automation == nil {
			automation, err = inspectConfigurationAutomation(tx, factory, canvas, versions[canvas.ID], metadata[canvas.ID], "phase-"+strconv.Itoa(*index))
			if err != nil {
				return nil, err
			}
			phaseRunners[canvas.ID] = automation
			stage.automations = append(stage.automations, automation)
		}
		trigger := findIntakeNode(automation.version.Nodes, step.Entrypoint)
		if trigger == nil || trigger.Type != models.NodeTypeTrigger || trigger.ComponentName() != "onRun" {
			return nil, unsupportedConfigurationTarget(fmt.Sprintf("Automation %q must use its On Run trigger.", canvas.Name))
		}
		stage.runner = automation
	}
	for i := range canvases {
		canvas := &canvases[i]
		placement := placements[canvas.ID]
		if placement == "" && canvas.ColumnKey != nil {
			placement = *canvas.ColumnKey
		}
		if placement == "implement" {
			placement = "phase-0"
		}
		if placement == "" && canvas.LiveVersionID != nil {
			version := versions[canvas.ID]
			if version == nil {
				return nil, gorm.ErrRecordNotFound
			}
			entry := metadata[canvas.ID].forFactory(factory)
			template, builtIn := builtInAutomationTemplateID(version, entry.intake, entry.handler)
			if builtIn {
				switch template {
				case models.FactoryAppTemplateBacklogID, scheduledIntakeTemplateID, "issue-intake":
					placement = "backlog"
				case "pr-closure":
					placement = "done"
				case "risk-score", "visual-evidence", reviewRequestTemplateID, prFeedbackChecksTemplateID, prFeedbackDiscussionTemplateID:
					placement = "verify"
				}
			}
		}
		stage := byKey[placement]
		if stage == nil {
			continue
		}
		// A phase runner can also execute in an attached custom stage. Keep
		// both bindings, while listing the runner only once in its own phase.
		alreadyListed := false
		for _, existingStage := range target.stages {
			if slices.ContainsFunc(existingStage.automations, func(automation *factoryConfigurationAutomationTarget) bool { return automation.canvas.ID == canvas.ID }) {
				alreadyListed = true
				break
			}
		}
		if alreadyListed {
			continue
		}
		compilerPlacement := placement
		if placement == "phase-0" {
			compilerPlacement = "implement"
		}
		automation, err := inspectConfigurationAutomation(tx, factory, canvas, versions[canvas.ID], metadata[canvas.ID], compilerPlacement)
		if err != nil {
			return nil, err
		}
		stage.automations = append(stage.automations, automation)
	}
	customPaths := map[uuid.UUID]string{}
	usedPaths := map[string]bool{}
	ownersByCanvas := make(map[uuid.UUID]models.FactoryConfigurationAutomation, len(owners))
	for _, owner := range owners {
		ownersByCanvas[owner.CanvasID] = owner
	}
	for _, stage := range target.stages {
		for _, automation := range stage.automations {
			if automation.templateID == "" {
				reference, exists := customPaths[automation.canvas.ID]
				if !exists {
					base := "automations/" + models.Slugify(automation.canvas.Name)
					reference = base + ".yaml"
					for suffix := 2; usedPaths[reference]; suffix++ {
						reference = base + "-" + strconv.Itoa(suffix) + ".yaml"
					}
					customPaths[automation.canvas.ID] = reference
					usedPaths[reference] = true
				}
				automation.uses = reference
			}
		}
		for _, automation := range stage.automations {
			owner, mapped := ownersByCanvas[automation.canvas.ID]
			if !mapped {
				return nil, unsupportedConfigurationTarget("Export this workspace before planning or applying YAML to assign missing public IDs.")
			}

			// A legacy pin can apply to a workspace-scoped trigger. Provider
			// intakes and PR feedback repositories use the settings on their live trigger.
			if !workspaceconfig.AllowsResourceBinding(automation.uses) {
				if id, ok := owner.Binding["integration_id"].(string); ok && id != "" {
					automation.binding.IntegrationID = id
				}
				if automation.metadata.handler != nil {
					spec := models.LiveCanvasSpec{Nodes: automation.version.Nodes, Edges: automation.version.Edges}
					settings := prFeedbackSettingsFromGraph(resolvePRFeedbackGraph(spec), spec)
					automation.binding.ResourceID = settings.withRepositoryDefaults(factory, owner.Binding).Repository
				} else if repo, ok := owner.Binding["resource_id"].(string); ok && repo != "" {
					automation.binding.ResourceID = repo
				}
			}
			automation.id = owner.ManifestID
			automation.suppliedInputs = storedAutomationInputs(owner)
		}
	}
	for _, stage := range target.stages {
		if stage.runner != nil {
			stage.run = stage.runner.id
		}
	}
	if err := setFactoryConfigurationReviewReferences(target, false); err != nil {
		return nil, err
	}
	return target, nil
}

func inspectConfigurationAutomation(tx *gorm.DB, factory *models.Factory, canvas *models.Canvas, version *models.CanvasVersion, metadata factoryConfigurationAutomationMetadata, placement string) (*factoryConfigurationAutomationTarget, error) {
	if canvas.LiveVersionID == nil {
		return nil, unsupportedConfigurationTarget(fmt.Sprintf("Automation %q must be published before export.", canvas.Name))
	}
	if version == nil {
		return nil, gorm.ErrRecordNotFound
	}
	automation := &factoryConfigurationAutomationTarget{canvas: canvas, version: version, placement: placement, metadata: metadata}
	metadata = metadata.forFactory(factory)
	template, builtIn := builtInAutomationTemplateID(version, metadata.intake, metadata.handler)
	var err error
	if builtIn {
		alias, ok := factoryConfigurationBuiltInAlias(template)
		if !ok {
			return nil, unsupportedConfigurationTarget(fmt.Sprintf("Automation %q uses an unsupported built-in template %q.", canvas.Name, template))
		}
		automation.templateID, automation.uses = template, alias
		if template == prFeedbackDiscussionTemplateID {
			if cleaned := withoutLegacyReviewFix(version); cleaned != version {
				automation.legacyReviewFix = true
				automation.version, version = cleaned, cleaned
			}
		}
		automation.binding = configurationBuiltInDefaultBinding(factory, template)
		selected := factoryConfigurationBindingFromGraph(version, template)
		if selected.IntegrationID != "" {
			automation.binding.IntegrationID = selected.IntegrationID
		}
		if selected.ResourceID != "" {
			automation.binding.ResourceID = selected.ResourceID
		}
		if selected.TeamID != "" {
			automation.binding.TeamID = selected.TeamID
		}
		if workspaceconfig.AllowsResourceBinding(alias) && (selected.ResourceID != "" || selected.TeamID != "") {
			automation.exportedBinding = &factoryConfigurationBinding{ResourceID: selected.ResourceID, TeamID: selected.TeamID}
		}
		automation.defaults, err = buildFreshFactoryConfigurationBuiltInDefaults(tx, factory, automation)
		if err != nil {
			return nil, err
		}

		automation.defaultSettings, err = exportFactoryConfigurationBuiltIn(automation.defaults, template)
		if err != nil {
			return nil, err
		}
		automation.settings, err = exportFactoryConfigurationBuiltIn(version, template)
		if err == nil {
			supplementFactoryConfigurationRecordSettings(automation, metadata)
		}
	} else {
		automation.stepDirectories = publishedCustomStepDirectories(version.Nodes)
		automation.source, err = renderFactoryConfigurationCustom(tx, factory, canvas, version, placement, metadata.source)
	}
	if err != nil {
		message := err.Error()
		if !builtIn {
			_, safeMessage, ok := grpcerrors.HandlerStatus(err)
			if !ok {
				return nil, err
			}
			message = safeMessage
		}
		return nil, unsupportedConfigurationTarget(fmt.Sprintf("Cannot export automation %q: %s", canvas.Name, message))
	}
	if !builtIn && metadata.source != nil && metadata.source.FactoryID == factory.ID {
		automation.sourceID = metadata.source.ID
	}

	return automation, nil
}

// Inspect only the supported settings. Keep the live revision ID and record
// separately that sync must republish this graph.
func withoutLegacyReviewFix(version *models.CanvasVersion) *models.CanvasVersion {
	trigger := findIntakeNode(version.Nodes, LegacyReviewFixTriggerID)
	if trigger == nil || trigger.ComponentName() != "onBroadcast" {
		return version
	}
	isLegacy := func(id string) bool {
		switch id {
		case LegacyReviewFixTriggerID, "claim-code-review", "fix-code-review", "prepare-code-review-fix", "publish-code-review-fix":
			return true
		}
		return false
	}
	cleaned := *version
	cleaned.Nodes = slices.DeleteFunc(slices.Clone(version.Nodes), func(node models.Node) bool {
		return isLegacy(node.ID)
	})
	cleaned.Edges = slices.DeleteFunc(slices.Clone(version.Edges), func(edge models.Edge) bool {
		return isLegacy(edge.SourceID) || isLegacy(edge.TargetID)
	})
	return &cleaned
}

func unsupportedConfigurationTarget(message string) error {
	return grpcerrors.FailedPrecondition(nil, message)
}

func factoryConfigurationToken(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) (string, error) {
	type placement struct {
		Canvas  uuid.UUID
		Stage   *string
		Display string
	}
	placements := make([]placement, 0, len(target.reads.canvases))
	for _, canvas := range target.reads.canvases {
		placements = append(placements, placement{canvas.ID, canvas.ColumnKey, canvas.DisplayColumnKey})
	}
	slices.SortFunc(placements, func(a, b placement) int { return strings.Compare(a.Canvas.String(), b.Canvas.String()) })
	type revision struct {
		Canvas    uuid.UUID
		Version   uuid.UUID
		Placement string
		Defaults  map[string]any
	}
	revisions := []revision{}
	for _, stage := range target.stages {
		for _, automation := range stage.automations {
			revisions = append(revisions, revision{automation.canvas.ID, automation.version.ID, automation.placement, automation.defaultSettings})
		}
	}
	dependencies := []any{}
	for _, stage := range manifest.Stages {
		for _, automation := range stage.Automations {
			if len(automation.integrationBindings) > 0 {
				dependencies = append(dependencies, automation.integrationBindings)
			}
			if automation.prepared != nil {
				console := ""
				if template, exists := lookupFactoryAppTemplate(automation.prepared.TemplateID, factoryVCSProviderOrDefault(target.factory)); exists {
					var err error
					console, err = materializeFactoryConsole(template, factoryCanvasIDPlaceholder, automation.Name)
					if err != nil {
						return "", err
					}
				}
				dependencies = append(dependencies, struct {
					State   any
					Nodes   []models.Node
					Edges   []models.Edge
					Console string
				}{automation.prepared.State, configurationTokenNodes(automation.prepared.Nodes), automation.prepared.Edges, console})
			}
		}
	}
	state := struct {
		Repositories *factoryConfigurationRepositories
		Organization uuid.UUID
		Factory      uuid.UUID
		Line         uuid.UUID
		Steps        []models.FactoryLineStep
		Stages       []models.FactoryLineStage
		Placements   []placement
		Live         factoryConfigurationManifest
		Revisions    []revision
		Mappings     []models.FactoryConfigurationAutomation
		Desired      *factoryConfigurationManifest
		Dependencies []any
		CustomAgents []configurationCustomAgentState
	}{target.repositories, target.factory.OrganizationID, target.factory.ID, target.line.ID, target.line.Steps, target.line.Stages, placements, exportFactoryConfigurationManifest(target), revisions, target.ownership, manifest, dependencies, target.newCustomAgents}
	encoded, err := json.Marshal(state)
	if err != nil {
		return "", fmt.Errorf("encode configuration base state: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}
