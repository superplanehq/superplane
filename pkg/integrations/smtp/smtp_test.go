package smtp

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__SMTP__Sync(t *testing.T) {
	app := &SMTP{}

	t.Run("missing host -> error", func(t *testing.T) {
		err := app.Sync(core.SyncContext{
			Configuration: map[string]any{
				"port":      "587",
				"fromEmail": "sender@example.com",
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{},
			},
		})

		require.ErrorContains(t, err, "host is required")
	})

	t.Run("invalid port -> error", func(t *testing.T) {
		err := app.Sync(core.SyncContext{
			Configuration: map[string]any{
				"host":      "smtp.example.com",
				"port":      "0",
				"fromEmail": "sender@example.com",
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{},
			},
		})

		require.ErrorContains(t, err, "port must be a number between 1 and 65535")
	})

	t.Run("missing fromEmail -> error", func(t *testing.T) {
		err := app.Sync(core.SyncContext{
			Configuration: map[string]any{
				"host": "smtp.example.com",
				"port": "587",
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{},
			},
		})

		require.ErrorContains(t, err, "fromEmail is required")
	})

	t.Run("SMTP connection failure -> returns error", func(t *testing.T) {
		connectionErr := errors.New("connection refused")
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"host":      "smtp.example.com",
				"port":      "587",
				"fromEmail": "sender@example.com",
				"useTLS":    "false",
			},
		}

		err := app.Sync(core.SyncContext{
			Context: t.Context(),
			DialTCP: func(context.Context, string) (net.Conn, error) { return nil, connectionErr },
			Configuration: map[string]any{
				"host":      "smtp.example.com",
				"port":      "587",
				"fromEmail": "sender@example.com",
				"useTLS":    false,
			},
			Integration: integrationCtx,
		})

		require.ErrorContains(t, err, "SMTP connection test failed")
		require.ErrorIs(t, err, connectionErr)
	})
}
