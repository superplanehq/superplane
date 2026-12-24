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
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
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
	for _, resource := range []string{"factories", "work_orders"} {
		require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
			Name: resource + "-only", DomainType: models.DomainTypeOrganization,
			Permissions: []*authorization.Permission{{Resource: resource, Action: "read"}},
		}))
	}
	scopedToken := func(scopes ...string) string {
		token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(), OrgID: orgID, Purpose: "factory-read-test", Scopes: scopes,
		}, time.Hour)
		require.NoError(t, err)
		return token
	}

	factoryReadKey := apiKeyToken("factories-only", nil)
	for _, test := range []struct {
		name              string
		token             string
		allowed           bool
		configurationOnly bool
	}{
		{name: "authorized browser session", allowed: true},
		{name: "authorized API key", token: apiKeyToken(models.RoleOrgOperator, nil), allowed: true},
		{name: "API key without work order read", token: factoryReadKey},
		{name: "API key without factory read", token: apiKeyToken("work_orders-only", nil)},
		{name: "canvas-restricted API key", token: apiKeyToken(models.RoleOrgAdmin, []string{canvas.ID.String()})},
		{name: "scoped token with both read permissions", token: scopedToken("factories:read", "work_orders:read"), allowed: true},
		{name: "scoped token without work order read", token: scopedToken("factories:read")},
		{name: "scoped token without factory read", token: scopedToken("work_orders:read")},
		{name: "configuration stream with factory read role", token: factoryReadKey, allowed: true, configurationOnly: true},
		{name: "configuration stream with factory read scope", token: scopedToken("factories:read"), allowed: true, configurationOnly: true},
		{name: "configuration stream without factory read", token: scopedToken("work_orders:read"), configurationOnly: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			headers := http.Header{}
			if test.token == "" {
				headers.Set("Cookie", (&http.Cookie{Name: "account_token", Value: cookie}).String())
			} else {
				headers.Set("Authorization", "Bearer "+test.token)
			}
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/factories/" + factory.ID.String() + "?organization_id=" + orgID
			if test.configurationOnly {
				url += "&stream=configuration"
			}
			conn, response, err := websocket.DefaultDialer.Dial(url, headers)
			if conn != nil {
				defer conn.Close()
			}
			require.NotNil(t, response)
			defer response.Body.Close()
			if test.allowed {
				require.NoError(t, err)
				require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
				if test.configurationOnly && test.token == factoryReadKey {
					hub := server.WebsocketHub()
					require.Eventually(t, func() bool {
						return hub.WorkflowSubscriberCount(eventdistributer.FactoryConfigurationWebsocketTopic(factory.ID.String())) > 0
					}, 2*time.Second, 5*time.Millisecond)
					require.NoError(t, eventdistributer.BroadcastFactoryWorkOrderUpdated(hub, &pb.FactoryWorkOrderUpdatedMessage{
						FactoryId: factory.ID.String(), OrderId: "order-1", Reason: "order.opened",
					}))
					require.NoError(t, eventdistributer.BroadcastFactoryWorkOrderUpdated(hub, &pb.FactoryWorkOrderUpdatedMessage{
						FactoryId: factory.ID.String(), Reason: messages.FactoryConfigurationSourceReason,
					}))
					require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
					_, payload, err := conn.ReadMessage()
					require.NoError(t, err)
					require.JSONEq(t, `{"event":"work_order_updated","payload":{"factoryId":"`+factory.ID.String()+`","reason":"configuration_source"}}`, string(payload))
				}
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
