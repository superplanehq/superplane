package factories

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

var legacyLineEffortLevels = []string{runner.ThinkingLevelLow, runner.ThinkingLevelMedium, runner.ThinkingLevelHigh}

type lineClaudeSubscriptionRunner struct {
	canvas    *models.Canvas
	versionID uuid.UUID
	node      models.Node
}

type lineThinkingRunners struct {
	hasNonCodexRunner              bool
	hasNonClaudeSubscriptionRunner bool
	claudeSubscriptions            []lineClaudeSubscriptionRunner
}

func loadLineThinkingRunners(tx *gorm.DB, steps []models.FactoryLineStep) (lineThinkingRunners, error) {
	var runners lineThinkingRunners
	type entrypoint struct {
		appID  uuid.UUID
		nodeID string
	}
	seen := make(map[entrypoint]bool)
	for _, step := range steps {
		entry := entrypoint{step.AppID, step.Entrypoint}
		if step.AppID == uuid.Nil || seen[entry] {
			continue
		}
		seen[entry] = true
		canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(tx, step.AppID)
		if err != nil {
			return lineThinkingRunners{}, err
		}
		version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
		if err != nil {
			return lineThinkingRunners{}, err
		}
		spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
		for _, node := range spec.NodesFromEntrypoint(step.Entrypoint) {
			component := node.ComponentName()
			if !models.IsAgentRunnerComponent(component) || models.IsScriptOnlyRunner(component, node.Configuration) {
				continue
			}
			credentials, _ := node.Configuration["credentials"].(map[string]any)
			claudeSubscription := component == runnerClaudeCode && credentials["source"] == models.UsageFundingSourceSubscription
			if claudeSubscription && models.ClaudeRunsOnlyScriptSteps(node.Configuration) {
				continue
			}
			runners.hasNonCodexRunner = runners.hasNonCodexRunner || component != runnerCodex
			if !claudeSubscription {
				runners.hasNonClaudeSubscriptionRunner = true
				continue
			}
			runners.claudeSubscriptions = append(runners.claudeSubscriptions, lineClaudeSubscriptionRunner{canvas, version.ID, node})
		}
	}
	return runners, nil
}

func (r lineThinkingRunners) onlyClaudeSubscriptions() bool {
	return len(r.claudeSubscriptions) > 0 && !r.hasNonClaudeSubscriptionRunner
}

func claudeModelEffortLevels(model *models.ClaudeModel) []string {
	if model == nil || model.SupportedEffortLevels == nil {
		return nil
	}
	if len(*model.SupportedEffortLevels) == 0 {
		return []string{}
	}
	return *model.SupportedEffortLevels
}

func (r lineThinkingRunners) inheritedClaudeEffortLevels(tx *gorm.DB, catalog models.ClaudeSubscriptionModelCatalog, ownerID uuid.UUID) ([]string, error) {
	var intersection []string
	reported := false
	for i, agent := range r.claudeSubscriptions {
		levels, err := agent.effortLevels(tx, catalog, ownerID)
		if err != nil {
			return nil, err
		}
		if levels == nil {
			levels = legacyLineEffortLevels
		} else {
			reported = true
		}
		if i == 0 {
			intersection = slices.Clone(levels)
			continue
		}
		intersection = slices.DeleteFunc(intersection, func(level string) bool {
			return !slices.Contains(levels, level)
		})
	}
	if !reported {
		return nil, nil
	}
	return intersection, nil
}

func (r lineClaudeSubscriptionRunner) effortLevels(tx *gorm.DB, catalog models.ClaudeSubscriptionModelCatalog, ownerID uuid.UUID) ([]string, error) {
	requested, err := automations.RequestedWorkflowModel(tx, r.canvas, r.versionID, r.node.ComponentName(), r.node.Configuration)
	if err != nil {
		return nil, err
	}
	if requested == "" {
		return claudeModelEffortLevels(catalog.DefaultModel()), nil
	}
	if model := catalog.Models[requested]; model != nil {
		return claudeModelEffortLevels(model), nil
	}
	if strings.Contains(requested, "{{") {
		return nil, nil
	}
	route, err := models.ResolveAutomationModel(tx, r.canvas.OrganizationID, r.canvas.FactoryID, ownerID, r.node.ComponentName(), r.node.Configuration, requested)
	if errors.Is(err, models.ErrAutomationModelUnavailable) || errors.Is(err, models.ErrAutomationModelAmbiguous) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return claudeModelEffortLevels(catalog.Models[route.Model]), nil
}

func validateLineThinkingLevel(tx *gorm.DB, factory *models.Factory, order *models.FactoryWorkOrder, steps []models.FactoryLineStep, model, level string) error {
	if level == "" || level == runner.DispatchThinkingDefault {
		return nil
	}
	if factory.SubscriptionProvider() == models.SubscriptionProviderCursor {
		return invalidArgument("Grok Build uses the default thinking level. Select Default.")
	}
	claudeWorkspace := factory.SubscriptionProvider() == models.SubscriptionProviderClaude
	if !claudeWorkspace && slices.Contains(legacyLineEffortLevels, level) {
		return nil
	}
	runners, err := loadLineThinkingRunners(tx, steps)
	if err != nil {
		return err
	}
	if claudeWorkspace && runners.onlyClaudeSubscriptions() {
		return validateClaudeLineThinking(tx, factory, subscriptionOrderOwnerID(tx, order), runners, model, level)
	}
	switch level {
	case runner.ThinkingLevelMinimal, runner.ThinkingLevelXHigh:
		if runners.hasNonCodexRunner {
			return invalidArgument("This line does not support the selected thinking level.")
		}
	case runner.ThinkingLevelMax:
		return invalidArgument("Max thinking requires a line with only Claude subscription runners.")
	}
	return nil
}

func validateClaudeLineThinking(tx *gorm.DB, factory *models.Factory, ownerID uuid.UUID, runners lineThinkingRunners, model, level string) error {
	catalog, err := models.LoadClaudeSubscriptionModelCatalog(tx, factory.OrganizationID, factory.ID, ownerID)
	if err != nil {
		return err
	}
	levels := claudeModelEffortLevels(catalog.Models[model])
	if model == "" {
		levels, err = runners.inheritedClaudeEffortLevels(tx, catalog, ownerID)
		if err != nil {
			return err
		}
	}
	if levels == nil {
		levels = legacyLineEffortLevels
	}
	if !slices.Contains(levels, level) {
		return invalidArgument(fmt.Sprintf("The task owner's Claude models do not support %q thinking for this line.", level))
	}
	return nil
}
