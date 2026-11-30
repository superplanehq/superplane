package factories

import (
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
)

func lockFactoryForManualConfiguration(tx *gorm.DB, organizationID uuid.UUID, ref string) (*models.Factory, error) {
	factory, err := lockFactory(tx, organizationID, ref)
	if err != nil {
		return nil, err
	}
	if err := workspaceconfig.RequireManualEdit(tx, factory); err != nil {
		return nil, err
	}
	return factory, nil
}
