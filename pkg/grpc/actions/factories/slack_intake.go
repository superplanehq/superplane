package factories

import (
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/gorm"
)

func resolveSlackIntakeBinding(tx *gorm.DB, factory *models.Factory, integrationID, channel string) (*intakeBinding, error) {
	channel = strings.TrimSpace(channel)
	if integrationID == "" || channel == "" {
		return nil, invalidArgument("Select a Slack connection and channel.")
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
		Configuration: map[string]any{"channel": channel},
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
