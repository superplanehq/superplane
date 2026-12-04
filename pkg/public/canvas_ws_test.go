package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
)

func TestCanvasWebSocketSubscriptionPermissions(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	server.WebsocketHub().Run()
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	const trigger = "trigger"
	nodes := []models.CanvasNode{{NodeID: trigger, Type: models.NodeTypeTrigger}}
	canvasA, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nodes, nil)
	canvasB, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nodes, nil)
	a, b := canvasA.ID.String(), canvasB.ID.String()
	key, keyToken := newWebSocketCanvasKey(t, r, a)

	t.Run("REST event reads honor the key restriction", func(t *testing.T) {
		oidc := support.NewOIDCProvider()
		gateway, err := NewServer(r.Encryptor, r.Registry, server.jwt, oidc, "", "", "", "test", "/app/templates", r.AuthService, false, nil)
		require.NoError(t, err)
		registerTestGRPCGateway(t, gateway, r.AuthService, r.Registry, r.Encryptor, oidc)
		for _, tc := range []struct {
			canvas string
			status int
		}{{a, http.StatusOK}, {b, http.StatusNotFound}} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/canvases/"+tc.canvas+"/nodes/"+trigger+"/events", nil)
			req.Header.Set("Authorization", "Bearer "+keyToken)
			res := httptest.NewRecorder()
			gateway.Router.ServeHTTP(res, req)
			assert.Equal(t, tc.status, res.Code, res.Body.String())
		}
	})

	for _, tc := range []struct{ name, canvas, token string }{
		{"canvas-restricted key", b, keyToken},
		{"canvas-restricted JWT", b, signWebSocketToken(t, server, r.User, r.Organization.ID, "canvases:read:"+a)},
		{"JWT without read", a, signWebSocketToken(t, server, r.User, r.Organization.ID, "canvases:update:"+a)},
		{"JWT cannot broaden key", b, signWebSocketToken(t, server, key.ID, r.Organization.ID, "canvases:read")},
		{"key cannot broaden JWT", a, signWebSocketToken(t, server, key.ID, r.Organization.ID, "canvases:read:"+b)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertWebSocketDenied(t, server, httpServer.URL, "/ws/"+tc.canvas, tc.canvas, tc.token, http.StatusForbidden)
		})
	}

	t.Run("current role must allow read", func(t *testing.T) {
		user, role := newWebSocketReader(t, r, "canvases", "work_orders")
		token := signWebSocketToken(t, server, user.ID, r.Organization.ID, "canvases:read:"+a)
		t.Run("allowed before permission removal", func(t *testing.T) {
			subscribeWebSocket(t, server, httpServer.URL, "/ws/"+a, a, token)
		})
		require.Eventually(t, func() bool { return server.WebsocketHub().WorkflowSubscriberCount(a) == 0 }, 2*time.Second, 5*time.Millisecond)
		role.Permissions = []*authorization.Permission{{Resource: "work_orders", Action: "read"}}
		require.NoError(t, r.AuthService.UpdateCustomRole(r.Organization.ID.String(), role))
		assertWebSocketDenied(t, server, httpServer.URL, "/ws/"+a, a, token, http.StatusForbidden)
	})

	t.Run("missing and cross-organization canvases", func(t *testing.T) {
		otherOrg := support.CreateOrganization(t, r, r.User)
		otherCanvas, _ := support.CreateCanvas(t, otherOrg.ID, r.User, nil, nil)
		for _, id := range []string{"invalid", uuid.NewString(), otherCanvas.ID.String()} {
			assertWebSocketDenied(t, server, httpServer.URL, "/ws/"+id, id, keyToken, http.StatusNotFound)
		}
	})

	t.Run("authorized key receives stored event data", func(t *testing.T) {
		conn := subscribeWebSocket(t, server, httpServer.URL, "/ws/"+a, a, keyToken)
		event := support.EmitCanvasEventForNodeWithData(t, canvasA.ID, trigger, "default", nil, map[string]any{"message": "dummy canvas event"})
		message, err := proto.Marshal(&pb.CanvasNodeEventMessage{CanvasId: a, Id: event.ID.String()})
		require.NoError(t, err)
		require.NoError(t, eventdistributer.HandleCanvasEventCreated(message, server.WebsocketHub()))

		var received struct {
			Event   string `json:"event"`
			Payload struct {
				ID   string            `json:"id"`
				Data map[string]string `json:"data"`
			} `json:"payload"`
		}
		require.NoError(t, conn.ReadJSON(&received))
		assert.Equal(t, "event_created", received.Event)
		assert.Equal(t, event.ID.String(), received.Payload.ID)
		assert.Equal(t, "dummy canvas event", received.Payload.Data["message"])
	})
}

func newWebSocketCanvasKey(t *testing.T, r *support.ResourceRegistry, canvasID string) (*models.User, string) {
	t.Helper()
	key, err := models.CreateAPIKey(database.DB(t.Context()), r.Organization.ID, "subscription key", nil, r.User, nil, []string{canvasID})
	require.NoError(t, err)
	token, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, key.UpdateTokenHash(crypto.HashToken(token)))
	require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgAdmin, r.Organization.ID.String(), models.DomainTypeOrganization))
	return key, token
}

func newWebSocketReader(t *testing.T, r *support.ResourceRegistry, resources ...string) (*models.User, *authorization.RoleDefinition) {
	t.Helper()
	name := support.RandomName("subscription-reader")
	account, err := models.CreateAccount(name, name+"@test.com")
	require.NoError(t, err)
	user, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	role := &authorization.RoleDefinition{Name: name, DisplayName: name, DomainType: models.DomainTypeOrganization}
	for _, resource := range resources {
		role.Permissions = append(role.Permissions, &authorization.Permission{Resource: resource, Action: "read"})
	}
	require.NoError(t, r.AuthService.CreateCustomRole(r.Organization.ID.String(), role))
	require.NoError(t, r.AuthService.AssignRole(user.ID.String(), role.Name, r.Organization.ID.String(), models.DomainTypeOrganization))
	return user, role
}

func signWebSocketToken(t *testing.T, server *Server, user, org uuid.UUID, scopes ...string) string {
	t.Helper()
	token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: user.String(), OrgID: org.String(), Purpose: "subscription test", Scopes: scopes,
	}, time.Hour)
	require.NoError(t, err)
	return token
}

func dialTestWebSocket(t *testing.T, baseURL, path, token string, headers http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	if headers == nil {
		headers = make(http.Header)
	}
	headers.Set("Authorization", "Bearer "+token)
	dialer := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(baseURL, "http")+path, headers)
	if conn != nil {
		t.Cleanup(func() { conn.Close() })
	}
	if response != nil {
		t.Cleanup(func() { response.Body.Close() })
	}
	return conn, response, err
}

func assertWebSocketDenied(t *testing.T, server *Server, baseURL, path, topic, token string, status int) {
	t.Helper()
	// Client headers cannot expand authenticated permissions.
	const forgedScopes = `["canvases:read","work_orders:read"]`
	_, response, err := dialTestWebSocket(t, baseURL, path, token, http.Header{
		"X-Token-Scopes":               {forgedScopes},
		"Grpc-Metadata-X-Token-Scopes": {forgedScopes},
	})
	require.NotNil(t, response)
	assert.Equal(t, status, response.StatusCode)
	assert.ErrorIs(t, err, websocket.ErrBadHandshake)
	assert.Zero(t, server.WebsocketHub().WorkflowSubscriberCount(topic))
}

func subscribeWebSocket(t *testing.T, server *Server, baseURL, path, topic, token string) *websocket.Conn {
	t.Helper()
	conn, response, err := dialTestWebSocket(t, baseURL, path, token, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
	require.Eventually(t, func() bool { return server.WebsocketHub().WorkflowSubscriberCount(topic) == 1 }, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	return conn
}
