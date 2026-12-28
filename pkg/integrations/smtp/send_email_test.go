package smtp

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__SendEmail__Setup(t *testing.T) {
	component := &SendEmail{}

	t.Run("invalid configuration -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Integration:   &contexts.IntegrationContext{},
			Metadata:      &contexts.MetadataContext{},
			Configuration: "invalid",
		})

		require.ErrorContains(t, err, "failed to decode configuration")
	})

	t.Run("missing to -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Integration: &contexts.IntegrationContext{},
			Metadata:    &contexts.MetadataContext{},
			Configuration: map[string]any{
				"subject": "Test Subject",
				"body":    "Test body",
			},
		})

		require.ErrorContains(t, err, "to is required")
	})

	t.Run("missing subject -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Integration: &contexts.IntegrationContext{},
			Metadata:    &contexts.MetadataContext{},
			Configuration: map[string]any{
				"to":   "test@example.com",
				"body": "Test body",
			},
		})

		require.ErrorContains(t, err, "subject is required")
	})

	t.Run("missing body -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Integration: &contexts.IntegrationContext{},
			Metadata:    &contexts.MetadataContext{},
			Configuration: map[string]any{
				"to":      "test@example.com",
				"subject": "Test Subject",
			},
		})

		require.ErrorContains(t, err, "body is required")
	})

	t.Run("invalid email in to -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Integration: &contexts.IntegrationContext{},
			Metadata:    &contexts.MetadataContext{},
			Configuration: map[string]any{
				"to":      "not-an-email",
				"subject": "Test Subject",
				"body":    "Test body",
			},
		})

		require.ErrorContains(t, err, "invalid 'to' email addresses")
	})

	t.Run("valid configuration -> stores metadata", func(t *testing.T) {
		metadata := &contexts.MetadataContext{}
		err := component.Setup(core.SetupContext{
			Integration: &contexts.IntegrationContext{},
			Metadata:    metadata,
			Configuration: map[string]any{
				"to":      "recipient@example.com",
				"subject": "Test Subject",
				"body":    "Hello, this is a test.",
			},
		})

		require.NoError(t, err)
		stored, ok := metadata.Metadata.(SendEmailMetadata)
		require.True(t, ok)
		assert.Equal(t, []string{"recipient@example.com"}, stored.To)
		assert.Equal(t, "Test Subject", stored.Subject)
	})

	t.Run("valid configuration with multiple recipients -> stores all", func(t *testing.T) {
		metadata := &contexts.MetadataContext{}
		err := component.Setup(core.SetupContext{
			Integration: &contexts.IntegrationContext{},
			Metadata:    metadata,
			Configuration: map[string]any{
				"to":      "a@example.com, b@example.com, c@example.com",
				"subject": "Test Subject",
				"body":    "<p>Hello</p>",
				"isHTML":  true,
			},
		})

		require.NoError(t, err)
		stored := metadata.Metadata.(SendEmailMetadata)
		assert.Equal(t, []string{"a@example.com", "b@example.com", "c@example.com"}, stored.To)
	})
}

func Test__SendEmail__Execute(t *testing.T) {
	component := &SendEmail{}

	t.Run("missing to -> error", func(t *testing.T) {
		err := component.Execute(core.ExecutionContext{
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"host":      "smtp.example.com",
					"port":      "587",
					"fromEmail": "sender@example.com",
				},
			},
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			Configuration: map[string]any{
				"subject": "Test",
				"body":    "Body",
			},
		})

		require.ErrorContains(t, err, "to is required")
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

		err := component.Execute(core.ExecutionContext{
			DialTCP:        func(context.Context, string) (net.Conn, error) { return nil, connectionErr },
			Integration:    integrationCtx,
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			Configuration: map[string]any{
				"to":      "recipient@example.com",
				"subject": "Test",
				"body":    "Body",
			},
		})

		require.ErrorIs(t, err, connectionErr)
	})
}
