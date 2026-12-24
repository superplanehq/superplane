package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/utils"
	"github.com/superplanehq/superplane/test/support"
)

func TestCLICredentialGatewayPolicy(t *testing.T) {
	r := support.Setup(t)
	server, _, cookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	require.NoError(t, r.AuthService.AssignRole(r.User.String(), models.RoleOrgAdmin, r.Organization.ID.String(), models.DomainTypeOrganization))
	token := newAuthenticatedCLICredential(t, r)

	orgPath := "/api/v1/organizations/" + r.Organization.ID.String()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		return execRequest(server, requestParams{method: method, path: path, authToken: token, body: []byte(body), contentType: "application/json",
			headers: map[string]string{"X-Organization-Id": r.Organization.ID.String()},
		})
	}
	for _, path := range []string{
		"/api/v1/me/token",
		"/api/v1/me/tokens",
		"/api/v1/api-keys",
		"/api/v1/api-keys/" + uuid.NewString() + "/token",
		"/api/v1/sso/scim-tokens",
		orgPath + "/runners",
	} {
		t.Run(path, func(t *testing.T) {
			response := request(http.MethodPost, path, "{}")
			require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		})
	}

	response := request(http.MethodGet, "/api/v1/me/tokens", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	t.Setenv(billingmodels.BillingEnabledEnv, "no")
	response = request(http.MethodPost, orgPath+"/invitations", `{"email":"cli-invitation@example.com"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	response = execRequest(server, requestParams{
		method: http.MethodPost, path: "/api/v1/me/tokens", authCookie: cookie,
		headers: map[string]string{"X-Organization-Id": r.Organization.ID.String()},
		body:    []byte(`{"name":"browser token"}`), contentType: "application/json",
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
}

func TestCLICredentialCannotOpenProtectedWebSockets(t *testing.T) {
	r := support.Setup(t)
	server, _, cookie := setupTestServer(r, t)
	server.WebsocketHub().Run()
	token := newAuthenticatedCLICredential(t, r)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "CLI policy", "", "")
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	for _, path := range []string{
		"/ws/" + canvas.ID.String(),
		"/ws/factories/" + factory.ID.String(),
		"/ws/users/notifications",
		"/ws/integrations/webhook-setup",
	} {
		t.Run(path, func(t *testing.T) {
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + path + "?organization_id=" + r.Organization.ID.String()
			conn, response, err := websocket.DefaultDialer.Dial(url, http.Header{"Authorization": {"Bearer " + token}})
			if conn != nil {
				defer conn.Close()
			}
			if response != nil {
				defer response.Body.Close()
			}
			require.ErrorIs(t, err, websocket.ErrBadHandshake)
			require.NotNil(t, response)
			require.Equal(t, http.StatusForbidden, response.StatusCode)

			browserHeaders := http.Header{"Cookie": {(&http.Cookie{Name: "account_token", Value: cookie}).String()}}
			browser, _, err := websocket.DefaultDialer.Dial(url, browserHeaders)
			require.NoError(t, err)
			defer browser.Close()
		})
	}
}

func newAuthenticatedCLICredential(t *testing.T, r *support.ResourceRegistry) string {
	t.Helper()
	token := cliauth.CredentialPrefix + cliRandomSecret()
	now := time.Now()
	expires := now.Add(time.Hour)
	require.NoError(t, database.DB(t.Context()).Create(&models.CLIDeviceSession{
		ID: uuid.New(), DeviceHash: crypto.HashToken(uuid.NewString()), State: models.CLIDeviceRedeemed,
		UserCode: "ABCD-EFGH", StartedFrom: "192.0.2.5", CreatedAt: now, ExpiresAt: expires,
		AccountID: &r.Account.ID, PasswordVersion: r.Account.PasswordVersion(),
		TokenHash: new(crypto.HashToken(token)), SessionStartedAt: &now, SessionExpiresAt: &expires,
	}).Error)
	return token
}

func TestCLIDeviceStartUsesTrustedClientRateLimitBuckets(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	t.Setenv(utils.TrustedProxiesEnv, "192.0.2.10, 192.0.2.11")

	start := func(forwarded string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, cliauth.DevicePath, nil)
		req.RemoteAddr = "192.0.2.10:12345"
		req.Header.Set("X-Forwarded-For", forwarded)
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	for range cliDeviceStartLimit {
		rec := start("198.51.100.42, 192.0.2.11")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	rec := start("198.51.100.42, 192.0.2.11")
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	require.NotEmpty(t, rec.Header().Get("Retry-After"))

	rec = start("198.51.100.43, 192.0.2.11")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
