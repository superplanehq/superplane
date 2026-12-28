package contexts

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// Resolve only public Factory and Automation models. Raw Canvas runner
// configurations keep their provider-native contract.
func (b *NodeConfigurationBuilder) resolveAutomationModel(configuration map[string]any) (map[string]any, error) {
	if b.tx == nil || b.workflowID == uuid.Nil || b.nodeID == "" {
		return configuration, nil
	}
	node, err := models.FindCanvasNode(b.tx, b.workflowID, b.nodeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return configuration, nil
	}
	if err != nil {
		return nil, err
	}
	if !models.IsAgentRunnerComponent(node.ComponentName()) || models.IsScriptOnlyRunner(node.ComponentName(), configuration) {
		return configuration, nil
	}
	if isScriptOnlyClaudeSubscription(node.ComponentName(), configuration) {
		return configuration, nil
	}
	canvas, err := b.automationModelCanvas(configuration)
	if err != nil {
		return nil, err
	}
	if canvas == nil {
		return configuration, nil
	}
	requested, err := models.RequestedAutomationModel(node.ComponentName(), configuration)
	model, _ := configuration["model"].(string)
	savedModel, _ := node.Configuration.Data()["model"].(string)
	_, marked := configuration[models.AutomationRequestedModelKey]
	if err == nil && !marked && canvas.LiveVersionID != nil && model == savedModel {
		versionID := *canvas.LiveVersionID
		runID, runErr := b.executionRunID()
		if runErr != nil {
			return nil, runErr
		}
		if runID != uuid.Nil {
			run, err := models.FindCanvasRunInTransaction(b.tx, canvas.ID, runID)
			if err != nil {
				return nil, err
			}
			versionID = run.VersionID
		}
		requested, err = automations.RequestedWorkflowModel(b.tx, canvas, versionID, node.ComponentName(), configuration)
	}
	if err != nil {
		return nil, err
	}
	ownerID, err := b.automationModelOwner(canvas, node.ComponentName(), configuration)
	if err != nil {
		return nil, err
	}
	route, err := models.ResolveAutomationModel(b.tx, canvas.OrganizationID, canvas.FactoryID, ownerID, node.ComponentName(), configuration, requested)
	if err != nil {
		return nil, err
	}
	configuration[models.AutomationRequestedModelKey] = requested
	configuration["model"] = route.Model
	if route.FundingSource == models.UsageFundingSourceHosted {
		configuration["hostedProvider"] = route.Provider
		configuration["credentials"] = map[string]any{"source": "hosted"}
		if node.ComponentName() != models.SuperPlaneRunnerComponent {
			delete(configuration, "maxTurns")
		}
	}
	return configuration, nil
}

func isScriptOnlyClaudeSubscription(component string, configuration map[string]any) bool {
	credentials, _ := configuration["credentials"].(map[string]any)
	return component == "runnerClaudeCode" && credentials["source"] == "subscription" && models.ClaudeRunsOnlyScriptSteps(configuration)
}

func (b *NodeConfigurationBuilder) automationModelCanvas(configuration map[string]any) (*models.Canvas, error) {
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(b.tx, b.workflowID)
	if err != nil {
		return nil, err
	}
	if canvas.FactoryID == nil {
		return nil, nil
	}
	if _, portable := configuration[models.AutomationRequestedModelKey]; portable {
		return canvas, nil
	}
	version, err := models.FindLiveCanvasVersionInTransaction(b.tx, canvas.ID)
	if err != nil {
		return nil, err
	}
	if models.FactoryAppTemplateID(version.Nodes) == "" {
		return nil, nil
	}
	return canvas, nil
}

func (b *NodeConfigurationBuilder) automationModelOwner(canvas *models.Canvas, component string, configuration map[string]any) (uuid.UUID, error) {
	credentials, _ := configuration["credentials"].(map[string]any)
	if credentials["source"] != "subscription" {
		return uuid.Nil, nil
	}
	runID, err := b.executionRunID()
	if err != nil {
		return uuid.Nil, err
	}
	return models.RequireSubscriptionRunOwnerFor(b.tx, models.SubscriptionProviderForRunner(component), canvas.OrganizationID, *canvas.FactoryID, runID)
}
