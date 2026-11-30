package factories

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func configurationSourceRequest(t *testing.T, f configurationFixture) *pb.ConfigureFactoryConfigurationSourceRequest {
	t.Helper()
	saveInstallationGitHubApp(t)
	db := database.DB(t.Context())
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(f.r.Account.ID, models.ProviderGitHub, "42", "writer", "Writer", "")))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "config/workspaces", DefaultBranch: "main"}}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 42, ProviderLogin: "writer"}}))
	return &pb.ConfigureFactoryConfigurationSourceRequest{FactoryId: f.factory.ID.String(), RepositoryId: 404, Branch: "main"}
}

func TestFactoryConfigurationSourceControls(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	before := configurationRevisionCount(t, f.canvas)
	taskConnection := f.factory.OnboardingConfigValue().VCSIntegrationID
	enabled, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.True(t, enabled.Source.Enabled)
	require.Equal(t, "pending", enabled.Source.Status)
	require.Equal(t, f.line.ID.String(), enabled.Source.Source.LineId)
	require.Equal(t, ".superplane/main.yml", enabled.Source.Source.ManifestPath)
	require.NotEqual(t, taskConnection, enabled.Source.Source.IntegrationId)
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))

	described, err := DescribeFactory(f.ctx, deps, f.r.Organization.ID.String(), f.factory.ID.String())
	require.NoError(t, err)
	require.True(t, described.Factory.ConfigurationSource.Enabled)
	listed, err := ListFactories(f.ctx, f.r.Organization.ID.String())
	require.NoError(t, err)
	require.True(t, listed.Factories[0].ConfigurationSource.Enabled)

	// Broken GitHub access must not prevent an editor from retrying or disabling.
	require.NoError(t, models.DeleteVCSProviderInstallation(db, models.ProviderGitHub, 303))
	retried, err := SyncFactoryConfigurationNow(f.ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Equal(t, "pending", retried.Source.Status)
	disabled, err := DisableFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.False(t, disabled.Source.Enabled)
	require.Equal(t, "disabled", disabled.Source.Status)
	require.Greater(t, disabled.Source.Generation, enabled.Source.Generation)
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))
}

func TestFactoryConfigurationSourceRequiresVerifiedWriteAccessOnSelfHost(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, nil))
	_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.Error(t, err)
	_, err = models.FindFactoryConfigurationSource(db, f.r.Organization.ID, f.factory.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestFactoryConfigurationSourceInitializesPublicIDsOnce(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	db := database.DB(t.Context())
	require.NoError(t, db.Where("factory_id = ?", f.factory.ID).Delete(&models.FactoryConfigurationAutomation{}).Error)
	stages := f.line.StagesValue()
	for i := range stages {
		stages[i].ConfigurationID = ""
	}
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	before := configurationRevisionCount(t, f.canvas)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	first := configurationMapping(t, f.canvas)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), proto.Clone(req).(*pb.ConfigureFactoryConfigurationSourceRequest))
	require.NoError(t, err)
	require.Equal(t, first, configurationMapping(t, f.canvas))
	require.Equal(t, before, configurationRevisionCount(t, f.canvas))
}

func TestFactoryConfigurationSourceRejectsAmbiguousDestination(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	_, err := f.factory.CreateLine(database.DB(t.Context()), "Another line", f.line.Steps)
	require.NoError(t, err)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.Error(t, err)
	req.LineId = f.line.ID.String()
	_, err = ConfigureFactoryConfigurationSource(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), req)
	require.NoError(t, err)
}

func TestFactoryConfigurationSourceControlsRequireWorkspaceUpdatePermission(t *testing.T) {
	f := newConfigurationFixture(t)
	req := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	member := support.CreateUser(t, f.r, f.r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(t.Context(), member.ID.String())
	for _, operation := range []func() error{
		func() error {
			_, err := ConfigureFactoryConfigurationSource(ctx, deps, f.r.Organization.ID.String(), req)
			return err
		},
		func() error {
			_, err := SyncFactoryConfigurationNow(ctx, deps, f.r.Organization.ID.String(), &pb.SyncFactoryConfigurationNowRequest{FactoryId: req.FactoryId})
			return err
		},
		func() error {
			_, err := DisableFactoryConfigurationSource(ctx, deps, f.r.Organization.ID.String(), &pb.DisableFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
			return err
		},
	} {
		code, _, ok := grpcerrors.HandlerStatus(operation())
		require.True(t, ok)
		require.Equal(t, codes.PermissionDenied, code)
	}
	source, err := models.FindFactoryConfigurationSource(database.DB(t.Context()), f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.True(t, source.Enabled)
	require.EqualValues(t, 1, source.Generation)
}

func TestFactoryConfigurationSourceDoesNotLetAPIKeysApplyManagedConfiguration(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	plan := f.plan(t, bundle)
	req := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	key, err := models.CreateAPIKey(database.DB(t.Context()), f.r.Organization.ID, "Workspace editor", nil, f.r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, f.r.AuthService.AssignRole(key.ID.String(), models.RoleOrgMaintainer, f.r.Organization.ID.String(), models.DomainTypeOrganization))
	ctx := authentication.SetUserIdInMetadata(t.Context(), key.ID.String())
	_, err = ApplyFactoryConfiguration(ctx, deps, f.r.Organization.ID.String(), &pb.ApplyFactoryConfigurationRequest{FactoryId: req.FactoryId, Bundle: bundle, BaseStateToken: plan.BaseStateToken})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Contains(t, err.Error(), "managed from GitHub")
}
