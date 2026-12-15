package factories

import (
	"bytes"
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gopkg.in/yaml.v3"
	"strconv"
)

func configurationMoveIDs(target *factoryConfigurationTarget, config *pb.FactoryLine_StageConfiguration, stages []models.FactoryLineStage) (map[string]string, error) {
	destinations := map[string]string{}
	for i, stage := range stages {
		key := config.Stages[i].Key
		if key == "" || destinations[key] != "" {
			return nil, invalidArgument("Use a unique key for each stage.")
		}
		destinations[key] = stage.ConfigurationID
	}
	ids := map[string]string{}
	for _, stage := range target.stages {
		for _, a := range stage.automations {
			ids[a.canvas.ID.String()] = a.id
			if a.metadata.intake != nil {
				ids[a.metadata.intake.ID.String()] = a.id
			}
			if a.metadata.handler != nil {
				ids[a.metadata.handler.ID.String()] = a.id
			}
		}
	}
	moves := map[string]string{}
	for _, move := range config.AutomationMoves {
		id, dest := ids[move.GetAutomationId()], destinations[move.GetDestinationKey()]
		if id == "" || dest == "" || moves[id] != "" {
			return nil, invalidArgument("Check the automation placement and try again.")
		}
		moves[id] = dest
	}
	return moves, nil
}

// Edit the repository nodes in place so comments, bindings, and custom inputs survive.
func editConfigurationStages(root *yaml.Node, stages []models.FactoryLineStage, moves map[string]string) (string, error) {
	list := configurationYAMLChild(root, "stages")
	existing := map[string]*yaml.Node{}
	incoming := map[string][]*yaml.Node{}
	for _, node := range list.Content {
		id := configurationYAMLChild(node, "id").Value
		existing[id] = node
		apps := configurationYAMLChild(node, "automations")
		keep := apps.Content[:0]
		for _, app := range apps.Content {
			key := configurationYAMLChild(app, "id").Value
			if dest := moves[key]; dest != "" {
				incoming[dest] = append(incoming[dest], app)
				delete(moves, key)
				continue
			}
			keep = append(keep, app)
		}
		apps.Content = keep
	}
	if len(moves) > 0 {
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
	moves, err := configurationMoveIDs(target, config, stages)
	if err != nil {
		return err
	}
	manifest, diagnostic := parseFactoryConfigurationBundle(bundle)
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
	content, err := editConfigurationStages(manifest.root, stages, moves)
	if err != nil {
		return err
	}
	bundle.Files[0].Content = content
	return nil
}
