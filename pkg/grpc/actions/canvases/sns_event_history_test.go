package canvases

import (
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestHistoricalSNSCanvasEvents(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	const triggerID, componentID = "trigger", "component"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{
			NodeID: triggerID,
			Name:   triggerID,
			Type:   models.NodeTypeTrigger,
			Ref:    datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "start"}}),
		},
		{
			NodeID: componentID,
			Name:   componentID,
			Type:   models.NodeTypeComponent,
			Ref:    datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}}),
		},
	}, nil)

	now := time.Now().UTC().Format(time.RFC3339Nano)
	notification := map[string]any{
		"Type":      "Notification",
		"MessageId": "message-123",
		"TopicArn":  "arn:aws:sns:us-east-1:123456789012:orders",
		"Subject":   "Order created",
		"Message":   `{"orderId":"123"}`,
		"Timestamp": now,
		"MessageAttributes": map[string]any{
			"Token": map[string]any{"Type": "String", "Value": "ordinary routing attribute"},
		},
	}
	cleanEvent := map[string]any{"type": "aws.sns.topic.message", "timestamp": now, "data": notification}
	legacyNotification := maps.Clone(notification)
	legacyNotification["UnsubscribeURL"] = "https://example.invalid/dummy-unsubscribe"
	legacyNotification["SubscribeURL"] = "https://example.invalid/dummy-subscribe"
	legacyNotification["Token"] = "dummy-token"
	legacyNotification["Signature"] = "dummy-signature"
	legacyEvent := maps.Clone(cleanEvent)
	legacyEvent["data"] = legacyNotification
	otherEvent := map[string]any{
		"type": "other.notification",
		"data": map[string]any{"UnsubscribeURL": "https://example.invalid/other-provider"},
	}

	root := support.EmitCanvasEventForNodeWithData(t, canvas.ID, triggerID, "default", nil, legacyEvent)
	other := support.EmitCanvasEventForNodeWithData(t, canvas.ID, triggerID, "default", nil, otherEvent)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, componentID, root.ID, root.ID)
	support.EmitCanvasEventForNodeWithData(t, canvas.ID, componentID, "default", &execution.ID, legacyEvent)
	support.CreateQueueItem(t, canvas.ID, componentID, root.ID, root.ID)

	t.Run("event list", func(t *testing.T) {
		response, err := ListNodeEvents(ctx, db, canvas, triggerID, 10, nil)
		require.NoError(t, err)
		require.Len(t, response.Events, 2)
		byID := map[string]any{}
		for _, event := range response.Events {
			byID[event.Id] = event.Data.AsMap()
		}
		assert.Equal(t, cleanEvent, byID[root.ID.String()])
		assert.Equal(t, otherEvent, byID[other.ID.String()])
	})

	t.Run("execution root and outputs", func(t *testing.T) {
		response, err := ListNodeExecutions(ctx, db, canvas, componentID, nil, nil, 10, nil)
		require.NoError(t, err)
		require.Len(t, response.Executions, 1)
		assert.Equal(t, cleanEvent, response.Executions[0].GetRootEvent().GetData().AsMap())
		assert.Equal(t, map[string]any{"default": []any{cleanEvent}}, response.Executions[0].GetOutputs().AsMap())
	})

	t.Run("queue input", func(t *testing.T) {
		response, err := ListNodeQueueItems(ctx, db, canvas, componentID, 10, nil)
		require.NoError(t, err)
		require.Len(t, response.Items, 1)
		assert.Equal(t, cleanEvent, response.Items[0].GetInput().AsMap())
		assert.Equal(t, cleanEvent, response.Items[0].GetRootEvent().GetData().AsMap())
	})

	t.Run("replay", func(t *testing.T) {
		response, err := ReemitTriggerEvent(ctx, db, canvas, triggerID, root.ID)
		require.NoError(t, err)
		replayedID, err := uuid.Parse(response.EventId)
		require.NoError(t, err)
		require.NotEqual(t, root.ID, replayedID)
		replayed, err := models.FindCanvasEventForCanvas(db, canvas.ID, replayedID)
		require.NoError(t, err)
		assert.Equal(t, cleanEvent, replayed.Data.Data())
		original, err := models.FindCanvasEventForCanvas(db, canvas.ID, root.ID)
		require.NoError(t, err)
		assert.Equal(t, legacyEvent, original.Data.Data())
	})
}
