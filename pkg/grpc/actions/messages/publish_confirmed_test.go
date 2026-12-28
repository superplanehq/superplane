package messages

import (
	"testing"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
)

func TestPublishConfirmedRequiresRabbitMQRouting(t *testing.T) {
	url, err := config.RabbitMQURL()
	require.NoError(t, err)
	conn, err := amqp.Dial(url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	require.NoError(t, err)
	queue := "test-confirmed-publish-" + uuid.NewString()
	body := []byte("run failed")
	require.ErrorContains(t, publishConfirmedToQueue(queue, body), "could not route")

	_, err = ch.QueueDeclare(queue, false, true, true, false, nil)
	require.NoError(t, err)
	require.NoError(t, publishConfirmedToQueue(queue, body))
	delivery, ok, err := ch.Get(queue, true)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, body, delivery.Body)
}
