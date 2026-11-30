package workspaceconfig

import (
	"errors"

	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// RequireManualEdit checks YAML ownership while the caller holds the workspace
// lock. Source changes and disable use the same lock before changing ownership.
func RequireManualEdit(tx *gorm.DB, factory *models.Factory) error {
	source, err := models.FindFactoryConfigurationSource(tx, factory.OrganizationID, factory.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !source.Enabled {
		return nil
	}
	return grpcerrors.FailedPreconditionWithReason(
		"This workspace configuration is managed from GitHub. Disable sync before you edit these settings.",
		"WORKSPACE_CONFIGURATION_MANAGED",
	)
}
