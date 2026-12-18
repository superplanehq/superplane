package factories

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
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

func TestWorkspaceSetupEnterpriseCatalogRequiresIntegrationRead(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID.String()
	require.NoError(t, r.AuthService.RemoveRole(r.User.String(), models.RoleOrgAdmin, org, models.DomainTypeOrganization))
	require.NoError(t, r.AuthService.AssignRole(r.User.String(), models.RoleOrgOperator, org, models.DomainTypeOrganization))
	deps := testIntakeDependencies(r)
	list := func(host string) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
		return ListWorkspaceSetupRepositories(ctx, deps, org, &pb.ListWorkspaceSetupRepositoriesRequest{RepositoryHost: host})
	}
	_, err := list("acme.ghe.com")
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.ErrorContains(t, err, "Integration read permission")
	_, err = list("github.com")
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(r.User.String(), models.RoleOrgMaintainer, org, models.DomainTypeOrganization))
	result, err := list("acme.ghe.com")
	require.NoError(t, err)
	require.Empty(t, result.Repositories)
}

func TestWorkspaceSetupEnterpriseDiscoveryKeepsAvailableRepositories(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	missingKey := models.Integration{ID: uuid.New(), InstallationName: "missing-key"}
	revoked := models.Integration{ID: uuid.New(), InstallationName: "revoked"}
	connected := models.Integration{ID: uuid.New(), InstallationName: "connected"}
	empty := models.Integration{ID: uuid.New(), InstallationName: "empty"}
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

	result, err := listEnterpriseRepositoryPage(ctx, []models.Integration{missingKey, connected, revoked}, nil, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/web", "acme/api"}, result.GetRepositories())
	requests := providerCalls[connected.InstallationName].Requests
	require.Len(t, requests, 1)
	requestDeadline, ok := requests[0].Context().Deadline()
	require.True(t, ok, "repository discovery must pass the workspace request deadline to GitHub")
	require.True(t, deadline.Equal(requestDeadline))

	result, err = listEnterpriseRepositoryPage(ctx, []models.Integration{revoked, empty}, nil, clientFor)
	require.NoError(t, err)
	require.Empty(t, result.GetRepositories())

	_, err = listEnterpriseRepositoryPage(ctx, []models.Integration{missingKey, revoked}, nil, clientFor)
	require.Error(t, err)

	req := &pb.ListWorkspaceSetupRepositoriesRequest{Limit: 2}
	result, err = listEnterpriseRepositoryPage(ctx, []models.Integration{connected, revoked}, req, clientFor)
	require.NoError(t, err)
	require.Len(t, result.GetRepositories(), 2)
	require.NotEmpty(t, result.GetNextCursor())
	req.Cursor = result.GetNextCursor()
	result, err = listEnterpriseRepositoryPage(ctx, []models.Integration{connected, revoked}, req, clientFor)
	require.Error(t, err)
	require.Nil(t, result)

	cancel()
	_, err = listEnterpriseRepositoryPage(ctx, []models.Integration{connected}, nil, clientFor)
	require.ErrorIs(t, err, context.Canceled)
}

func TestWorkspaceSetupEnterpriseLookupStopsAtAuthorizedMatch(t *testing.T) {
	first := mocks.GitHubResponse(http.StatusOK, `[{"id":42,"full_name":"acme/api","default_branch":"main"}]`)
	first.Header.Set("Link", `<https://api.acme.ghe.com/orgs/testhq/repos?page=2>; rel="next"`)
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		first, mocks.GitHubResponse(http.StatusServiceUnavailable, `{"message":"Service unavailable"}`),
	}}
	setup := mocks.IntegrationContextForNewSetupFlow()
	setup.CurrentProperties[github.PropertyHost] = "acme.ghe.com"
	setup.CurrentProperties[github.PropertyOwnerType] = github.OwnerTypeOrganization
	client, err := github.NewClient(setup, httpContext)
	require.NoError(t, err)
	repository, err := findEnterpriseRepository(t.Context(), client, "ACME/api")
	require.NoError(t, err)
	require.EqualValues(t, 42, repository.GetID())
	require.Len(t, httpContext.Requests, 1)
}

func TestWorkspaceSetupEnterpriseRepositoryPageBoundsProviderCalls(t *testing.T) {
	connection := models.Integration{ID: uuid.New()}
	firstPage := func() *http.Response {
		response := mocks.GitHubResponse(http.StatusOK, `[{"full_name":"invalid"},{"full_name":"acme/api"},{"full_name":"acme/api-next"},{"full_name":"acme/web"}]`)
		response.Header.Set("Link", `<https://api.acme.ghe.com/orgs/testhq/repos?page=2>; rel="next"`)
		return response
	}
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		firstPage(),
		firstPage(),
		mocks.GitHubResponse(http.StatusOK, `[{"full_name":"acme/other-api"}]`),
	}}
	setup := mocks.IntegrationContextForNewSetupFlow()
	setup.CurrentProperties[github.PropertyHost] = "acme.ghe.com"
	setup.CurrentProperties[github.PropertyOwnerType] = github.OwnerTypeOrganization
	client, err := github.NewClient(setup, httpContext)
	require.NoError(t, err)
	clientFor := func(*models.Integration) (*github.Client, error) { return client, nil }

	req := &pb.ListWorkspaceSetupRepositoriesRequest{Search: " API ", Limit: 1}
	result, err := listEnterpriseRepositoryPage(t.Context(), []models.Integration{connection}, req, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/api"}, result.GetRepositories())
	require.NotEmpty(t, result.GetNextCursor())
	require.Len(t, httpContext.Requests, 1)

	req.Cursor = result.GetNextCursor()
	result, err = listEnterpriseRepositoryPage(t.Context(), []models.Integration{connection}, req, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/api-next"}, result.GetRepositories())
	require.NotEmpty(t, result.GetNextCursor())
	require.Len(t, httpContext.Requests, 2)

	// The next request resumes at the remaining upstream page.
	req.Cursor = result.GetNextCursor()
	result, err = listEnterpriseRepositoryPage(t.Context(), []models.Integration{connection}, req, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/other-api"}, result.GetRepositories())
	require.Empty(t, result.GetNextCursor())
	require.Len(t, httpContext.Requests, 3)
	require.Equal(t, "2", httpContext.Requests[2].URL.Query().Get("page"))
}

func TestWorkspaceSetupEnterpriseRepositorySearchRetriesAfterProviderError(t *testing.T) {
	httpContext := &contexts.HTTPContext{}
	for page := 1; page <= 6; page++ {
		response := mocks.GitHubResponse(http.StatusOK, `[{"full_name":"acme/other"}]`)
		response.Header.Set("Link", fmt.Sprintf(`<https://api.acme.ghe.com/orgs/testhq/repos?page=%d>; rel="next"`, page+1))
		httpContext.Responses = append(httpContext.Responses, response)
	}
	httpContext.Responses = append(httpContext.Responses,
		mocks.GitHubResponse(http.StatusServiceUnavailable, `{"message":"Service unavailable"}`),
		httpContextResponseForContinuation(t),
		mocks.GitHubResponse(http.StatusOK, `[{"full_name":"acme/api"}]`),
	)
	setup := mocks.IntegrationContextForNewSetupFlow()
	setup.CurrentProperties[github.PropertyHost] = "acme.ghe.com"
	setup.CurrentProperties[github.PropertyOwnerType] = github.OwnerTypeOrganization
	client, err := github.NewClient(setup, httpContext)
	require.NoError(t, err)
	clientFor := func(*models.Integration) (*github.Client, error) { return client, nil }
	connections := []models.Integration{{ID: uuid.New()}}
	req := &pb.ListWorkspaceSetupRepositoriesRequest{Search: "api", Limit: 1}

	result, err := listEnterpriseRepositoryPage(t.Context(), connections, req, clientFor)
	require.NoError(t, err)
	require.Empty(t, result.GetRepositories())
	require.NotEmpty(t, result.GetNextCursor())
	require.Len(t, httpContext.Requests, 5)

	req.Cursor = result.GetNextCursor()
	result, err = listEnterpriseRepositoryPage(t.Context(), connections, req, clientFor)
	require.Error(t, err)
	require.Nil(t, result)

	result, err = listEnterpriseRepositoryPage(t.Context(), connections, req, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/api"}, result.GetRepositories())
	require.Empty(t, result.GetNextCursor())
	require.Len(t, httpContext.Requests, 9)
	require.Equal(t, "7", httpContext.Requests[6].URL.Query().Get("page"))
	require.Equal(t, "6", httpContext.Requests[7].URL.Query().Get("page"))
}

func httpContextResponseForContinuation(t *testing.T) *http.Response {
	t.Helper()
	response := mocks.GitHubResponse(http.StatusOK, `[]`)
	response.Header.Set("Link", `<https://api.acme.ghe.com/orgs/testhq/repos?page=7>; rel="next"`)
	return response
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
