package public

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestWorkspaceInitGatewaySeparatesAccountAndOrganizationCredentials(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())

	account, err := models.CreateAccount("CLI setup", support.RandomName("cli-setup")+"@example.com")
	require.NoError(t, err)
	token, err := server.jwt.GenerateWithClaims(time.Minute, map[string]string{
		"sub": account.ID.String(), "intent": "workspace-init", "password_version": account.PasswordVersion(),
	})
	require.NoError(t, err)
	setupToken := workspaceInitSessionPrefix + token
	repositoriesURL := "/api/v1/workspace-setups/repositories"
	headers := map[string]string{
		"X-Account-Id":      r.Account.ID.String(),
		"X-Organization-Id": r.Organization.ID.String(),
		"X-User-Id":         r.User.String(),
	}
	rec := execRequest(server, requestParams{method: http.MethodGet, path: repositoriesURL, authToken: setupToken, headers: headers})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	list := &pb.ListWorkspaceSetupRepositoriesResponse{}
	require.NoError(t, protojson.Unmarshal(rec.Body.Bytes(), list))
	require.True(t, list.GetBootstrapOrganization(), "use the verified account even if the request supplies a different organization and user")

	rec = execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/factories", authToken: setupToken, headers: headers})
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	headers[authentication.WorkspaceInitSessionMetadataKey] = "true"
	rec = execRequest(server, requestParams{method: http.MethodGet, path: repositoriesURL, headers: headers})
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	readToken, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: r.Organization.ID.String(), Purpose: "workspace-init-auth-test", Scopes: []string{"factories:read"},
	}, time.Minute)
	require.NoError(t, err)
	rec = execRequest(server, requestParams{method: http.MethodGet, path: repositoriesURL, authToken: readToken})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = execRequest(server, requestParams{
		method: http.MethodPost, path: repositoriesURL + ":select", authToken: readToken, headers: headers,
	})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}
