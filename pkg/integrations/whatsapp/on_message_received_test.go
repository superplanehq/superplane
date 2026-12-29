package whatsapp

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
	eventsCtx := &contexts.EventContext{}
	message := map[string]any{
		"id":        "wamid.123",
		"from":      "15557654321",
		"type":      "text",
		"text":      "Hello",
		"timestamp": "1700000000",
	}

	err := trigger.OnIntegrationMessage(core.IntegrationMessageContext{
		Logger:        logrus.NewEntry(logrus.New()),
		Events:        eventsCtx,
		Message:       message,
		Configuration: map[string]any{},
	})

	require.NoError(t, err)
	require.Equal(t, 1, eventsCtx.Count())
	assert.Equal(t, MessageReceivedPayloadType, eventsCtx.Payloads[0].Type)
	assert.Equal(t, message, eventsCtx.Payloads[0].Data)
}
