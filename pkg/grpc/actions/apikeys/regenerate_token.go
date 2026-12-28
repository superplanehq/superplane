package apikeys

import (
	"context"
	"errors"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/api_keys"
	"gorm.io/gorm"
)

func RegenerateAPIKeyToken(ctx context.Context, req *pb.RegenerateAPIKeyTokenRequest) (*pb.RegenerateAPIKeyTokenResponse, error) {
	_, userIsSet := authentication.GetUserIdFromMetadata(ctx)
	if !userIsSet {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}

	orgID, orgIsSet := authentication.GetOrganizationIdFromMetadata(ctx)
	if !orgIsSet {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}

	if req.Id == "" {
		return nil, grpcerrors.InvalidArgument(nil, "id is required")
	}

	user, err := models.FindActiveUserByID(orgID, req.Id)
	if err != nil {
		return nil, grpcerrors.NotFound(err, "API key not found")
	}

	if !user.IsAPIKey() {
		return nil, grpcerrors.NotFound(err, "API key not found")
	}

	plainToken, err := crypto.Base64String(64)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to generate new token")
	}

	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if user.CreatedBy != nil {
			if _, err := models.LockCredentialAccount(tx, *user.CreatedBy); err != nil {
				return err
			}
		}
		return user.UpdateTokenHash(tx, crypto.HashToken(plainToken))
	})
	if errors.Is(err, models.ErrAccountBlocked) {
		return nil, grpcerrors.PermissionDenied(err, models.AccountBlockedMessage)
	}
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to update token")
	}

	return &pb.RegenerateAPIKeyTokenResponse{
		Token: plainToken,
	}, nil
}
