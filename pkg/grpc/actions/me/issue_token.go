package me

import (
	"context"
	"errors"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

var errInvalidPersonalTokenCredential = errors.New("invalid personal token credential")

func issuePersonalToken(ctx context.Context, user *models.User, write func(*gorm.DB) error) error {
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAndVerifyPersonalTokenCredential(ctx, tx, user); err != nil {
			switch {
			case errors.Is(err, models.ErrAccountBlocked):
				return grpcerrors.PermissionDenied(err, models.AccountBlockedMessage)
			case errors.Is(err, errInvalidPersonalTokenCredential), errors.Is(err, gorm.ErrRecordNotFound):
				return grpcerrors.Unauthenticated(nil, "user not authenticated")
			default:
				return err
			}
		}
		return write(tx)
	})
	if _, _, ok := grpcerrors.HandlerStatus(err); ok {
		return err
	}
	return grpcerrors.Internal(err, "failed to issue personal token")
}

func lockAndVerifyPersonalTokenCredential(ctx context.Context, tx *gorm.DB, user *models.User) error {
	if !user.IsHuman() || user.AccountID == nil {
		return errInvalidPersonalTokenCredential
	}

	// Password rotation uses this same account lock. Keep it through the token write.
	account, err := models.LockAccount(tx, *user.AccountID)
	if err != nil {
		return err
	}
	if account.IsBlocked() {
		return models.ErrAccountBlocked
	}

	credential, ok := authentication.PersonalTokenCredentialFromContext(ctx)
	if !ok {
		return errInvalidPersonalTokenCredential
	}

	switch credential.Kind {
	case authentication.PersonalTokenBrowserSession:
		if credential.SubjectID == account.ID && credential.PasswordVersion == account.PasswordVersion() {
			return nil
		}
	case authentication.PersonalTokenNamedBearer:
		if credential.SubjectID != user.ID || credential.TokenHash == "" {
			return errInvalidPersonalTokenCredential
		}
		token, err := models.FindUserAPITokenByHash(tx, credential.TokenHash)
		if err != nil {
			return err
		}
		if token.UserID == user.ID {
			return nil
		}
	case authentication.PersonalTokenLegacyBearer:
		if credential.SubjectID != user.ID || credential.TokenHash == "" {
			return errInvalidPersonalTokenCredential
		}
		current, err := models.FindActiveUserByIDAnyOrg(tx, user.ID)
		if err != nil {
			return err
		}
		if current.TokenHash == credential.TokenHash {
			return nil
		}
	}
	return errInvalidPersonalTokenCredential
}
