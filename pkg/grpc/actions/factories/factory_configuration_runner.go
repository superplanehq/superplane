package factories

import (
	"slices"

	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

// Old manifests omit runner settings. Keep the installed values even when a
// change to another public setting requires rebuilding the graph.
func preserveFactoryConfigurationRunnerSettings(installed *models.CanvasVersion, nodes []models.Node) {
	for i := range nodes {
		node := &nodes[i]
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		previous := findIntakeNode(installed.Nodes, node.ID)
		if previous == nil || !isFactoryAgentHarness(previous.ComponentName()) {
			continue
		}
		if fleet, exists := previous.Configuration["machineType"]; exists {
			node.Configuration["machineType"] = fleet
		} else {
			delete(node.Configuration, "machineType")
		}
		node.Concurrency = previous.Concurrency
	}
}

// A single YAML setting can describe all discussion branches only if they
// agree. Omitted settings retain their branch-specific values.
func exportFactoryConfigurationRunnerSettings(settings map[string]any, agents []*models.Node) {
	fleet := configString(agents[0].Configuration, "machineType")
	if fleet != "" && !slices.ContainsFunc(agents[1:], func(n *models.Node) bool {
		return configString(n.Configuration, "machineType") != fleet
	}) {
		settings["fleet"] = fleet
	}
	max := agents[0].Concurrency.EffectiveMax()
	if !slices.ContainsFunc(agents[1:], func(n *models.Node) bool { return n.Concurrency.EffectiveMax() != max }) {
		settings["max_simultaneous_runs"] = max
	}
}

func validateFactoryConfigurationRequestedFleet(tx *gorm.DB, factory *models.Factory, settings map[string]any) error {
	agent, _ := settings["agent"].(map[string]any)
	fleet, _ := agent["fleet"].(string)
	if fleet == "" {
		return nil
	}
	_, err := factoryAutomationPolicy(tx, factory, "configuration-fleet", []any{fleet}, func() (bool, error) {
		err := validateCustomAutomationFleet(tx, factory.OrganizationID, fleet)
		return err == nil, err
	})
	if grpcerrors.Code(err) == codes.InvalidArgument {
		return configurationPreparationError("with.agent.fleet", grpcerrors.StatusMessage(err))
	}
	return err
}
