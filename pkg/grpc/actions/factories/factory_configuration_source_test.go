package factories

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/githubapp"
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
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	require.NoError(t, githubapp.Save(t.Context(), db, f.r.Encryptor, config.GitHubHostedAppConfig{
		ID: 12345, Slug: "superplane-test", WebhookSecret: "test-webhook-secret",
		PrivateKey: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
	}))
	previous := http.DefaultTransport
	http.DefaultTransport = &configurationSourceGitHubTransport{writeAccess: true}
	t.Cleanup(func() { http.DefaultTransport = previous })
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
	require.NoError(t, models.DisableExperimentalFeature(f.r.Organization.ID, features.FeatureFactoryAsCode))
	inspected, err := DescribeFactoryConfigurationSource(f.ctx, f.r.Organization.ID.String(), &pb.DescribeFactoryConfigurationSourceRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.True(t, inspected.Source.Enabled)
	_, err = ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.Error(t, err, "source changes remain gated")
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
	// The catalog still grants write access after GitHub revokes it.
	http.DefaultTransport.(*configurationSourceGitHubTransport).writeAccess = false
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

func TestFactoryConfigurationSourceKeepsManualAPIKeyApplyAvailable(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	req := configurationSourceRequest(t, f)
	deps := testIntakeDependencies(f.r)
	_, err := ConfigureFactoryConfigurationSource(f.ctx, deps, f.r.Organization.ID.String(), req)
	require.NoError(t, err)
	key, err := models.CreateAPIKey(database.DB(t.Context()), f.r.Organization.ID, "Workspace editor", nil, f.r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, f.r.AuthService.AssignRole(key.ID.String(), models.RoleOrgMaintainer, f.r.Organization.ID.String(), models.DomainTypeOrganization))
	ctx := authentication.SetUserIdInMetadata(t.Context(), key.ID.String())
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Manual CLI instructions")
	plan, err := PlanFactoryConfiguration(ctx, deps, f.r.Organization.ID.String(), &pb.PlanFactoryConfigurationRequest{FactoryId: req.FactoryId, Bundle: bundle})
	require.NoError(t, err)
	require.Empty(t, plan.Diagnostics)
	result, err := ApplyFactoryConfiguration(ctx, deps, f.r.Organization.ID.String(), &pb.ApplyFactoryConfigurationRequest{FactoryId: req.FactoryId, Bundle: bundle, BaseStateToken: plan.BaseStateToken})
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, "Manual CLI instructions", findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID).Configuration["additionalInstructions"])
}

type configurationSourceGitHubTransport struct{ writeAccess bool }

func (t *configurationSourceGitHubTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	var body string
	status := http.StatusOK
	switch request.URL.Path {
	case "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"source-metadata-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case "/repositories/404":
		body = `{"id":404,"full_name":"config/workspaces"}`
	case "/repos/config/workspaces/collaborators":
		body = fmt.Sprintf(`[{"id":42,"login":"writer","permissions":{"push":%t}}]`, t.writeAccess)
	default:
		return nil, fmt.Errorf("unexpected GitHub source request: %s", request.URL)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}
