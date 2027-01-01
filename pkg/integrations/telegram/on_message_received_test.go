package telegram

import (
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__OnMessageReceived__Setup(t *testing.T) {
	trigger := &OnMessageReceived{}

	t.Run("subscribes to integration messages", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{}
		metadata := &contexts.MetadataContext{}

		err := trigger.Setup(core.TriggerContext{
			Integration:   integrationCtx,
			Metadata:      metadata,
			Configuration: map[string]any{},
		})

		require.NoError(t, err)
		require.Len(t, integrationCtx.Subscriptions, 1)

		stored, ok := metadata.Metadata.(OnMessageReceivedMetadata)
		require.True(t, ok)
		require.NotNil(t, stored.SubscriptionID)
		assert.Equal(t, integrationCtx.Subscriptions[0].ID.String(), *stored.SubscriptionID)
	})

	t.Run("existing subscription is reused", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{}
		subscriptionID := "existing-subscription"
		metadata := &contexts.MetadataContext{
			Metadata: OnMessageReceivedMetadata{SubscriptionID: &subscriptionID},
		}

		err := trigger.Setup(core.TriggerContext{
			Integration:   integrationCtx,
			Metadata:      metadata,
			Configuration: map[string]any{},
		})

		require.NoError(t, err)
		assert.Empty(t, integrationCtx.Subscriptions)
	})
}

func Test__OnMessageReceived__OnIntegrationMessage(t *testing.T) {
	trigger := &OnMessageReceived{}
	message := map[string]any{
		"messageId":       int64(42),
		"chatId":          int64(-1001234567890),
		"chatType":        "supergroup",
		"chatTitle":       "Ops",
		"senderId":        int64(555000111),
		"senderFirstName": "Iago",
		"senderUsername":  "iago",
		"text":            "/task deploy staging",
		"timestamp":       int64(1767243600),
	}

	deliver := func(configuration map[string]any, message any) *contexts.EventContext {
		eventsCtx := &contexts.EventContext{}

		err := trigger.OnIntegrationMessage(core.IntegrationMessageContext{
			Logger:        logrus.NewEntry(logrus.New()),
			Events:        eventsCtx,
			Message:       message,
			Configuration: configuration,
		})

		require.NoError(t, err)
		return eventsCtx
	}

	t.Run("without filters -> emits", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{}, message)

		require.Equal(t, 1, eventsCtx.Count())
		assert.Equal(t, MessageReceivedPayloadType, eventsCtx.Payloads[0].Type)
		assert.Equal(t, message, eventsCtx.Payloads[0].Data)
	})

	t.Run("matching chat id filter -> emits", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{"chatId": "-1001234567890"}, message)

		require.Equal(t, 1, eventsCtx.Count())
	})

	t.Run("non-matching chat id filter -> skipped", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{"chatId": "555000111"}, message)

		assert.Equal(t, 0, eventsCtx.Count())
	})

	t.Run("matching text prefix filter -> emits", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{"textPrefix": "/task"}, message)

		require.Equal(t, 1, eventsCtx.Count())
	})

	t.Run("non-matching text prefix filter -> skipped", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{"textPrefix": "/deploy"}, message)

		assert.Equal(t, 0, eventsCtx.Count())
	})

	t.Run("combined filters must both match", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{
			"chatId":     "-1001234567890",
			"textPrefix": "/task",
		}, message)

		require.Equal(t, 1, eventsCtx.Count())

		eventsCtx = deliver(map[string]any{
			"chatId":     "-1001234567890",
			"textPrefix": "/deploy",
		}, message)

		assert.Equal(t, 0, eventsCtx.Count())
	})

	t.Run("non-map message -> skipped", func(t *testing.T) {
		eventsCtx := deliver(map[string]any{}, "not-a-map")

		assert.Equal(t, 0, eventsCtx.Count())
	})
}
