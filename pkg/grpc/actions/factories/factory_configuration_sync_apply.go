package factories

import (
	"context"
	"encoding/json"
	"time"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ApplyFactoryConfigurationSync is an internal worker entry point. Its authority
// comes from a current database claim, never from the request's user or fields.
func ApplyFactoryConfigurationSync(ctx context.Context, deps IntakeDependencies, claim *models.FactoryConfigurationSyncClaim, bundle *pb.FactoryConfigurationBundle, baseStateToken, commit string) (*pb.ApplyFactoryConfigurationResponse, error) {
	if claim.Source.ProviderName() == models.ProviderBitbucket {
		// Fence stale claims before the remote check, then fence again before apply.
		if err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
			_, err := claim.LockCurrent(tx, time.Now())
			return err
		}); err != nil {
			return nil, err
		}
		if err := ValidateConfigurationSourceAccess(ctx, database.DB(ctx), &claim.Source); err != nil {
			return nil, err
		}
	}
	var response *pb.ApplyFactoryConfigurationResponse
	var notifications []func()
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		source, err := claim.LockCurrent(tx, time.Now())
		if err != nil {
			return err
		}
		if err := requireFactoryConfigurationAccess(tx, source.OrganizationID); err != nil {
			return err
		}
		if err := source.ValidateAccess(tx); err != nil {
			return err
		}
		target, err := lockFactoryConfigurationTarget(tx, source.OrganizationID, source.FactoryID.String(), source.LineID.String())
		if err != nil {
			return err
		}
		actorContext := authentication.SetUserIdInMetadata(ctx, source.ServiceActorID.String())
		application := factoryConfigurationApplication{target: target, actor: source.ServiceActorID, bundle: bundle, baseStateToken: baseStateToken}
		response, notifications, err = application.apply(actorContext, tx, deps)
		if err != nil {
			return factoryErrorToStatus(err, "Failed to apply workspace configuration.")
		}
		changes := response.Changes
		if changes == nil {
			changes = []*pb.FactoryConfigurationChange{}
		}
		encoded, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		return claim.Complete(tx, commit, datatypes.JSON(encoded), datatypes.JSON("[]"), time.Now())
	})
	if err != nil {
		return nil, err
	}
	messages.PublishFactoryConfigurationSourceUpdated(claim.Source.FactoryID)
	publishFactoryConfigurationNotifications(notifications)
	return response, nil
}
