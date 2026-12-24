package eventdistributer_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/public/ws"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"google.golang.org/protobuf/proto"
)

func TestFactoryWebsocketTopic_IsStable(t *testing.T) {
	assert.Equal(t, "factory:abc", eventdistributer.FactoryWebsocketTopic("abc"))
}

func TestHandleFactoryWorkOrderUpdated_RejectsMalformedPayload(t *testing.T) {
	hub := ws.NewHub()
	hub.Run()
	require.Error(t, eventdistributer.HandleFactoryWorkOrderUpdated([]byte("not protobuf"), hub))
}

func TestHandleFactoryWorkOrderUpdated_RejectsMissingFactoryID(t *testing.T) {
	hub := ws.NewHub()
	hub.Run()
	payload, err := proto.Marshal(&pb.FactoryWorkOrderUpdatedMessage{
		OrderId: "order-1",
		Reason:  "order.opened",
	})
	require.NoError(t, err)
	require.Error(t, eventdistributer.HandleFactoryWorkOrderUpdated(payload, hub))
}

func TestHandleFactoryWorkOrderUpdated_BroadcastsToTopicSubscribers(t *testing.T) {
	hub := ws.NewHub()
	hub.Run()

	factoryID := "11111111-1111-1111-1111-111111111111"
	orderID := "22222222-2222-2222-2222-222222222222"
	topic := eventdistributer.FactoryWebsocketTopic(factoryID)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		hub.NewClient(conn, topic)
	}))
	defer server.Close()

	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	wsURL := "ws://" + u.Host
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()

	require.Eventually(t, func() bool {
		return hub.WorkflowSubscriberCount(topic) == 1
	}, 2*time.Second, 5*time.Millisecond, "subscriber never registered on hub")

	var publicUpdates []string
	eventdistributer.SetPublicBoardBroadcaster(hub, func(_ *ws.Hub, factoryID string) {
		publicUpdates = append(publicUpdates, factoryID)
	})
	t.Cleanup(func() { eventdistributer.SetPublicBoardBroadcaster(nil, nil) })

	for _, update := range []struct {
		reason  string
		orderID string
	}{
		{reason: "order.opened", orderID: orderID},
		{reason: "configuration_source"},
	} {
		payload, err := proto.Marshal(&pb.FactoryWorkOrderUpdatedMessage{
			FactoryId: factoryID,
			OrderId:   update.orderID,
			Reason:    update.reason,
		})
		require.NoError(t, err)
		require.NoError(t, eventdistributer.HandleFactoryWorkOrderUpdated(payload, hub))

		require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
		_, data, err := conn.ReadMessage()
		require.NoError(t, err)

		var got struct {
			Event   string `json:"event"`
			Payload struct {
				FactoryID string `json:"factoryId"`
				OrderID   string `json:"orderId"`
				Reason    string `json:"reason"`
			} `json:"payload"`
		}
		require.NoError(t, json.Unmarshal(data, &got))
		assert.Equal(t, eventdistributer.WorkOrderUpdatedEvent, got.Event)
		assert.Equal(t, factoryID, got.Payload.FactoryID)
		assert.Equal(t, update.orderID, got.Payload.OrderID)
		assert.Equal(t, update.reason, got.Payload.Reason)
	}
	assert.Equal(t, []string{factoryID}, publicUpdates)
}
