package factories

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gopkg.in/yaml.v3"
)

type configurationCardMoves struct {
	execution, display, runnerDisplay map[string]string
}

func configurationMoves(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest, config *pb.FactoryLine_StageConfiguration, stages []models.FactoryLineStage) (configurationCardMoves, error) {
	moves := configurationCardMoves{map[string]string{}, map[string]string{}, map[string]string{}}
	destinations := map[string]models.FactoryLineStage{}
	for i, stage := range stages {
		key := config.Stages[i].Key
		if key == "" || destinations[key].ConfigurationID != "" {
			return moves, invalidArgument("Use a unique key for each stage.")
		}
		destinations[key] = stage
	}
	type card struct {
		kind, origin string
		automation   *factoryConfigurationAutomationTarget
	}
	cards := map[string]card{}
	saved := map[string]bool{}
	live := map[string]*factoryConfigurationStageTarget{}
	for _, stage := range target.stages {
		saved[stage.stage.Key] = true
		live[stage.stage.Key] = stage
		for _, a := range stage.automations {
			cards[a.canvas.ID.String()] = card{"canvas", stage.stage.Key, a}
			if a.metadata.intake != nil {
				cards[a.metadata.intake.ID.String()] = card{"intake", stage.stage.Key, a}
			}
			if a.metadata.handler != nil {
				cards[a.metadata.handler.ID.String()] = card{"feedback", stage.stage.Key, a}
			}
		}
	}
	sources := map[string]automationspec.Definition{}
	for _, stage := range manifest.Stages {
		for _, app := range stage.Automations {
			if definition, ok := manifest.Definitions[manifest.automationPath(app.Uses)]; ok {
				sources[app.ID] = definition
			}
		}
	}
	seen := map[string]bool{}
	for _, move := range config.GetAutomationMoves() {
		dest := destinations[move.GetDestinationKey()]
		kind := move.GetType()
		if dest.ConfigurationID == "" || (dest.Key == "backlog" && kind != "intake") {
			return moves, invalidArgument("Select a display stage on this line.")
		}
		if kind == "agent-step" {
			origin := live[move.GetExecutionKey()]
			if origin == nil || origin.runner == nil || origin.runner.canvas.ID.String() != move.GetAutomationId() || destinations[origin.stage.Key].ConfigurationID == "" {
				return moves, invalidArgument("Keep the execution stage for this agent step.")
			}
			id := origin.stage.ConfigurationID
			if _, exists := moves.runnerDisplay[id]; exists || boardSource(origin.stage.AgentDisplayKey, origin.stage.Key, saved) != move.GetSourceKey() {
				return moves, invalidArgument("The agent placement changed. Reload the board.")
			}
			moves.runnerDisplay[id] = displayOverride(id, dest.ConfigurationID)
			continue
		}
		card := cards[move.GetAutomationId()]
		app := card.automation
		if app == nil || card.kind != kind || seen[app.id] || (move.GetExecutionKey() != "" && card.origin != move.ExecutionKey) || boardSource(app.canvas.DisplayColumnKey, card.origin, saved) != move.GetSourceKey() {
			return moves, invalidArgument("The automation placement changed. Reload the board.")
		}
		seen[app.id] = true
		originID := live[card.origin].stage.ConfigurationID
		definition, hasSource := sources[app.id]
		if kind == "canvas" && hasSource && app.templateID == "" && live[card.origin].runner != app && configurationMovesExecution(definition, card.origin, dest) {
			moves.execution[app.id] = dest.ConfigurationID
			originID = dest.ConfigurationID
		} else if destinations[card.origin].ConfigurationID == "" {
			return moves, invalidArgument("Keep the execution stage for this automation.")
		}
		moves.display[app.id] = displayOverride(originID, dest.ConfigurationID)
	}
	return moves, nil
}

func configurationMovesExecution(definition automationspec.Definition, origin string, dest models.FactoryLineStage) bool {
	placement := configurationStagePlacement(&factoryConfigurationStageTarget{stage: dest})
	if origin == dest.Key || !models.ValidCanvasColumnKey(placement) {
		return false
	}
	document := &automationspec.Document{Definition: definition}
	if automationspec.ValidateStage(document, automationspec.Stage(placement)) != nil {
		return false
	}
	if strings.HasPrefix(origin, "custom-") {
		return strings.HasPrefix(dest.Key, "custom-")
	}
	hasTask := false
	for _, trigger := range definition.Triggers {
		switch trigger.Uses {
		case automationspec.Scheduled, automationspec.Webhook, automationspec.PullRequestUpdated, automationspec.PullRequestOpened, automationspec.GitHubPullRequest:
			return false
		case automationspec.TaskEntersStage, automationspec.TaskLeavesStage:
			hasTask = true
		}
	}
	return hasTask && compatibleTaskAutomationDestination(definition.Triggers, placement)
}

// Edit the repository nodes in place so comments, bindings, and custom inputs survive.
func editConfigurationStages(root *yaml.Node, stages []models.FactoryLineStage, moves configurationCardMoves) (string, error) {
	list := configurationYAMLChild(root, "stages")
	existing := map[string]*yaml.Node{}
	incoming := map[string][]*yaml.Node{}
	retained := map[string]bool{}
	for _, stage := range stages {
		retained[stage.ConfigurationID] = true
	}
	for _, node := range list.Content {
		id := configurationYAMLChild(node, "id").Value
		existing[id] = node
		apps := configurationYAMLChild(node, "automations")
		keep := apps.Content[:0]
		for _, app := range apps.Content {
			key := configurationYAMLChild(app, "id").Value
			if dest, ok := moves.display[key]; ok {
				setConfigurationYAMLString(app, "display_stage", dest)
				delete(moves.display, key)
			} else {
				clearRemovedConfigurationDisplay(app, "display_stage", retained)
			}
			if dest := moves.execution[key]; dest != "" {
				incoming[dest] = append(incoming[dest], app)
				delete(moves.execution, key)
				continue
			}
			keep = append(keep, app)
		}
		apps.Content = keep
	}
	if len(moves.execution) > 0 || len(moves.display) > 0 {
		return "", invalidArgument("An automation is missing from the repository. Sync the factory and try again.")
	}
	list.Content = nil
	for _, stage := range stages {
		node := existing[stage.ConfigurationID]
		if node == nil {
			node = &yaml.Node{}
			if err := node.Encode(factoryConfigurationStage{ID: stage.ConfigurationID, Name: stage.Name, AutoAdvance: stage.AutoAdvance, Automations: []factoryConfigurationAutomation{}}); err != nil {
				return "", err
			}
		}
		configurationYAMLChild(node, "name").Value = stage.Name
		if dest, ok := moves.runnerDisplay[stage.ConfigurationID]; ok {
			setConfigurationYAMLString(node, "agent_display_stage", dest)
		} else {
			clearRemovedConfigurationDisplay(node, "agent_display_stage", retained)
		}
		advance := configurationYAMLChild(node, "auto_advance")
		if advance != nil {
			advance.Value = strconv.FormatBool(stage.AutoAdvanceEnabled())
		} else if !stage.AutoAdvanceEnabled() {
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "auto_advance"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"})
		}
		apps := configurationYAMLChild(node, "automations")
		if added := incoming[stage.ConfigurationID]; len(added) > 0 {
			apps.Style = 0
			apps.Content = append(apps.Content, added...)
		}
		list.Content = append(list.Content, node)
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(root); err != nil {
		return "", err
	}
	return out.String(), encoder.Close()
}

func clearRemovedConfigurationDisplay(node *yaml.Node, field string, retained map[string]bool) {
	if display := configurationYAMLChild(node, field); display != nil && !retained[display.Value] {
		display.Value = ""
	}
}

func setConfigurationYAMLString(node *yaml.Node, field, value string) {
	if existing := configurationYAMLChild(node, field); existing != nil {
		existing.Value = value
		return
	}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: field}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
}

func proposedConfiguration(target *factoryConfigurationTarget, config *pb.FactoryLine_StageConfiguration, bundle *pb.FactoryConfigurationBundle) error {
	stages, err := parseFactoryLineStages(target.line, config.GetStages())
	if err != nil {
		return err
	}
	for i := range stages {
		if config.Stages[i].Id == "" {
			stages[i].ConfigurationID = "stage-" + uuid.NewSHA1(target.line.ID, []byte(config.Stages[i].Key)).String()
		}
	}
	manifest, diagnostic := parseFactoryConfigurationBundleForProvider(bundle, target.factory.SubscriptionProvider())
	if diagnostic != nil {
		return invalidArgument(diagnostic.Message)
	}
	if len(manifest.Stages) != len(target.stages) {
		return invalidArgument("The repository stages differ from this factory. Sync the factory and try again.")
	}
	for i, live := range target.stages {
		saved := manifest.Stages[i]
		if saved.ID != live.stage.ConfigurationID || saved.Name != live.stage.Name || (saved.AutoAdvance == nil || *saved.AutoAdvance) != live.stage.AutoAdvanceEnabled() {
			return invalidArgument("The repository stages differ from this factory. Sync the factory and try again.")
		}
	}
	moves, err := configurationMoves(target, manifest, config, stages)
	if err != nil {
		return err
	}
	content, err := editConfigurationStages(manifest.root, stages, moves)
	if err != nil {
		return err
	}
	paths, err := workspaceconfig.ManifestReferences(content, manifest.ManifestPath)
	if err != nil {
		return invalidArgument(err.Error())
	}
	bundle.Files[0].Content = content
	bundle.Files = slices.DeleteFunc(bundle.Files, func(file *pb.FactoryConfigurationFile) bool {
		return file.Path != manifest.ManifestPath && !slices.Contains(paths, file.Path)
	})
	return nil
}
