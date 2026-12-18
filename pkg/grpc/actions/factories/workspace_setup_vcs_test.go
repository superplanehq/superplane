package factories

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	github "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestWorkspaceSetupEnterpriseDiscoveryKeepsAvailableRepositories(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	missingKey := models.Integration{InstallationName: "missing-key"}
	revoked := models.Integration{InstallationName: "revoked"}
	connected := models.Integration{InstallationName: "connected"}
	empty := models.Integration{InstallationName: "empty"}
	providerCalls := map[string]*contexts.HTTPContext{}
	clientFor := func(connection *models.Integration) (*github.Client, error) {
		setup := mocks.IntegrationContextForNewSetupFlow()
		setup.CurrentProperties[github.PropertyHost] = "acme.ghe.com"
		setup.CurrentProperties[github.PropertyOwnerType] = github.OwnerTypeOrganization
		var response *http.Response
		switch connection.InstallationName {
		case missingKey.InstallationName:
			delete(setup.CurrentSecrets, github.SecretPAT)
		case revoked.InstallationName:
			response = mocks.GitHubResponse(http.StatusUnauthorized, `{"message":"Bad credentials"}`)
		case connected.InstallationName:
			response = mocks.GitHubResponse(http.StatusOK, `[{"full_name":"acme/web"},{"full_name":"invalid"},{"full_name":"acme/api"}]`)
		case empty.InstallationName:
			response = mocks.GitHubResponse(http.StatusOK, `[]`)
		}
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{response}}
		providerCalls[connection.InstallationName] = httpContext
		return github.NewClient(setup, httpContext)
	}

	names, err := enterpriseRepositoryNames(ctx, []models.Integration{missingKey, connected, revoked}, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/web", "acme/api"}, names)
	requests := providerCalls[connected.InstallationName].Requests
	require.Len(t, requests, 1)
	requestDeadline, ok := requests[0].Context().Deadline()
	require.True(t, ok, "repository discovery must pass the workspace request deadline to GitHub")
	require.True(t, deadline.Equal(requestDeadline))

	names, err = enterpriseRepositoryNames(ctx, []models.Integration{revoked, empty}, clientFor)
	require.NoError(t, err)
	require.Empty(t, names)

	_, err = enterpriseRepositoryNames(ctx, []models.Integration{missingKey, revoked}, clientFor)
	require.Error(t, err)

	cancel()
	_, err = enterpriseRepositoryNames(ctx, []models.Integration{connected}, clientFor)
	require.ErrorIs(t, err, context.Canceled)
}

func TestWorkspaceSetupRejectsReplacedEnterpriseRepository(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		code           codes.Code
	}{
		{"same repository", `{"id":42,"full_name":"Acme/API"}`, codes.OK},
		{"replacement with the same name", `{"id":43,"full_name":"acme/api"}`, codes.FailedPrecondition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := mocks.IntegrationContextForNewSetupFlow()
			setup.CurrentProperties[github.PropertyHost] = "acme.ghe.com"
			client, err := github.NewClient(setup, &contexts.HTTPContext{Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusOK, tc.response),
			}})
			require.NoError(t, err)
			reviewed := workspaceSetupRepository{name: "acme/api", enterpriseRepositoryID: 42}
			require.Equal(t, tc.code, grpcerrors.Code(reviewed.verifyEnterpriseRepository(t.Context(), client)))
		})
	}
}

func TestWorkspaceSetupBindRejectsRotatedEnterpriseCredentials(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	org := r.Organization.ID
	id := uuid.MustParse(createReadyGitHubEnterpriseIntegration(t, org, "acme.ghe.com"))
	integration, err := models.FindIntegrationInTransaction(db, org, id)
	require.NoError(t, err)
	secrets := workercontexts.NewIntegrationSecretStorage(db, r.Encryptor, integration)
	require.NoError(t, secrets.Create(core.IntegrationSecretDefinition{Name: github.GitHubAppPEM, Value: "original"}))
	checked, err := models.ListIntegrationSecretsInTransaction(db, id)
	require.NoError(t, err)
	plan := &workspaceSetupPlan{
		WorkspaceSetupResult: &pb.WorkspaceSetupResult{WorkspaceName: "Enterprise Setup", Repository: "acme/api", Branch: "main"},
		repository:           &workspaceSetupRepository{enterprise: integration, enterpriseSecrets: checked, enterpriseRepositoryID: 42},
	}
	caller := &workspaceSetupCaller{organization: r.Organization, user: r.UserModel}
	// Binding uses the completed remote check; the locked phase needs no GitHub client.
	create := func(ctx context.Context) (*models.Factory, error) {
		var factory *models.Factory
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			factory, err = configureWorkspaceSetupFactory(ctx, tx, IntakeDependencies{}, caller, plan, nil)
			return err
		})
		return factory, err
	}
	for _, row := range []string{"integration", "secret"} {
		t.Run("retries while locking "+row, func(t *testing.T) {
			editor := db.Begin()
			require.NoError(t, editor.Error)
			defer editor.Rollback()
			locked := editor.Clauses(clause.Locking{Strength: "UPDATE"})
			if row == "integration" {
				_, err := models.FindIntegrationInTransaction(locked, org, id)
				require.NoError(t, err)
			} else {
				_, err := models.ListIntegrationSecretsInTransaction(locked, id)
				require.NoError(t, err)
			}
			attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			_, err := create(attempt)
			require.Equal(t, codes.Aborted, grpcerrors.Code(err))
		})
	}
	factory, err := create(ctx)
	require.NoError(t, err)
	stored, err := models.FindFactoryByID(db, factory.ID)
	require.NoError(t, err)
	require.EqualValues(t, 42, stored.OnboardingConfigValue().AppRepositoryID)
	require.NoError(t, secrets.Update(github.GitHubAppPEM, "rotated"))
	_, err = create(ctx)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
}
