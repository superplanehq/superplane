package runner

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const IntegrationBindingsMetadataKey = "automationIntegrationBindings"
const ScopeIntegrationsCall RunnerToolScope = "integrations:call"

// PublishedIntegrationBinding pins an authored name to its connection at publication.
type PublishedIntegrationBinding struct {
	Uses string    `json:"uses"`
	ID   uuid.UUID `json:"id"`
}

func NodeIntegrationBindings(metadata map[string]any) map[string]PublishedIntegrationBinding {
	encoded, err := json.Marshal(metadata[IntegrationBindingsMetadataKey])
	if err != nil {
		return nil
	}
	var bindings map[string]PublishedIntegrationBinding
	if json.Unmarshal(encoded, &bindings) != nil {
		return nil
	}
	return bindings
}

func publishedIntegrationBindings(db *gorm.DB, scope *RunnerScope) map[string]PublishedIntegrationBinding {
	if scope.Flow != RunnerFlowTask && scope.Flow != RunnerFlowSchedule {
		return nil
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	if err != nil || canvas.OrganizationID != scope.OrganizationID || canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID || canvas.LiveVersionID == nil {
		return nil
	}
	source, err := models.FindAutomationSourceByArtifact(db, scope.OrganizationID, scope.CanvasID.String())
	if err != nil || source.FactoryID != scope.FactoryID || source.ArtifactRevision != canvas.LiveVersionID.String() {
		return nil
	}
	doc, err := automationspec.Parse(source.Source)
	if err != nil {
		return nil
	}
	version, err := models.FindCanvasVersionInTransaction(db, canvas.ID, *canvas.LiveVersionID)
	if err != nil {
		return nil
	}
	for _, node := range version.Nodes {
		if node.ID != scope.NodeID {
			continue
		}
		bindings := NodeIntegrationBindings(node.Metadata)
		for provider, binding := range bindings {
			ref, ok := doc.Integrations[provider]
			if !ok || ref.Uses != binding.Uses || binding.ID == uuid.Nil {
				delete(bindings, provider)
			}
		}
		return bindings
	}
	return nil
}

// IssuedIntegrationBindings reads the run's immutable version, never re-resolving names.
func IssuedIntegrationBindings(db *gorm.DB, scope *RunnerScope) map[string]PublishedIntegrationBinding {
	active := publishedIntegrationBindings(db, scope)
	if len(active) == 0 {
		return nil
	}
	run, err := models.FindCanvasRunInTransaction(db, scope.CanvasID, scope.CanvasRunID)
	if err != nil {
		return nil
	}
	version, err := models.FindCanvasVersionInTransaction(db, scope.CanvasID, run.VersionID)
	if err != nil {
		return nil
	}
	for _, node := range version.Nodes {
		if node.ID != scope.NodeID {
			continue
		}
		bindings := NodeIntegrationBindings(node.Metadata)
		for provider, binding := range bindings {
			if current, ok := active[provider]; !ok || current.ID != binding.ID {
				delete(bindings, provider)
			}
		}
		return bindings
	}
	return nil
}

func ActiveIntegrationBinding(db *gorm.DB, scope *RunnerScope, provider string) (uuid.UUID, error) {
	if !scope.HasScope(ScopeIntegrationsCall) {
		return uuid.Nil, fmt.Errorf("this run cannot use integrations")
	}
	execution, err := validateRunnerExecution(db, scope)
	if err != nil || execution.State != models.CanvasNodeExecutionStateStarted {
		return uuid.Nil, fmt.Errorf("integration execution is inactive")
	}
	run, err := models.FindCanvasRunInTransaction(db, scope.CanvasID, scope.CanvasRunID)
	if err != nil || run.State == models.CanvasRunStateCancelling || run.State == models.CanvasRunStateFinished {
		return uuid.Nil, fmt.Errorf("integration run is inactive")
	}
	issued, ok := scope.IntegrationBindings[provider]
	current, active := publishedIntegrationBindings(db, scope)[provider]
	if !ok || !active || issued.ID == uuid.Nil || current.ID != issued.ID {
		return uuid.Nil, fmt.Errorf("this run cannot use the selected integration")
	}
	return issued.ID, nil
}
