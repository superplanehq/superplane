package organizations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"gorm.io/gorm"
)

var errIntegrationStillUsed = errors.New("integration is still used by a workspace")

func DeleteIntegration(ctx context.Context, orgID string, ID string) (*pb.DeleteIntegrationResponse, error) {
	org, err := resolveOrganizationID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	integrationID, err := uuid.Parse(ID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "invalid integration ID")
	}

	integration, err := models.FindIntegration(org, integrationID)
	if err != nil {
		return nil, grpcerrors.NotFound(err, "integration not found")
	}

	//
	// NOTE: this performs a soft deletion of the integration.
	// The reason for a soft deletion here is to ensure we deprovision
	// and delete its webhooks before we delete the integration itself.
	//
	err = database.Conn().Transaction(func(tx *gorm.DB) error {
		used, err := models.CountFactoriesUsingVCSIntegration(tx, org, integration.ID)
		if integration.AppName == models.UsageProviderBedrock && err == nil && used == 0 {
			used, err = models.CountFactoriesUsingAgentIntegration(tx, org, integration.ID)
		}
		if err != nil {
			return grpcerrors.Internal(err, "failed to check integration references")
		}
		if used > 0 {
			return grpcerrors.FailedPrecondition(errIntegrationStillUsed, "integration is still used by a workspace")
		}

		webhooks, err := models.ListIntegrationWebhooks(tx, integration.ID)
		if err != nil {
			return grpcerrors.Internal(err, "failed to list integration webhooks")
		}

		//
		// We soft-delete all the webhooks associated with the integration as well.
		//
		for _, webhook := range webhooks {
			err = tx.Delete(&webhook).Error
			if err != nil {
				return grpcerrors.Internal(err, "failed to delete webhook")
			}
		}

		err = integration.SoftDeleteInTransaction(tx)
		if err != nil {
			return grpcerrors.Internal(err, "failed to delete integration")
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &pb.DeleteIntegrationResponse{}, nil
}
