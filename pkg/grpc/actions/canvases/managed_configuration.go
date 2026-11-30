package canvases

import (
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
)

func lockCanvasWorkspaceForManualConfiguration(tx *gorm.DB, canvas *models.Canvas) error {
	factory, err := lockCanvasWorkspace(tx, canvas)
	if err != nil || factory == nil {
		return err
	}
	return workspaceconfig.RequireManualEdit(tx, factory)
}

func lockCanvasWorkspace(tx *gorm.DB, canvas *models.Canvas) (*models.Factory, error) {
	current, err := models.FindCanvasInTransaction(tx, canvas.OrganizationID, canvas.ID)
	if err != nil {
		return nil, err
	}
	if current.FactoryID == nil {
		return nil, nil
	}
	return models.LockAutomationFactory(tx, current.OrganizationID, *current.FactoryID)
}
