package messages

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/superplanehq/superplane/pkg/config"
)

// publishConfirmedToQueue waits for RabbitMQ to route and accept a persistent message.
func publishConfirmedToQueue(queue string, body []byte) error {
	url, err := config.RabbitMQURL()
	if err != nil {
		return err
	}

	deadline := time.Now().Add(5 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	connection, err := amqp.DialConfig(url, amqp.Config{
		Dial: func(network, address string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			// AMQP clears socket deadlines after the handshake. Close the socket
			// at the deadline to bound channel setup and publishing as well.
			context.AfterFunc(ctx, func() { _ = conn.Close() })
			return conn, nil
		},
	})
	if err != nil {
		return err
	}
	defer connection.CloseDeadline(deadline)

	channel, err := connection.Channel()
	if err != nil {
		return err
	}
	if err := channel.Confirm(false); err != nil {
		return err
	}
	returned := channel.NotifyReturn(make(chan amqp.Return, 1))
	confirmation, err := channel.PublishWithDeferredConfirmWithContext(ctx, "", queue, true, false, amqp.Publishing{
		Body:         body,
		DeliveryMode: amqp.Persistent,
	})
	if err != nil {
		return err
	}
	accepted, err := confirmation.WaitContext(ctx)
	if err != nil {
		return err
	}
	if !accepted {
		return errors.New("RabbitMQ did not confirm the notification")
	}

	// For a mandatory message, RabbitMQ sends any return before its positive confirmation.
	select {
	case reply, ok := <-returned:
		if ok {
			return fmt.Errorf("RabbitMQ could not route the notification: %s", reply.ReplyText)
		}
	default:
	}
	return nil
}
