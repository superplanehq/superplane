package workspaces

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/openapi_client"
	"gopkg.in/yaml.v3"
)

type planAction string

const (
	planAdd    planAction = "+"
	planChange planAction = "~"
	planRemove planAction = "-"
)

type planField struct {
	path          []string
	before, after string
	setting       bool
}

type planResource struct {
	name, source string
	action       planAction
	snapshot     map[string]json.RawMessage
	fields       []planField
}

type planStage struct {
	planResource
	id          string
	automations []*planResource
}

type configurationPreview struct {
	workspace planResource
	stages    []*planStage
	other     []*planResource
}

type planManifest struct {
	Stages []struct {
		ID, Name    string
		Automations []struct{ ID, Name, Uses string }
	}
}

func newConfigurationPreview(manifestContent string, changes []openapi_client.FactoriesFactoryConfigurationChange) configurationPreview {
	var manifest planManifest
	// The API validates the same manifest. These labels only provide context for its changes.
	_ = yaml.Unmarshal([]byte(manifestContent), &manifest)

	var preview configurationPreview
	stages := map[string]*planStage{}
	stageFor := func(id string) *planStage {
		if stages[id] == nil {
			stage := &planStage{planResource: planResource{name: id}, id: id}
			stages[id] = stage
			preview.stages = append(preview.stages, stage)
		}
		return stages[id]
	}
	automations := map[string]*planResource{}
	automationStages := map[string]string{}
	automationFor := func(stage *planStage, id string) *planResource {
		if automations[id] == nil {
			automations[id] = &planResource{name: id}
		}
		if automations[id].action == "" {
			stage.automations = append(stage.automations, automations[id])
		}
		return automations[id]
	}

	// Use manifest labels for changes that contain only a field value.
	for _, desired := range manifest.Stages {
		stage := stageFor(desired.ID)
		stage.name = desired.Name
		for _, automation := range desired.Automations {
			name := automation.Name
			if name == "" {
				name = automation.ID
			}
			automations[automation.ID] = &planResource{name: name, source: automation.Uses}
			automationStages[automation.ID] = desired.ID
		}
	}

	var previousOrder, requestedOrder []string
	other := map[string]*planResource{}
	explicitAutomations := configurationAutomationChanges(changes)
	for _, change := range changes {
		resource, field := change.GetResource(), change.GetFieldPath()
		before, after := change.GetPreviousValue(), change.GetRequestedValue()
		switch {
		case resource == "workspace":
			preview.workspace.addField("Workspace "+field, before, after, false)
		case resource == "stages" && field == "stages" && decodeStageOrder(before, after, &previousOrder, &requestedOrder):
			preview.addStageOrder(previousOrder, requestedOrder)
		case strings.HasPrefix(resource, "stages."):
			stageID, automationID, isAutomation := strings.Cut(strings.TrimPrefix(resource, "stages."), ".automations.")
			stage := stageFor(stageID)
			if isAutomation {
				addAutomationChange(automationFor(stage, automationID), field, before, after)
				continue
			}
			suffix, indexed := planIndexedField(field, "stages[")
			if snapshot, action := decodePlanSnapshot(before, after); action != "" && (field == "stages" || indexed && suffix == "") {
				stage.setSnapshot(snapshot, action)
				var children []map[string]json.RawMessage
				_ = json.Unmarshal(snapshot["automations"], &children)
				for _, child := range children {
					// A new stage can contain a moved automation. Its own change
					// determines the action even when it appears in the stage snapshot.
					if id := planSnapshotString(child, "id"); id != "" && !explicitAutomations[id] {
						automationFor(stage, id).setSnapshot(child, action)
					}
				}
				continue
			}
			stage.addField(strings.TrimPrefix(suffix, "."), before, after, false)
			if indexed && suffix == ".name" && after != "" {
				stage.name = after
			}
		default:
			if id, ok := strings.CutPrefix(resource, "automations."); ok && automations[id] != nil {
				automation := automations[id]
				if automation.action == "" {
					automation = automationFor(stageFor(automationStages[id]), id)
				}
				automation.addField(field, before, after, false)
				continue
			}
			if other[resource] == nil {
				other[resource] = &planResource{name: resource}
				preview.other = append(preview.other, other[resource])
			}
			other[resource].addField(field, before, after, false)
		}
	}
	if len(requestedOrder) != 0 {
		positions := map[string]int{}
		for _, id := range slices.Concat(requestedOrder, previousOrder) {
			if positions[id] == 0 {
				positions[id] = len(positions) + 1
			}
		}
		position := func(stage *planStage) int {
			if index, ok := positions[stage.id]; ok {
				return index
			}
			return len(positions) + 1
		}
		slices.SortStableFunc(preview.stages, func(a, b *planStage) int { return position(a) - position(b) })
	}
	return preview
}

func configurationAutomationChanges(changes []openapi_client.FactoriesFactoryConfigurationChange) map[string]bool {
	automations := map[string]bool{}
	for _, change := range changes {
		resource := change.GetResource()
		if stage, ok := strings.CutPrefix(resource, "stages."); ok {
			if _, id, ok := strings.Cut(stage, ".automations."); ok {
				automations[id] = true
			}
		} else if id, ok := strings.CutPrefix(resource, "automations."); ok {
			automations[id] = true
		}
	}
	return automations
}

func decodeStageOrder(before, after string, previous, requested *[]string) bool {
	var oldOrder, newOrder []string
	if json.Unmarshal([]byte(before), &oldOrder) != nil || oldOrder == nil ||
		json.Unmarshal([]byte(after), &newOrder) != nil || newOrder == nil {
		return false
	}
	*previous, *requested = oldOrder, newOrder
	return true
}

func (p *configurationPreview) addStageOrder(before, after []string) {
	if len(before) == 0 || len(after) == 0 {
		return
	}
	retainedBefore := retainedStages(before, after)
	// Stage additions and removals already appear in the totals. Count the order
	// as a workspace change only if stages that remain change relative order.
	if !slices.Equal(retainedBefore, retainedStages(after, before)) {
		p.workspace.action = planChange
	}
	if !slices.Equal(retainedBefore, after) {
		p.workspace.fields = append(p.workspace.fields, planField{
			path: []string{"Stage order"}, before: strings.Join(before, ", "), after: strings.Join(after, ", "),
		})
	}
}

func retainedStages(order, other []string) []string {
	var retained []string
	for _, id := range order {
		if slices.Contains(other, id) {
			retained = append(retained, id)
		}
	}
	return retained
}

func planIndexedField(field, prefix string) (string, bool) {
	if path, ok := strings.CutPrefix(field, prefix); ok {
		if index, suffix, ok := strings.Cut(path, "]"); ok {
			if _, err := strconv.ParseUint(index, 10, 64); err == nil && (suffix == "" || strings.HasPrefix(suffix, ".")) {
				return suffix, true
			}
		}
	}
	return field, false
}

func addAutomationChange(resource *planResource, field, before, after string) {
	stageField, indexedStage := planIndexedField(field, "stages[")
	suffix, indexedAutomation := planIndexedField(stageField, ".automations[")
	if !indexedStage {
		suffix = field
	}
	switch suffix {
	case "", ".automations", "stages.automations":
		if snapshot, action := decodePlanSnapshot(before, after); action != "" {
			resource.setSnapshot(snapshot, action)
			return
		}
	case ".name":
		if after != "" {
			resource.name = after
		}
	}

	if indexedStage && indexedAutomation {
		if setting, ok := strings.CutPrefix(suffix, ".with."); ok {
			resource.addField(setting, before, after, true)
			return
		}
		suffix = strings.TrimPrefix(suffix, ".")
	}
	// A custom automation file has its own path instead of a manifest field path.
	if suffix == "" {
		suffix = field
	}
	resource.addField(suffix, before, after, false)
}

func decodePlanSnapshot(before, after string) (map[string]json.RawMessage, planAction) {
	var snapshot map[string]json.RawMessage
	switch {
	case before == "null" && json.Unmarshal([]byte(after), &snapshot) == nil && snapshot != nil:
		return snapshot, planAdd
	case after == "null" && json.Unmarshal([]byte(before), &snapshot) == nil && snapshot != nil:
		return snapshot, planRemove
	default:
		return nil, ""
	}
}

func planSnapshotString(snapshot map[string]json.RawMessage, field string) string {
	var value string
	_ = json.Unmarshal(snapshot[field], &value)
	return value
}

func (r *planResource) setSnapshot(snapshot map[string]json.RawMessage, action planAction) {
	if r.snapshot == nil {
		r.snapshot = maps.Clone(snapshot)
	} else {
		maps.Copy(r.snapshot, snapshot)
	}
	r.action = action
	if name := planSnapshotString(snapshot, "name"); name != "" {
		r.name = name
	}
	if source := planSnapshotString(snapshot, "uses"); source != "" {
		r.source = source
	}
}

func (r *planResource) addField(label, before, after string, setting bool) {
	if r.action == "" {
		r.action = planChange
	}
	path := []string{label}
	if setting {
		path = strings.Split(label, ".")
	}
	r.fields = append(r.fields, planField{path: path, before: before, after: after, setting: setting})
}
