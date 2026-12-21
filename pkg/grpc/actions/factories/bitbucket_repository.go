package factories

import (
	"context"
	"errors"
	"strings"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/core"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func linkedBitbucketAccountID(ctx context.Context, db *gorm.DB, organizationID string) (string, error) {
	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return "", grpcerrors.Unauthenticated(nil, "user not authenticated")
	}
	user, err := models.FindActiveUserByIDInTransaction(db, organizationID, userID)
	if err != nil {
		return "", factoryErrorToStatus(err, "failed to load user")
	}
	if user.AccountID == nil {
		return "", grpcerrors.FailedPrecondition(nil, "connect a Bitbucket account first")
	}
	linked, err := models.FindAccountLinkedAccount(db, *user.AccountID, models.ProviderBitbucket)
	if err != nil {
		return "", grpcerrors.FailedPrecondition(err, "connect a Bitbucket account first")
	}
	accountID, err := bitbucket.NormalizeAccountID(linked.ProviderID)
	if err != nil {
		return "", grpcerrors.FailedPrecondition(err, "linked Bitbucket account has an invalid user id")
	}
	return accountID, nil
}

func findVisibleBitbucketRepository(ctx context.Context, db *gorm.DB, accountUUID, repositoryName string) (*bitbucket.VisibleRepository, error) {
	installations, err := models.ListActiveBitbucketForgeInstallations(db)
	if err != nil {
		return nil, err
	}
	var listingErr error
	for _, installation := range installations {
		refs := []bitbucket.InstallationRef{{
			ID:            installation.InstallationID,
			WorkspaceUUID: installation.WorkspaceUUID,
			WorkspaceSlug: installation.WorkspaceSlug,
		}}
		repositories, err := bitbucket.CurrentDirectory().RepositoriesVisibleTo(ctx, accountUUID, refs, func(installationID string) (string, error) {
			token, _, tokenErr := bitbucketapp.CurrentSystemToken(installationID)
			return token, tokenErr
		})
		if err != nil {
			listingErr = errors.Join(listingErr, err)
			continue
		}
		for index := range repositories {
			if strings.EqualFold(repositories[index].FullName, repositoryName) {
				return &repositories[index], nil
			}
		}
	}
	// Only a complete scan can establish that repository access is absent.
	return nil, listingErr
}

func bitbucketLiveDefaultBranch(httpCtx core.HTTPContext, installationID, repository string) (string, error) {
	if httpCtx == nil {
		return "", errors.New("bitbucket default branch is unavailable")
	}
	token, _, err := bitbucketapp.CurrentSystemToken(installationID)
	if err != nil {
		return "", err
	}
	return bitbucketClientDefaultBranch(&bitbucket.Client{
		AuthType: bitbucket.AuthTypeForgeApp,
		Token:    token,
		HTTP:     httpCtx,
	}, repository)
}

func forgeInstallationID(integration *models.Integration) string {
	metadata := integration.Metadata.Data()
	if metadata == nil {
		return ""
	}
	value, _ := metadata["forgeInstallationId"].(string)
	return strings.TrimSpace(value)
}
