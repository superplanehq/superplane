package eventdistributer_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	_ "github.com/superplanehq/superplane/pkg/integrations/grafana"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/public/ws"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
)

func TestHandleCanvasExecutionUsesHistoricalConfigurationSchema(t *testing.T) {
	r := support.Setup(t)
	const impl = "grafana.createHttpSyntheticCheck"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "check", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: impl}}),
	}}, nil)
	db := database.DB(t.Context())
	root := support.EmitCanvasEventForNode(t, canvas.ID, "check", "default", nil)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	version.ID = uuid.New()
	version.Nodes[0].Ref.Component.Name = "noop"
	require.NoError(t, db.Create(version).Error)
	require.NoError(t, db.Model(canvas).Update("live_version_id", version.ID).Error)

	hub := ws.NewHub()
	hub.Run()
	conn := subscribe(t, hub, canvas.ID.String())
	for _, frozen := range []string{"", "unavailable-provider"} {
		execution := support.CreateCanvasNodeExecution(t, canvas.ID, "check", root.ID, root.ID)
		const password = "dummy-historical-password"
		require.NoError(t, db.Model(execution).Updates(map[string]any{
			"configuration": datatypes.NewJSONType(map[string]any{"request": map[string]any{
				"basicAuth": map[string]any{"username": "ordinary-username", "password": password},
			}}),
			"metadata":       datatypes.NewJSONType(map[string]any{models.CanvasNodeExecutionFrozenComponentKey: frozen}),
			"result_message": "provider error: " + password,
		}).Error)
		message, err := proto.Marshal(&pb.CanvasNodeExecutionMessage{Id: execution.ID.String(), CanvasId: canvas.ID.String()})
		require.NoError(t, err)
		require.NoError(t, eventdistributer.HandleCanvasExecution(message, hub, r.Registry))
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
		_, data, err := conn.ReadMessage()
		require.NoError(t, err)
		assert.NotContains(t, string(data), password)
		if frozen == "" {
			assert.Contains(t, string(data), "ordinary-username")
		} else {
			assert.NotContains(t, string(data), `"configuration"`)
		}
	}
}

func TestHandleCanvasExecution_BroadcastsFactoryStageRunWhenStepStarts(t *testing.T) {
	r := support.Setup(t)
	canvas, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "trigger", Type: models.NodeTypeTrigger},
		{NodeID: "step", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}})},
	}, nil)
	factoryID := uuid.NewString()
	version, err := models.FindLiveCanvasVersionInTransaction(database.Conn(), canvas.ID)
	require.NoError(t, err)
	now := time.Now()
	context := datatypes.NewJSONType(models.FactoryRunContext{FactoryID: factoryID, StageKey: "backlog"})
	run := models.CanvasRun{ID: uuid.New(), WorkflowID: canvas.ID, NodeID: "trigger", VersionID: version.ID, State: models.CanvasRunStateStarted, FactoryContext: &context, CreatedAt: &now, UpdatedAt: &now}
	require.NoError(t, database.Conn().Create(&run).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, nodes[1].NodeID, event.ID, event.ID)
	require.NoError(t, database.Conn().Model(execution).Updates(map[string]any{"run_id": run.ID, "state": models.CanvasNodeExecutionStateStarted}).Error)

	hub := ws.NewHub()
	hub.Run()
	topic := eventdistributer.FactoryWebsocketTopic(factoryID)
	conn := subscribe(t, hub, topic)

	message, err := proto.Marshal(&pb.CanvasNodeExecutionMessage{Id: execution.ID.String(), CanvasId: canvas.ID.String()})
	require.NoError(t, err)
	require.NoError(t, eventdistributer.HandleCanvasExecution(message, hub, r.Registry))

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, data, err := conn.ReadMessage()
	require.NoError(t, err)
	var got struct {
		Event   string            `json:"event"`
		Payload map[string]string `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, "factory_stage_run_updated", got.Event)
	assert.Equal(t, run.ID.String(), got.Payload["runId"])
}

func subscribe(t *testing.T, hub *ws.Hub, topic string) *websocket.Conn {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		hub.NewClient(conn, topic)
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.Eventually(t, func() bool { return hub.WorkflowSubscriberCount(topic) == 1 }, 2*time.Second, 5*time.Millisecond)
	return conn
}
