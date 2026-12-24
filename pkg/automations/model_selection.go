package automations

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// RequestedWorkflowModel recovers inheritance from authoritative legacy YAML.
// A stale source cannot replace choices made directly on the canvas.
func RequestedWorkflowModel(tx *gorm.DB, canvas *models.Canvas, versionID uuid.UUID, component string, configuration map[string]any) (string, error) {
	if _, marked := configuration[models.AutomationRequestedModelKey]; marked || canvas.FactoryID == nil {
		return models.RequestedAutomationModel(component, configuration)
	}
	stored, err := models.FindAutomationSourceByArtifact(tx, canvas.OrganizationID, canvas.ID.String())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.RequestedAutomationModel(component, configuration)
	}
	if err != nil {
		return "", err
	}
	if stored.FactoryID != *canvas.FactoryID || stored.ArtifactRevision != versionID.String() {
		return models.RequestedAutomationModel(component, configuration)
	}
	document, _, err := automationspec.ParseStored(stored.Source)
	if err != nil {
		return "", err
	}
	if document.Agent == nil || document.Agent.Model == "" {
		return "", nil
	}
	return portableAgentModel(document.Agent, models.SubscriptionProviderForRunner(component))
}

// Cursor matches catalog IDs exactly, including provider prefixes and punctuation.
func portableAgentModel(agent *automationspec.Agent, inherited models.SubscriptionProvider) (string, error) {
	if agent.Harness == automationspec.Cursor || (agent.Harness == "" && inherited == models.SubscriptionProviderCursor) {
		return models.PortableAutomationModelID(agent.Model, models.UsageProviderCursor)
	}
	return models.PortableAutomationModelID(agent.Model, "")
}

// NormalizeModelSelection keeps public YAML independent of workspace funding.
func NormalizeModelSelection(source string, inherited models.SubscriptionProvider) (string, error) {
	document, err := automationspec.Parse(source)
	if err != nil {
		return "", err
	}
	if document.Agent == nil || document.Agent.Model == "" {
		return source, nil
	}
	portable, err := portableAgentModel(document.Agent, inherited)
	if err != nil {
		return "", document.Diagnostic("agent.model", err.Error())
	}
	if portable == document.Agent.Model {
		return source, nil
	}
	document.Agent.Model = portable
	return automationspec.ReplaceExplicitAgent(source, document.Agent, nil)
}
