package public

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

type requiredOrganizationSSO struct{}

func (requiredOrganizationSSO) AuthHandler() http.Handler { return http.NotFoundHandler() }
func (requiredOrganizationSSO) SCIMHandler() http.Handler { return http.NotFoundHandler() }
func (requiredOrganizationSSO) CheckOrganizationAccess(context.Context, *models.User, enterprise.SSOAccessSession) (*enterprise.SSORequired, error) {
	return &enterprise.SSORequired{StartURL: "/auth/sso/conn/start"}, nil
}
func (requiredOrganizationSSO) LogoutRedirect(context.Context, uuid.UUID, enterprise.SSOAccessSession) (string, bool) {
	return "", false
}
func (requiredOrganizationSSO) ActiveConnectionExists(context.Context) (bool, error) {
	return true, nil
}
func (requiredOrganizationSSO) GetConnection(context.Context, uuid.UUID) (*enterprise.SSOConnection, error) {
	return nil, nil
}
func (requiredOrganizationSSO) PutConnection(context.Context, uuid.UUID, uuid.UUID, enterprise.SSOConnectionInput) (*enterprise.SSOConnection, error) {
	return nil, nil
}
func (requiredOrganizationSSO) ActivateConnection(context.Context, uuid.UUID) (*enterprise.SSOConnection, error) {
	return nil, nil
}
func (requiredOrganizationSSO) DisableConnection(context.Context, uuid.UUID) (*enterprise.SSOConnection, error) {
	return nil, nil
}
func (requiredOrganizationSSO) DeleteConnection(context.Context, uuid.UUID) error { return nil }
func (requiredOrganizationSSO) ListDomains(context.Context, uuid.UUID) ([]enterprise.SSODomain, error) {
	return nil, nil
}
func (requiredOrganizationSSO) CreateDomain(context.Context, uuid.UUID, uuid.UUID, string) (*enterprise.SSODomain, error) {
	return nil, nil
}
func (requiredOrganizationSSO) VerifyDomain(context.Context, uuid.UUID, uuid.UUID) (*enterprise.SSODomain, error) {
	return nil, nil
}
func (requiredOrganizationSSO) DeleteDomain(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (requiredOrganizationSSO) ListSCIMTokens(context.Context, uuid.UUID) ([]enterprise.SCIMToken, error) {
	return nil, nil
}
func (requiredOrganizationSSO) CreateSCIMToken(context.Context, uuid.UUID, uuid.UUID, string) (*enterprise.CreatedSCIMToken, error) {
	return nil, nil
}
func (requiredOrganizationSSO) RevokeSCIMToken(context.Context, uuid.UUID, uuid.UUID) error {
	return nil
}
func (requiredOrganizationSSO) AdminGet(context.Context, uuid.UUID) (*enterprise.AdminSSO, error) {
	return nil, nil
}
func (requiredOrganizationSSO) AdminDisable(context.Context, uuid.UUID) (*enterprise.AdminSSO, error) {
	return nil, nil
}
func (requiredOrganizationSSO) AdminVerifyDomain(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (*enterprise.SSODomain, error) {
	return nil, nil
}

func TestWebhookSetupWebSocketRequiresSSO(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	signer := jwt.NewSigner("test-client-secret")
	oidcProvider := support.NewOIDCProvider()
	server, err := NewServer(r.Encryptor, r.Registry, signer, oidcProvider, "", "", "", "test", "/app/templates", r.AuthService, false, requiredOrganizationSSO{})
	require.NoError(t, err)
	server.RegisterWebSocketRoutes()

	token, err := authentication.GenerateAccountToken(signer, r.Account.ID.String(), time.Now(), time.Hour, r.Account.SessionGeneration)
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodGet, "/ws/integrations/webhook-setup?organization_id="+r.Organization.ID.String(), nil)
	request.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)

	require.Equal(t, http.StatusUnauthorized, response.Code)
	require.Contains(t, response.Body.String(), `"code":"sso_required"`)
	require.Equal(t, "/auth/sso/conn/start", response.Header().Get("X-SuperPlane-SSO-Start"))
}

func TestWebhookSetupWebSocketAPIKeyCanvasScope(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	server.WebsocketHub().Run()
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	for _, test := range []struct {
		name       string
		canvasIDs  []string
		wantStatus int
	}{
		{name: "unrestricted", wantStatus: http.StatusSwitchingProtocols},
		{name: "canvas restricted", canvasIDs: []string{uuid.NewString()}, wantStatus: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			key, err := models.CreateAPIKey(database.DB(t.Context()), r.Organization.ID, test.name, nil, r.User, nil, test.canvasIDs)
			require.NoError(t, err)
			token, err := crypto.Base64String(32)
			require.NoError(t, err)
			require.NoError(t, key.UpdateTokenHash(crypto.HashToken(token)))
			require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgAdmin, r.Organization.ID.String(), models.DomainTypeOrganization))

			header := http.Header{}
			header.Set("Origin", "http://localhost:8000")
			header.Set("Authorization", "Bearer "+token)
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/integrations/webhook-setup?organization_id=" + r.Organization.ID.String()
			conn, response, err := websocket.DefaultDialer.Dial(url, header)
			if conn != nil {
				defer conn.Close()
			}
			if response != nil {
				defer response.Body.Close()
			}
			if test.wantStatus == http.StatusSwitchingProtocols {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, websocket.ErrBadHandshake)
			}
			require.NotNil(t, response)
			require.Equal(t, test.wantStatus, response.StatusCode)
		})
	}
}
