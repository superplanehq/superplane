package factories

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"

	"github.com/google/uuid"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func (manifest *factoryConfigurationManifest) automationPath(reference string) string {
	return path.Join(path.Dir(manifest.ManifestPath), reference)
}

func configurationStagesByKey(target *factoryConfigurationTarget) map[string]*factoryConfigurationStageTarget {
	stages := make(map[string]*factoryConfigurationStageTarget, len(target.stages))
	for _, stage := range target.stages {
		stages[stage.key] = stage
	}
	return stages
}

func resolveFactoryConfigurationIdentities(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) {
	automations := map[string]*factoryConfigurationAutomationTarget{}
	for _, stage := range target.stages {
		for _, automation := range stage.automations {
			automations[automation.id] = automation
		}
	}
	target.removed = map[uuid.UUID]bool{}
	desiredIDs := map[string]bool{}
	for _, stage := range manifest.Stages {
		for _, desired := range stage.Automations {
			desiredIDs[desired.ID] = true
		}
	}
	for _, stage := range target.stages {
		for _, current := range stage.automations {
			if !desiredIDs[current.id] {
				target.removed[current.canvas.ID] = true
			}
		}
	}
	for i := range manifest.Stages {
		stage := &manifest.Stages[i]
		stage.retained = map[uuid.UUID]bool{}
		live := stage.resolved
		for j := range stage.Automations {
			desired := &stage.Automations[j]
			desired.current = automations[desired.ID]
			desired.placement = configurationStagePlacement(live)
			if desired.current != nil {
				stage.retained[desired.current.canvas.ID] = true
				if live.runner == desired.current || slices.Contains(live.automations, desired.current) {
					desired.placement = desired.current.placement
				}
			}
		}
	}
}

func factoryConfigurationStagesChanged(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) bool {
	if len(manifest.Stages) != len(target.stages) {
		return true
	}
	for i, stage := range manifest.Stages {
		current := target.stages[i].stage
		desired := stage.resolved.stage
		if desired.ID != current.ID || desired.Name != current.Name || desired.AutoAdvanceEnabled() != current.AutoAdvanceEnabled() || desired.AgentDisplayKey != current.AgentDisplayKey {
			return true
		}
	}
	return false
}

func factoryConfigurationAutomationChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation, manifest *factoryConfigurationManifest) bool {
	return current.canvas.Name != desired.Name || factoryConfigurationAutomationContentChanged(current, desired, manifest)
}

func factoryConfigurationAutomationContentChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation, manifest *factoryConfigurationManifest) bool {
	if current.placement != desired.placement {
		return true
	}
	if current.templateID != "" {
		return factoryConfigurationBuiltInChanged(current, desired)
	}
	changed, err := factoryConfigurationCustomChanged(current, manifest.Definitions[manifest.automationPath(desired.Uses)])
	return err != nil || changed || automationIntegrationBindingsChanged(current, desired.integrationBindings) || factoryConfigurationSuppliedInputsChanged(current, desired.With)
}

func factoryConfigurationBuiltInChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation) bool {
	return !equalCanvasJSON(current.settings, desired.With) ||
		factoryConfigurationBindingChanged(current, desired) ||
		factoryConfigurationReviewSourceChanged(current, desired) ||
		factoryConfigurationFeedbackCheckAvailabilityChanged(current, desired) ||
		factoryConfigurationReviewFixVersionChanged(current, desired)
}

func factoryConfigurationReviewFixVersionChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation) bool {
	return current.templateID == prFeedbackDiscussionTemplateID && desired.prepared != nil &&
		prFeedbackFixVersion(current.version.Nodes) != prFeedbackFixVersion(desired.prepared.Nodes)
}

func factoryConfigurationFeedbackCheckAvailabilityChanged(current *factoryConfigurationAutomationTarget, desired factoryConfigurationAutomation) bool {
	return current.templateID == prFeedbackDiscussionTemplateID && desired.prepared != nil &&
		prFeedbackCheckSkipReason(current.version.Nodes) != prFeedbackCheckSkipReason(desired.prepared.Nodes)
}

func factoryConfigurationSuppliedInputsChanged(current *factoryConfigurationAutomationTarget, supplied map[string]any) bool {
	return !maps.EqualFunc(current.suppliedInputs, supplied, equalCanvasJSON)
}

func compareFactoryConfiguration(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) []*pb.FactoryConfigurationChange {
	var changes []*pb.FactoryConfigurationChange
	if manifest.Name != target.factory.Name {
		changes = append(changes, configurationChange("workspace", "name", target.factory.Name, manifest.Name))
	}
	if factoryAssistantChanged(target.factory, manifest.Assistant) {
		changes = append(changes, configurationChange("assistant", "assistant", loadFactoryAssistant(target.factory), normalizedAssistantBlock(manifest.Assistant)))
	}
	byKey := configurationStagesByKey(target)
	previousOrder, requestedOrder := []string{}, []string{}
	for _, stage := range target.stages {
		previousOrder = append(previousOrder, stage.stage.ConfigurationID)
	}
	for _, stage := range manifest.Stages {
		requestedOrder = append(requestedOrder, stage.ID)
	}
	if !slices.Equal(previousOrder, requestedOrder) {
		changes = append(changes, configurationChange("stages", "stages", previousOrder, requestedOrder))
	}
	seen := map[string]bool{}
	explicitDisplay := map[uuid.UUID]bool{}
	for i, stage := range manifest.Stages {
		live := byKey[stage.Key]
		stagePath := fmt.Sprintf("stages[%d]", i)
		if live == nil {
			changes = append(changes, configurationChange("stages."+stage.ID, stagePath, nil, stage))
		} else if stage.Name != live.stage.Name {
			changes = append(changes, configurationChange("stages."+stage.ID, stagePath+".name", live.stage.Name, stage.Name))
		}
		if live != nil && stage.resolved.stage.AutoAdvanceEnabled() != live.stage.AutoAdvanceEnabled() {
			changes = append(changes, configurationChange("stages."+stage.ID, stagePath+".auto_advance", live.stage.AutoAdvanceEnabled(), stage.resolved.stage.AutoAdvanceEnabled()))
		}
		if live != nil && stage.resolved.stage.AgentDisplayKey != live.stage.AgentDisplayKey {
			changes = append(changes, configurationChange("stages."+stage.ID, stagePath+".agent_display_stage", live.stage.AgentDisplayKey, stage.resolved.stage.AgentDisplayKey))
		}
		for j, automation := range stage.Automations {
			current := automation.current
			resource := "stages." + stage.ID + ".automations." + automation.ID
			if current == nil {
				changes = append(changes, configurationChange(resource, fmt.Sprintf("%s.automations[%d]", stagePath, j), nil, automation))
				continue
			}
			if automation.displayKey != nil {
				explicitDisplay[current.canvas.ID] = true
				if current.canvas.DisplayColumnKey != *automation.displayKey {
					changes = append(changes, configurationChange("automations."+current.id, "display_stage", current.canvas.DisplayColumnKey, *automation.displayKey))
				}
			}
			if seen[current.canvas.ID.String()] || !factoryConfigurationAutomationChanged(current, automation, manifest) {
				continue
			}
			seen[current.canvas.ID.String()] = true
			if current.placement != automation.placement {
				changes = append(changes, configurationChange(resource, fmt.Sprintf("%s.automations[%d].stage", stagePath, j), current.placement, automation.placement))
			}
			if current.canvas.Name != automation.Name {
				changes = append(changes, configurationChange(resource, fmt.Sprintf("%s.automations[%d].name", stagePath, j), current.canvas.Name, automation.Name))
			}
			if !factoryConfigurationAutomationContentChanged(current, automation, manifest) {
				continue
			}
			if current.templateID != "" {
				if factoryConfigurationBindingChanged(current, automation) {
					changes = append(changes, configurationChange(resource, fmt.Sprintf("%s.automations[%d].binding", stagePath, j), current.exportedBinding, automation.Binding))
				}
				if factoryConfigurationReviewSourceChanged(current, automation) {
					previous := findIntakeNode(current.version.Nodes, reviewRequestTriggerNodeID)
					requested := findIntakeNode(automation.prepared.Nodes, reviewRequestTriggerNodeID)
					changes = append(changes, configurationChange(resource, fmt.Sprintf("%s.automations[%d].with.template.merge_confidence", stagePath, j), previous.Configuration["app"], requested.Configuration["app"]))
				}
				if factoryConfigurationReviewFixVersionChanged(current, automation) && equalCanvasJSON(current.settings["pr_feedback"], automation.With["pr_feedback"]) {
					changes = append(changes, configurationChange(resource, fmt.Sprintf("%s.automations[%d].review_fix_version", stagePath, j), prFeedbackFixVersion(current.version.Nodes), prFeedbackFixVersion(automation.prepared.Nodes)))
				}
				if factoryConfigurationFeedbackCheckAvailabilityChanged(current, automation) && equalCanvasJSON(current.settings["pr_feedback"], automation.With["pr_feedback"]) {
					changes = append(changes, configurationChange(resource, fmt.Sprintf("stages[%d].automations[%d].feedback_check_available", i, j), prFeedbackCheckSkipReason(current.version.Nodes) == "", prFeedbackCheckSkipReason(automation.prepared.Nodes) == ""))
				}
				changes = append(changes, configurationSettingChanges(resource, fmt.Sprintf("%s.automations[%d].with", stagePath, j), current.settings, automation.With)...)
				continue
			}
			filePath := manifest.automationPath(automation.Uses)
			if automationIntegrationBindingsChanged(current, automation.integrationBindings) {
				changes = append(changes, configurationChange(resource, filePath+":integrations", publishedAutomationIntegrationBindings(current), automation.integrationBindings))
			}
			changes = append(changes, configurationSettingChanges(resource, fmt.Sprintf("%s.automations[%d].with", stagePath, j), current.suppliedInputs, automation.With)...)
			for _, override := range current.stepDirectories {
				field := fmt.Sprintf("%s:steps[%d].working_directory", filePath, override.step)
				changes = append(changes, configurationChange(resource, field, override.directory, nil))
			}
			if current.source != manifest.Sources[filePath] {
				changes = append(changes, configurationChange(resource, filePath, current.source, manifest.Sources[filePath]))
			}
		}
	}
	retainedStages := factoryConfigurationStagesByKey(manifest)
	removedKeys := map[string]bool{}
	for _, stage := range target.stages {
		stagePath := "stages"
		if retainedStages[stage.key] == nil {
			removedKeys[stage.stage.Key] = true
			previous := factoryConfigurationStage{ID: stage.stage.ConfigurationID, Name: stage.stage.Name, AutoAdvance: stage.stage.AutoAdvance}
			changes = append(changes, configurationChange("stages."+stage.stage.ConfigurationID, stagePath, previous, nil))
		}
		for i, desired := range manifest.Stages {
			if desired.Key == stage.key {
				stagePath = fmt.Sprintf("stages[%d]", i)
				break
			}
		}
		for _, current := range stage.automations {
			identity := current.canvas.ID.String()
			if !target.removed[current.canvas.ID] || seen[identity] {
				continue
			}
			seen[identity] = true
			previous := factoryConfigurationAutomation{ID: current.id, Name: current.canvas.Name, Uses: current.uses, With: current.settings}
			resource := "stages." + stage.stage.ConfigurationID + ".automations." + current.id
			changes = append(changes, configurationChange(resource, stagePath+".automations", previous, nil))
		}
	}
	publicIDs := make(map[uuid.UUID]string, len(target.ownership))
	for _, owner := range target.ownership {
		publicIDs[owner.CanvasID] = owner.ManifestID
	}
	for _, canvas := range target.reads.canvases {
		if removedKeys[canvas.DisplayColumnKey] && !target.removed[canvas.ID] && !explicitDisplay[canvas.ID] {
			changes = append(changes, configurationChange("automations."+publicIDs[canvas.ID], "display_stage", canvas.DisplayColumnKey, ""))
		}
	}
	return changes
}

func configurationSettingChanges(resource, field string, previous, requested map[string]any) []*pb.FactoryConfigurationChange {
	keys := make([]string, 0, len(previous)+len(requested))
	for key := range previous {
		keys = append(keys, key)
	}
	for key := range requested {
		if _, present := previous[key]; !present {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var changes []*pb.FactoryConfigurationChange
	for _, key := range keys {
		before, after := previous[key], requested[key]
		if equalCanvasJSON(before, after) {
			continue
		}
		beforeFields, beforeMap := before.(map[string]any)
		afterFields, afterMap := after.(map[string]any)
		if afterMap && (beforeMap || before == nil) {
			changes = append(changes, configurationSettingChanges(resource, field+"."+key, beforeFields, afterFields)...)
			continue
		}
		changes = append(changes, configurationChange(resource, field+"."+key, before, after))
	}
	return changes
}

func configurationChange(resource, field string, previous, requested any) *pb.FactoryConfigurationChange {
	return &pb.FactoryConfigurationChange{Resource: resource, FieldPath: field, PreviousValue: configurationChangeValue(previous), RequestedValue: configurationChangeValue(requested)}
}

func configurationChangeValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
