package public

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestWorkspaceSetupGatewayRequiresOrganizationCredentials(t *testing.T) {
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
	setupToken := "workspace-init:" + token
	repositoriesURL := "/api/v1/workspace-setups/repositories"
	headers := map[string]string{
		"X-Account-Id":      r.Account.ID.String(),
		"X-Organization-Id": r.Organization.ID.String(),
		"X-User-Id":         r.User.String(),
	}
	rec := execRequest(server, requestParams{method: http.MethodGet, path: repositoriesURL, authToken: setupToken, headers: headers})
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	readToken, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: r.Organization.ID.String(), Purpose: "workspace-setup-auth-test", Scopes: []string{"factories:read"},
	}, time.Minute)
	require.NoError(t, err)
	rec = execRequest(server, requestParams{method: http.MethodGet, path: repositoriesURL, authToken: readToken})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = execRequest(server, requestParams{
		method: http.MethodPost, path: "/api/v1/workspace-setups", authToken: readToken,
	})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}
