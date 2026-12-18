package factories

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/renderedtext/go-tackle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestRetryIdleTaskChatWakesContinuesPublishesAndWaitsForANewMessage(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())

	brokenFactory, brokenOrder := taskChatFactoryOrder(t, r, "Broken canvas")
	brokenCanvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "other", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(brokenFactory).Update("assistant_canvas_id", brokenCanvas.ID).Error)
	brokenChat, err := models.EnsureTaskChat(db, brokenOrder)
	require.NoError(t, err)
	_, err = brokenChat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "First", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(brokenChat).Update("updated_at", time.Now().Add(-time.Hour)).Error)

	goodFactory, goodOrder := taskChatFactoryOrder(t, r, "No owner")
	subscription := true
	require.NoError(t, goodFactory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	goodChat, err := models.EnsureTaskChat(db, goodOrder)
	require.NoError(t, err)
	_, err = goodChat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Start", AuthorUserID: &r.User,
	})
	require.NoError(t, err)

	published := listenForWorkOrderUpdate(t, goodOrder.ID)
	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))

	select {
	case <-published:
	case <-time.After(3 * time.Second):
		t.Fatal("the idle wake did not publish the task update")
	}

	assert.Empty(t, taskChatNotices(t, db, brokenChat.ID))
	notices := taskChatNotices(t, db, goodChat.ID)
	require.Len(t, notices, 1)
	assert.Equal(t, "The assistant did not start. Assign one owner to this task.", notices[0].Text)

	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))
	assert.Len(t, taskChatNotices(t, db, goodChat.ID), 1)

	_, err = goodChat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Try again", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))
	assert.Len(t, taskChatNotices(t, db, goodChat.ID), 2)
}

func TestFailedWakeMovesTheChatBackInTheSweep(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, order := taskChatFactoryOrder(t, r, "Broken canvas")
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "other", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(factory).Update("assistant_canvas_id", canvas.ID).Error)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "First", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	stale := time.Now().Add(-2 * time.Hour)
	require.NoError(t, db.Model(chat).Update("updated_at", stale).Error)

	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))

	var moved models.TaskChat
	require.NoError(t, db.First(&moved, "id = ?", chat.ID).Error)
	assert.True(t, moved.UpdatedAt.After(stale.Add(time.Hour)))
	ids, err := models.IdleTaskChatsWithPendingMessages(db, 50)
	require.NoError(t, err)
	assert.Contains(t, ids, chat.ID)
}

func TestFailedWakeStopsAfterTwoAttempts(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Broken canvas")
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "other", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(factory).Update("assistant_canvas_id", canvas.ID).Error)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "First", AuthorUserID: &r.User,
	})
	require.NoError(t, err)

	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))
	ids, err := models.IdleTaskChatsWithPendingMessages(db, 50)
	require.NoError(t, err)
	assert.Contains(t, ids, chat.ID)

	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))
	ids, err = models.IdleTaskChatsWithPendingMessages(db, 50)
	require.NoError(t, err)
	assert.NotContains(t, ids, chat.ID)
	var message models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageUser).First(&message).Error)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(message.Data, &payload))
	assert.Equal(t, true, payload["wake_failed"])
	assert.Equal(t, float64(2), payload["wake_attempts"])
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, assistantRunFailedNotice).Count(&notices).Error)
	assert.Equal(t, int64(1), notices)
	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, assistantRunFailedNotice).Count(&notices).Error)
	assert.Equal(t, int64(1), notices)
}

func TestFailedWakeTouchDoesNotStopTheSweep(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	var chats []*models.TaskChat
	for _, title := range []string{"First broken canvas", "Second broken canvas"} {
		factory, order := taskChatFactoryOrder(t, r, title)
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: "other", Type: models.NodeTypeComponent,
		}}, nil)
		require.NoError(t, db.Model(factory).Update("assistant_canvas_id", canvas.ID).Error)
		chat, err := models.EnsureTaskChat(db, order)
		require.NoError(t, err)
		_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageUser, Text: "Wake both", AuthorUserID: &r.User,
		})
		require.NoError(t, err)
		chats = append(chats, chat)
	}
	stale := time.Now().Add(-2 * time.Hour)
	for _, chat := range chats {
		require.NoError(t, db.Model(chat).Update("updated_at", stale).Error)
	}
	const hook = "task-chat-fail-updated-at"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "task_chats" {
			_ = tx.AddError(errors.New("touch failed"))
		}
	}))
	t.Cleanup(func() { db.Callback().Update().Remove(hook) })

	require.NoError(t, RetryIdleTaskChatWakes(taskChatUserContext(t, r), taskChatDeps(r), db))

	var messages []models.TaskChatMessage
	require.NoError(t, db.Where("kind = ? AND text = ?", models.TaskChatMessageUser, "Wake both").Find(&messages).Error)
	require.Len(t, messages, 2)
	for _, message := range messages {
		var payload map[string]any
		require.NoError(t, json.Unmarshal(message.Data, &payload))
		assert.Equal(t, float64(1), payload["wake_attempts"])
	}
	for _, chat := range chats {
		var stored models.TaskChat
		require.NoError(t, db.First(&stored, "id = ?", chat.ID).Error)
		assert.True(t, stored.UpdatedAt.Before(time.Now().Add(-time.Hour)), "the failed touch leaves the old timestamp")
	}
}

func TestWakeReturnsTheChatUpdateError(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Archived update")
	order.State = models.FactoryWorkOrderStateClosed
	order.Result = models.FactoryWorkOrderResultArchived
	require.Error(t, order.TaskChatDiscussionAllowed(db))
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	tx := db.Begin()
	require.NoError(t, tx.Rollback().Error)

	_, err = wakeTaskChatAssistant(t.Context(), IntakeDependencies{}, tx, factory, order, chat)
	require.Error(t, err)
}

func taskChatNotices(t *testing.T, db *gorm.DB, chatID uuid.UUID) []models.TaskChatMessage {
	t.Helper()
	var messages []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chatID, models.TaskChatMessageNotice).Order("sequence ASC").Find(&messages).Error)
	return messages
}

func listenForWorkOrderUpdate(t *testing.T, orderID uuid.UUID) <-chan struct{} {
	t.Helper()
	amqpURL, err := config.RabbitMQURL()
	require.NoError(t, err)
	found := make(chan struct{}, 1)
	consumer := tackle.NewConsumer()
	go consumer.Start(&tackle.Options{
		URL:            amqpURL,
		RemoteExchange: messages.CanvasExchange,
		Service:        "task-chat-idle." + uuid.NewString(),
		RoutingKey:     messages.FactoryWorkOrderUpdatedRoutingKey,
	}, func(delivery tackle.Delivery) error {
		if bytes.Contains(delivery.Body(), []byte(orderID.String())) {
			select {
			case found <- struct{}{}:
			default:
			}
		}
		return nil
	})
	t.Cleanup(func() { consumer.Stop() })
	deadline := time.Now().Add(5 * time.Second)
	for consumer.State != tackle.StateListening {
		if time.Now().After(deadline) {
			t.Fatal("rabbit consumer did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return found
}
