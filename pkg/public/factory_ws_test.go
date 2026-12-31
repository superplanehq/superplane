package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestFactoryWebSocketRequiresReadPermissionsAndScope(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, cookie := setupTestServer(r, t)
	server.WebsocketHub().Run()
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "ws-factory", "desc", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)

	apiKeyToken := func(role string, canvasIDs []string) string {
		key, err := models.CreateAPIKey(database.DB(t.Context()), r.Organization.ID, role, nil, r.User, nil, canvasIDs)
		require.NoError(t, err)
		token, err := crypto.Base64String(32)
		require.NoError(t, err)
		require.NoError(t, key.UpdateTokenHash(database.DB(t.Context()), crypto.HashToken(token)))
		require.NoError(t, r.AuthService.AssignRole(key.ID.String(), role, orgID, models.DomainTypeOrganization))
		return token
	}
	resources := []string{"factories", "work_orders", "canvases"}
	for _, excluded := range resources {
		role := &authorization.RoleDefinition{Name: "read-without-" + excluded, DomainType: models.DomainTypeOrganization}
		for _, resource := range resources {
			if resource != excluded {
				role.Permissions = append(role.Permissions, &authorization.Permission{Resource: resource, Action: "read"})
			}
		}
		require.NoError(t, r.AuthService.CreateCustomRole(orgID, role))
	}
	scopedToken := func(scopes ...string) string {
		token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(), OrgID: orgID, Purpose: "factory-read-test", Scopes: scopes,
		}, time.Hour)
		require.NoError(t, err)
		return token
	}

	for _, test := range []struct {
		name    string
		token   string
		allowed bool
	}{
		{name: "authorized browser session", allowed: true},
		{name: "authorized API key", token: apiKeyToken(models.RoleOrgOperator, nil), allowed: true},
		{name: "API key without work order read", token: apiKeyToken("read-without-work_orders", nil)},
		{name: "API key without factory read", token: apiKeyToken("read-without-factories", nil)},
		{name: "API key without canvas read", token: apiKeyToken("read-without-canvases", nil)},
		{name: "canvas-restricted API key", token: apiKeyToken(models.RoleOrgAdmin, []string{canvas.ID.String()})},
		{name: "scoped token with all read permissions", token: scopedToken("factories:read", "work_orders:read", "canvases:read"), allowed: true},
		{name: "scoped token without work order read", token: scopedToken("factories:read", "canvases:read")},
		{name: "scoped token without factory read", token: scopedToken("work_orders:read", "canvases:read")},
		{name: "scoped token without canvas read", token: scopedToken("factories:read", "work_orders:read")},
		{name: "scoped token limited to one canvas", token: scopedToken("factories:read", "work_orders:read", "canvases:read:"+canvas.ID.String())},
	} {
		t.Run(test.name, func(t *testing.T) {
			headers := http.Header{}
			if test.token == "" {
				headers.Set("Cookie", (&http.Cookie{Name: "account_token", Value: cookie}).String())
			} else {
				headers.Set("Authorization", "Bearer "+test.token)
			}
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/factories/" + factory.ID.String() + "?organization_id=" + orgID
			conn, response, err := websocket.DefaultDialer.Dial(url, headers)
			if conn != nil {
				defer conn.Close()
			}
			require.NotNil(t, response)
			defer response.Body.Close()
			if test.allowed {
				require.NoError(t, err)
				require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
				return
			}
			require.ErrorIs(t, err, websocket.ErrBadHandshake)
			require.Equal(t, http.StatusForbidden, response.StatusCode)
		})
	}
}

func TestFactoryWebSocketRequiresFactoriesFeature(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, token := setupTestServer(r, t)

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, "ws-factory", "desc", "")
	require.NoError(t, err)
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	response := execRequest(server, requestParams{
		method:     http.MethodGet,
		path:       "/ws/factories/" + factory.ID.String() + "?organization_id=" + r.Organization.ID.String(),
		authCookie: token,
	})

	assert.Equal(t, http.StatusForbidden, response.Code)
}

func TestFactoryWebSocketRequiresExistingFactory(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, token := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	response := execRequest(server, requestParams{
		method:     http.MethodGet,
		path:       "/ws/factories/11111111-1111-1111-1111-111111111111?organization_id=" + r.Organization.ID.String(),
		authCookie: token,
	})

	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestFactoryWebSocketRejectsInvalidFactoryID(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, token := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	response := execRequest(server, requestParams{
		method:     http.MethodGet,
		path:       "/ws/factories/not-a-uuid?organization_id=" + r.Organization.ID.String(),
		authCookie: token,
	})

	assert.Equal(t, http.StatusBadRequest, response.Code)
}
