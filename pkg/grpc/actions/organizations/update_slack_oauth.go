package organizations

import (
	"context"
	"errors"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func updateSlackOAuth(ctx context.Context, registry *registry.Registry, instance *models.Integration, baseURL, name string, configuration map[string]any) (*pb.UpdateIntegrationResponse, error) {
	var current *models.Integration
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		current, err = models.LockSlackIntegration(tx, instance.ID)
		if err != nil {
			return grpcerrors.NotFound(err, "integration not found")
		}
		if name != "" && name != current.InstallationName {
			_, err := models.FindIntegrationByName(tx, current.OrganizationID, name)
			if err == nil {
				return grpcerrors.AlreadyExists(nil, "an integration with this name already exists in this organization")
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return grpcerrors.Internal(err, "failed to verify integration name")
			}
			current.InstallationName = name
		}
		if current.State != models.IntegrationStateReady {
			userID, _ := authentication.GetUserIdFromMetadata(ctx)
			integration := contexts.NewIntegrationContext(tx, nil, current, registry.Encryptor, registry, nil)
			err = (&slack.Slack{}).Sync(core.SyncContext{
				Configuration: configuration, BaseURL: baseURL, ActorUserID: userID,
				OrganizationID: current.OrganizationID.String(), Integration: integration,
			})
			if err != nil {
				return grpcerrors.FailedPrecondition(err, err.Error())
			}
			if current.BrowserAction != nil {
				current.State = models.IntegrationStatePending
				current.StateDescription = ""
			}
		}
		return tx.Save(current).Error
	})
	if err != nil {
		return nil, err
	}
	result, err := serializeIntegration(registry, current, nil)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to serialize integration")
	}
	return &pb.UpdateIntegrationResponse{Integration: result}, nil
}
