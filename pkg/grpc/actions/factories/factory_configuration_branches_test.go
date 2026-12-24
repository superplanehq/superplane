package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

func TestConfigurationSourceBranchesBeforeSavingSource(t *testing.T) {
	f := newConfigurationFixture(t)
	configured := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	ctx := withRepositoryBranchResolver(f.ctx, repositoryBranchResolver{gitHubBranches: func(repository string) ([]string, error) {
		require.Equal(t, "config/workspaces", repository)
		return []string{"main", "release"}, nil
	}})
	response, err := ListFactoryConfigurationSourceBranches(ctx, deps, f.r.Organization.ID.String(), &pb.ListFactoryConfigurationSourceBranchesRequest{FactoryId: configured.FactoryId, RepositoryId: 404})
	require.NoError(t, err)
	require.Equal(t, []string{"main", "release"}, response.Branches)
	_, err = models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestConfigurationSourceBranchesRejectUnauthorizedReads(t *testing.T) {
	f := newConfigurationFixture(t)
	configured := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	req := &pb.ListFactoryConfigurationSourceBranchesRequest{FactoryId: configured.FactoryId, RepositoryId: 404}
	ctx := withRepositoryBranchResolver(f.ctx, repositoryBranchResolver{gitHubBranches: func(string) ([]string, error) {
		t.Fatal("unauthorized request reached GitHub")
		return nil, nil
	}})
	member := support.CreateUser(t, f.r, f.r.Organization.ID)
	_, err := ListFactoryConfigurationSourceBranches(authentication.SetUserIdInMetadata(ctx, member.ID.String()), deps, f.r.Organization.ID.String(), req)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	_, err = ListFactoryConfigurationSourceBranches(ctx, deps, uuid.NewString(), req)
	require.Error(t, err)
	req.RepositoryId = 999
	_, err = ListFactoryConfigurationSourceBranches(ctx, deps, f.r.Organization.ID.String(), req)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
}
