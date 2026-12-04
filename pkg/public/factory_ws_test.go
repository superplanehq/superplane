package public

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
)

func TestFactoryWebSocketSubscriptionPermissions(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	server.WebsocketHub().Run()
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "subscription factory", "", "")
	require.NoError(t, err)
	factoryID := factory.ID.String()
	topic := eventdistributer.FactoryWebsocketTopic(factoryID)
	path := "/ws/factories/" + factoryID
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	_, keyToken := newWebSocketCanvasKey(t, r, canvas.ID.String())
	canvasReader, _ := newWebSocketReader(t, r, "canvases")
	orderReader, _ := newWebSocketReader(t, r, "work_orders")

	for _, tc := range []struct{ name, token string }{
		{"canvas-restricted key", keyToken},
		{"canvas-only JWT", signWebSocketToken(t, server, r.User, r.Organization.ID, "canvases:read:"+canvas.ID.String())},
		{"JWT without work order read", signWebSocketToken(t, server, r.User, r.Organization.ID, "canvases:read")},
		{"JWT with resource-specific canvas read", signWebSocketToken(t, server, r.User, r.Organization.ID, "work_orders:read", "canvases:read:"+canvas.ID.String())},
		{"principal without work order read", signWebSocketToken(t, server, canvasReader.ID, r.Organization.ID, "work_orders:read", "canvases:read")},
		{"principal without canvas read", signWebSocketToken(t, server, orderReader.ID, r.Organization.ID, "work_orders:read", "canvases:read")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertWebSocketDenied(t, server, httpServer.URL, path, topic, tc.token, http.StatusForbidden)
		})
	}

	token := signWebSocketToken(t, server, r.User, r.Organization.ID, "work_orders:read", "canvases:read")
	t.Run("cross-organization factory", func(t *testing.T) {
		otherOrg := support.CreateOrganization(t, r, r.User)
		otherFactory, err := models.CreateFactory(database.DB(t.Context()), otherOrg.ID, "other factory", "", "")
		require.NoError(t, err)
		id := otherFactory.ID.String()
		assertWebSocketDenied(t, server, httpServer.URL, "/ws/factories/"+id, eventdistributer.FactoryWebsocketTopic(id), token, http.StatusNotFound)
	})

	t.Run("authorized JWT receives work order updates", func(t *testing.T) {
		conn := subscribeWebSocket(t, server, httpServer.URL, path, topic, token)
		message, err := proto.Marshal(&pb.FactoryWorkOrderUpdatedMessage{
			FactoryId: factoryID, OrderId: "synthetic-order", Reason: "order.opened",
		})
		require.NoError(t, err)
		require.NoError(t, eventdistributer.HandleFactoryWorkOrderUpdated(message, server.WebsocketHub()))

		var received struct {
			Event   string            `json:"event"`
			Payload map[string]string `json:"payload"`
		}
		require.NoError(t, conn.ReadJSON(&received))
		assert.Equal(t, eventdistributer.WorkOrderUpdatedEvent, received.Event)
		assert.Equal(t, "synthetic-order", received.Payload["orderId"])
		assert.Equal(t, "order.opened", received.Payload["reason"])
	})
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
