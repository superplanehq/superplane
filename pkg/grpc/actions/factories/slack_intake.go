package factories

import (
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/gorm"
)

const slackAllChannelsResource = "*"

func normalizeSlackChannelIDs(ids []string) []string {
	var normalized []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if strings.ContainsAny(id, "*, \t\r\n") || containsTemplateExpression(id) {
			return nil
		}
		normalized = append(normalized, id)
	}
	slices.Sort(normalized)
	return slices.Compact(normalized)
}

func slackIntakeScopeConfiguration(resourceID string) map[string]any {
	if strings.TrimSpace(resourceID) == slackAllChannelsResource {
		return map[string]any{"allChannels": true}
	}
	channels := normalizeSlackChannelIDs(strings.Split(resourceID, ","))
	switch len(channels) {
	case 0:
		return nil
	case 1:
		return map[string]any{"channel": channels[0]}
	default:
		return map[string]any{"channels": configurationAnyStrings(channels)}
	}
}

func slackIntakeScopeResource(configuration map[string]any) string {
	allChannels, _ := configuration["allChannels"].(bool)
	channel, _ := configuration["channel"].(string)
	channels := configurationStrings(configuration["channels"])
	if allChannels {
		if channel != "" || len(channels) > 0 {
			return ""
		}
		return slackAllChannelsResource
	}
	if channel != "" {
		if len(channels) > 0 {
			return ""
		}
		channels = []string{channel}
	}
	return strings.Join(normalizeSlackChannelIDs(channels), ",")
}

func resolveSlackIntakeBinding(tx *gorm.DB, factory *models.Factory, integrationID, resourceID string) (*intakeBinding, error) {
	configuration := slackIntakeScopeConfiguration(resourceID)
	if configuration == nil {
		return nil, invalidArgument("Select at least one Slack channel or select All channels.")
	}
	id, err := uuid.Parse(strings.TrimSpace(integrationID))
	if err != nil {
		return nil, invalidArgument("Select a valid Slack connection.")
	}
	integration, err := factoryAutomationIntegrationByID(tx, factory.OrganizationID, id)
	if err != nil {
		return nil, invalidArgument("The Slack connection was not found.")
	}
	if integration.AppName != intakeSlackAppName || integration.State != models.IntegrationStateReady {
		return nil, invalidArgument("Select a Slack connection that is ready.")
	}
	return &intakeBinding{
		Integration:   &yaml.IntegrationRef{ID: integration.ID.String(), Name: integration.InstallationName},
		Configuration: configuration,
		Installation:  integration,
	}, nil
}

func validateSlackIntakeSetup(tx *gorm.DB, canvasID uuid.UUID) error {
	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(tx, []uuid.UUID{canvasID})
	if err != nil {
		return err
	}
	graph := resolveIntakeGraph(models.FactoryIntakeSourceSlackMentions, specs[canvasID])
	for _, id := range []string{graph.TriggerNodeID, graph.PrepareSlackMentionNodeID} {
		node, err := models.FindCanvasNode(tx, canvasID, id)
		if err != nil {
			return err
		}
		if node.State == models.CanvasNodeStateError && node.StateReason != nil {
			return invalidArgument(*node.StateReason)
		}
	}
	return nil
}
