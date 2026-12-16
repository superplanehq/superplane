package factories

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func resolveAutomationIntegrations(tx *gorm.DB, orgID uuid.UUID, source *automationspec.Document) (map[string]runner.PublishedIntegrationBinding, error) {
	bindings := make(map[string]runner.PublishedIntegrationBinding, len(source.Integrations))
	for provider, ref := range source.Integrations {
		integration, err := models.FindIntegrationByName(tx, orgID, strings.TrimSpace(ref.Uses))
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("resolve %s integration: %w", provider, err)
		}
		if err != nil || integration.AppName != provider || integration.State != models.IntegrationStateReady {
			return nil, source.Diagnostic(fmt.Sprintf("integrations.%s.uses", provider), "Select a ready organization connection for this provider.")
		}
		bindings[provider] = runner.PublishedIntegrationBinding{ID: integration.ID, Uses: ref.Uses}
	}
	return bindings, nil
}

func setAutomationIntegrationBindings(nodes []models.Node, bindings map[string]runner.PublishedIntegrationBinding) {
	for i := range nodes {
		if !isFactoryAgentHarness(nodes[i].ComponentName()) {
			continue
		}
		nodes[i].Metadata = maps.Clone(nodes[i].Metadata)
		if nodes[i].Metadata == nil {
			nodes[i].Metadata = map[string]any{}
		}
		// Publication merges metadata, so an empty binding map must overwrite old pins.
		nodes[i].Metadata[runner.IntegrationBindingsMetadataKey] = bindings
	}
}

func exportedAutomationIntegrations(nodes []models.Node) map[string]automationspec.IntegrationBinding {
	for _, node := range nodes {
		if !isFactoryAgentHarness(node.ComponentName()) {
			continue
		}
		result := map[string]automationspec.IntegrationBinding{}
		for provider, binding := range runner.NodeIntegrationBindings(node.Metadata) {
			result[provider] = automationspec.IntegrationBinding{Uses: binding.Uses}
		}
		if len(result) > 0 {
			return result
		}
	}
	return nil
}

func automationIntegrationBindingsChanged(current *factoryConfigurationAutomationTarget, desired map[string]runner.PublishedIntegrationBinding) bool {
	return !maps.Equal(publishedAutomationIntegrationBindings(current), desired)
}

func publishedAutomationIntegrationBindings(current *factoryConfigurationAutomationTarget) map[string]runner.PublishedIntegrationBinding {
	if current == nil {
		return nil
	}
	for _, node := range current.version.Nodes {
		if isFactoryAgentHarness(node.ComponentName()) {
			return runner.NodeIntegrationBindings(node.Metadata)
		}
	}
	return nil
}
