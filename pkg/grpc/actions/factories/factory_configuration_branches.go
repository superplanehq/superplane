package factories

import (
	"context"
	"errors"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"

	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

// ListFactoryConfigurationSourceBranches reads the selected catalog repository
// without creating a binding or changing the workspace's saved source.
func ListFactoryConfigurationSourceBranches(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ListFactoryConfigurationSourceBranchesRequest) (*pb.ListFactoryConfigurationSourceBranchesResponse, error) {
	if req.GetProvider() != models.ProviderBitbucket && req.GetRepositoryId() <= 0 {
		return nil, grpcerrors.InvalidArgument(nil, "Repository ID is required.")
	}
	db := database.DB(ctx)
	factory, err := configurationSourceFactory(db, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to load the workspace.")
	}
	if err := requireFactoryConfigurationAccess(db, factory.OrganizationID); err != nil {
		return nil, factoryErrorToStatus(err, "Configuration sync is unavailable.")
	}
	if _, err := requireFactoryConfigurationEditor(ctx, db, deps, factory); err != nil {
		return nil, err
	}
	if req.GetProvider() == models.ProviderBitbucket {
		selection, err := selectConfigurationSourceRepository(ctx, db, deps, organizationID, &pb.ConfigureFactoryConfigurationSourceRequest{Provider: models.ProviderBitbucket, Repository: req.GetRepository()})
		if err != nil {
			return nil, factoryErrorToStatus(err, "Failed to load the repository.")
		}
		if deps.Registry == nil {
			return nil, grpcerrors.FailedPrecondition(nil, "Could not load branches. Enter a branch name or try again.")
		}
		token, _, err := bitbucketapp.CurrentSystemToken(selection.source.InstallationExternalID)
		if err != nil {
			return nil, grpcerrors.FailedPrecondition(err, "Reconnect Bitbucket to load branches.")
		}
		client := &bitbucket.Client{AuthType: bitbucket.AuthTypeForgeApp, Token: token, HTTP: deps.Registry.HTTPContext()}
		branches, err := client.ListBranchNames(ctx, selection.source.Repository)
		if err != nil {
			return nil, grpcerrors.FailedPrecondition(err, "Could not load branches. Enter a branch name or try again.")
		}
		return &pb.ListFactoryConfigurationSourceBranchesResponse{Branches: branches}, nil
	}
	if req.GetProvider() != "" && req.GetProvider() != models.ProviderGitHub {
		return nil, grpcerrors.InvalidArgument(nil, "Select GitHub or Bitbucket as the source provider.")
	}
	repository, err := findGitHubCatalogRepository(ctx, db, organizationID, req.GetRepositoryId())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, grpcerrors.PermissionDenied(err, "Repository is not accessible.")
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to load the repository.")
	}
	branches, err := gitHubBranchNames(ctx, deps, nil, repository.FullName, repository.InstallationID, repository.RepositoryID)
	if err != nil {
		return nil, grpcerrors.FailedPrecondition(err, "Could not load branches. Enter a branch name or try again.")
	}
	return &pb.ListFactoryConfigurationSourceBranchesResponse{Branches: branches}, nil
}
