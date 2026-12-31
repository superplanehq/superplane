package googlechat

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

const testWebhookURL = "https://chat.googleapis.com/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token"

func Test__GoogleChat__Sync(t *testing.T) {
	g := &GoogleChat{}

	t.Run("missing webhook url -> error", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{},
		}

		err := g.Sync(core.SyncContext{
			Configuration: map[string]any{},
			Integration:   integrationCtx,
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "webhookUrl is required")
		assert.NotEqual(t, "ready", integrationCtx.State)
	})

	t.Run("non-google-chat url -> error", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"webhookUrl": "https://example.com/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token"},
		}

		err := g.Sync(core.SyncContext{
			Configuration: map[string]any{"webhookUrl": "https://example.com/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token"},
			Integration:   integrationCtx,
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "webhookUrl must be a Google Chat webhook URL")
		assert.NotContains(t, err.Error(), "secret-key")
		assert.NotContains(t, err.Error(), "secret-token")
	})

	t.Run("valid webhook url -> ready", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"webhookUrl": testWebhookURL},
		}

		err := g.Sync(core.SyncContext{
			Configuration: map[string]any{"webhookUrl": testWebhookURL},
			Integration:   integrationCtx,
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", integrationCtx.State)
	})
}

func Test__GoogleChat__Actions(t *testing.T) {
	g := &GoogleChat{}

	componentNames := []string{}
	for _, action := range g.Actions() {
		componentNames = append(componentNames, action.Name())
	}

	assert.Equal(t, []string{"googlechat.sendMessage"}, componentNames)
	assert.Empty(t, g.Triggers())
}
