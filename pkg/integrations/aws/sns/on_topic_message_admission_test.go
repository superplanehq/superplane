package sns

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestTopicNotificationAdmissionWithEventContext(t *testing.T) {
	r := support.SetupWithOptions(t, support.SetupOptions{})
	db := database.DB(t.Context())
	ref := datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: (&OnTopicMessage{}).Name()}})
	canvas, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "first", Type: models.NodeTypeTrigger, Ref: ref},
		{NodeID: "second", Type: models.NodeTypeTrigger, Ref: ref},
	}, nil)
	key, certPEM := createTestSigningCert(t)
	now := time.Now().UTC()
	notification := func(messageID string, timestamp time.Time) []byte {
		return testMessageBody(t, signedTestNotification(t, key, messageID, timestamp.Format(time.RFC3339Nano)))
	}
	var callbacks atomic.Int64
	deliver := func(node *models.CanvasNode, body []byte) (int, error) {
		events := workercontexts.NewEventContext(db, node, nil, func([]models.CanvasEvent) {
			callbacks.Add(1)
		})
		return deliverTestNotification(body, certPEM, events)
	}
	assertAdmitted := func(want int64) {
		t.Helper()
		for _, model := range []any{&models.CanvasEvent{}, &models.CanvasRun{}} {
			var count int64
			require.NoError(t, db.Model(model).Where("workflow_id = ?", canvas.ID).Count(&count).Error)
			assert.Equal(t, want, count, "%T count", model)
		}
		assert.Equal(t, want, callbacks.Load(), "event-created callback count")
	}
	accept := func(node *models.CanvasNode, body []byte) {
		t.Helper()
		status, err := deliver(node, body)
		assert.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
	}

	status, err := deliver(&nodes[0], notification("msg-123", now.Add(-91*time.Minute)))
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, status)
	assertAdmitted(0)

	current := notification("msg-123", now)
	accept(&nodes[0], current)
	assertAdmitted(1)
	accept(&nodes[0], current)
	assertAdmitted(1)

	// Race the initial deliveries of a distinct notification, before it has an event.
	distinct := notification("msg-456", now)
	var retries sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		retries.Go(func() {
			<-start
			accept(&nodes[0], distinct)
		})
	}
	close(start)
	retries.Wait()
	assertAdmitted(2)
	accept(&nodes[0], current)
	assertAdmitted(2)

	accept(&nodes[1], current)
	assertAdmitted(3)

	retry := notification("msg-789", now)
	t.Run("failed write leaves no event or run", func(t *testing.T) {
		writeFailure := errors.New("test event write failure")
		creates := db.Callback().Create()
		const callback = "test:sns_event_write_failure"
		require.NoError(t, creates.After("gorm:create").Before("gorm:commit_or_rollback_transaction").Register(callback, func(tx *gorm.DB) {
			if event, ok := tx.Statement.Dest.(*models.CanvasEvent); ok && event.WorkflowID == canvas.ID {
				tx.AddError(writeFailure)
			}
		}))
		t.Cleanup(func() { require.NoError(t, creates.Remove(callback)) })

		status, err := deliver(&nodes[0], retry)
		require.ErrorIs(t, err, writeFailure)
		require.Equal(t, http.StatusInternalServerError, status)
	})
	assertAdmitted(3)
	accept(&nodes[0], retry)
	assertAdmitted(4)
	accept(&nodes[0], retry)
	assertAdmitted(4)
}
