package factories

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	github "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"google.golang.org/grpc/codes"
)

func TestWorkspaceSetupEnterpriseDiscoveryKeepsAvailableRepositories(t *testing.T) {
	missingKey := models.Integration{InstallationName: "missing-key"}
	revoked := models.Integration{InstallationName: "revoked"}
	connected := models.Integration{InstallationName: "connected"}
	empty := models.Integration{InstallationName: "empty"}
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
		return github.NewClient(setup, &contexts.HTTPContext{Responses: []*http.Response{response}})
	}

	names, err := enterpriseRepositoryNames([]models.Integration{missingKey, connected, revoked}, clientFor)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/web", "acme/api"}, names)

	names, err = enterpriseRepositoryNames([]models.Integration{revoked, empty}, clientFor)
	require.NoError(t, err)
	require.Empty(t, names)

	_, err = enterpriseRepositoryNames([]models.Integration{missingKey, revoked}, clientFor)
	require.Error(t, err)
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
