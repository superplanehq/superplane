package telegram

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__Telegram__Sync(t *testing.T) {
	integration := &Telegram{}

	t.Run("missing bot token -> error", func(t *testing.T) {
		err := integration.Sync(core.SyncContext{
			Configuration: map[string]any{"botToken": "  "},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{"botToken": "  "},
			},
		})

		require.ErrorContains(t, err, "botToken is required")
	})

	t.Run("transport failure omits the bot token from the error", func(t *testing.T) {
		const token = "test-bot-token"
		cfg := map[string]any{"botToken": token}
		err := integration.Sync(core.SyncContext{
			HTTP:          &contexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{}},
			Configuration: cfg,
			Integration:   &contexts.IntegrationContext{Configuration: cfg},
		})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), token)
	})

	t.Run("error responses omit the bot token", func(t *testing.T) {
		for _, body := range []string{"bad gateway /bottest-token/getMe", `{"ok":false,"error_code":401,"description":"invalid test-token"}`} {
			cfg := map[string]any{"botToken": "test-token"}
			err := integration.Sync(core.SyncContext{
				HTTP: &contexts.HTTPContext{Responses: []*http.Response{{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader(body)),
				}}},
				Configuration: cfg,
				Integration:   &contexts.IntegrationContext{Configuration: cfg},
			})
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "test-token")
		}
	})

	t.Run("invalid bot token -> error", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader(`{"ok":false,"error_code":401,"description":"Unauthorized"}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"botToken": "bad-token"},
		}

		err := integration.Sync(core.SyncContext{
			HTTP:          httpCtx,
			Integration:   integrationCtx,
			Configuration: integrationCtx.Configuration,
		})

		require.ErrorContains(t, err, "failed to verify Telegram bot token")
		require.ErrorContains(t, err, "Unauthorized")
		assert.NotEqual(t, "ready", integrationCtx.State)
	})

	t.Run("valid token -> verifies bot, stores webhook secret, and registers webhook", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"SuperPlane Bot","username":"superplane_bot"}}`)),
				},
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			IntegrationID: "00000000-0000-0000-0000-000000000001",
			Configuration: map[string]any{"botToken": "123456:AAExampleToken"},
		}

		err := integration.Sync(core.SyncContext{
			HTTP:            httpCtx,
			Integration:     integrationCtx,
			Configuration:   integrationCtx.Configuration,
			WebhooksBaseURL: "https://hooks.superplane.test/",
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", integrationCtx.State)

		metadata, ok := integrationCtx.Metadata.(Metadata)
		require.True(t, ok)
		assert.Equal(t, int64(123456), metadata.BotID)
		assert.Equal(t, "superplane_bot", metadata.Username)
		assert.Equal(t, "SuperPlane Bot", metadata.FirstName)

		require.Len(t, httpCtx.Requests, 2)

		getMe := httpCtx.Requests[0]
		assert.Equal(t, http.MethodGet, getMe.Method)
		assert.Equal(t, "https://api.telegram.org/bot123456:AAExampleToken/getMe", getMe.URL.String())

		setWebhook := httpCtx.Requests[1]
		assert.Equal(t, http.MethodPost, setWebhook.Method)
		assert.Equal(t, "https://api.telegram.org/bot123456:AAExampleToken/setWebhook", setWebhook.URL.String())

		body, err := io.ReadAll(setWebhook.Body)
		require.NoError(t, err)

		payload := map[string]string{}
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.Equal(t, "https://hooks.superplane.test/api/v1/integrations/00000000-0000-0000-0000-000000000001/events", payload["url"])
		assert.NotEmpty(t, payload["secret_token"])

		stored, err := integrationCtx.GetSecrets()
		require.NoError(t, err)
		require.Len(t, stored, 1)
		assert.Equal(t, WebhookSecretName, stored[0].Name)
		assert.Equal(t, payload["secret_token"], string(stored[0].Value))
	})

	t.Run("existing webhook secret is reused", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"id":1,"is_bot":true,"first_name":"Bot","username":"bot"}}`)),
				},
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			IntegrationID: "00000000-0000-0000-0000-000000000002",
			Configuration: map[string]any{"botToken": "token"},
			CurrentSecrets: map[string]core.IntegrationSecret{
				WebhookSecretName: {Name: WebhookSecretName, Value: []byte("existing-secret")},
			},
		}

		err := integration.Sync(core.SyncContext{
			HTTP:          httpCtx,
			Integration:   integrationCtx,
			Configuration: integrationCtx.Configuration,
			BaseURL:       "https://app.superplane.test",
		})

		require.NoError(t, err)

		body, err := io.ReadAll(httpCtx.Requests[1].Body)
		require.NoError(t, err)

		payload := map[string]string{}
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.Equal(t, "existing-secret", payload["secret_token"])
		assert.Equal(t, "https://app.superplane.test/api/v1/integrations/00000000-0000-0000-0000-000000000002/events", payload["url"])
	})
}

func Test__Telegram__HandleRequest__Webhook(t *testing.T) {
	integration := &Telegram{}

	messagePayload := `{"update_id":112233,"message":{"message_id":42,"from":{"id":555000111,"is_bot":false,"first_name":"Iago","username":"iago"},"chat":{"id":-1001234567890,"type":"supergroup","title":"Ops"},"text":"/task deploy staging","date":1767243600}}`

	deliver := func(body string, header string, secrets map[string]core.IntegrationSecret) (int, []any) {
		subscription := &recordingSubscription{}
		integrationCtx := &messageIntegration{
			IntegrationContext: contexts.IntegrationContext{
				CurrentSecrets: secrets,
			},
			subscription: subscription,
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/events", strings.NewReader(body))
		if header != "" {
			req.Header.Set(WebhookHeaderName, header)
		}
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: integrationCtx,
		})

		return resp.Code, subscription.messages
	}

	secrets := map[string]core.IntegrationSecret{
		WebhookSecretName: {Name: WebhookSecretName, Value: []byte("secret-token")},
	}

	t.Run("valid message is dispatched to subscriptions", func(t *testing.T) {
		status, messages := deliver(messagePayload, "secret-token", secrets)

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)

		event, ok := messages[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, int64(42), event["messageId"])
		assert.Equal(t, int64(-1001234567890), event["chatId"])
		assert.Equal(t, "supergroup", event["chatType"])
		assert.Equal(t, "Ops", event["chatTitle"])
		assert.Equal(t, int64(555000111), event["senderId"])
		assert.Equal(t, "Iago", event["senderFirstName"])
		assert.Equal(t, "iago", event["senderUsername"])
		assert.Equal(t, "/task deploy staging", event["text"])
		assert.Equal(t, int64(1767243600), event["timestamp"])
	})

	t.Run("message without sender dispatches without sender fields", func(t *testing.T) {
		body := `{"update_id":1,"message":{"message_id":7,"chat":{"id":99,"type":"channel"},"text":"announcement","date":1767243700}}`

		status, messages := deliver(body, "secret-token", secrets)

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)

		event, ok := messages[0].(map[string]any)
		require.True(t, ok)
		assert.NotContains(t, event, "senderId")
		assert.Equal(t, "announcement", event["text"])
	})

	t.Run("missing secret header is rejected", func(t *testing.T) {
		status, messages := deliver(messagePayload, "", secrets)

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("wrong secret header is rejected", func(t *testing.T) {
		status, messages := deliver(messagePayload, "other-token", secrets)

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("missing configured secret is rejected", func(t *testing.T) {
		status, messages := deliver(messagePayload, "secret-token", nil)

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("update without a message is acknowledged without dispatch", func(t *testing.T) {
		status, messages := deliver(`{"update_id":9,"callback_query":{"id":"1","data":"click"}}`, "secret-token", secrets)

		assert.Equal(t, http.StatusOK, status)
		assert.Empty(t, messages)
	})

	t.Run("invalid payload returns bad request", func(t *testing.T) {
		status, messages := deliver(`not-json`, "secret-token", secrets)

		assert.Equal(t, http.StatusBadRequest, status)
		assert.Empty(t, messages)
	})

	t.Run("unsupported method is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/test/events", nil)
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: &contexts.IntegrationContext{CurrentSecrets: secrets},
		})

		assert.Equal(t, http.StatusMethodNotAllowed, resp.Code)
	})
}

type messageIntegration struct {
	contexts.IntegrationContext
	subscription *recordingSubscription
}

func (c *messageIntegration) ListSubscriptions() ([]core.IntegrationSubscriptionContext, error) {
	return []core.IntegrationSubscriptionContext{c.subscription}, nil
}

type recordingSubscription struct {
	messages []any
}

func (s *recordingSubscription) Configuration() any {
	return SubscriptionConfiguration{}
}

func (s *recordingSubscription) SendMessage(message any) error {
	s.messages = append(s.messages, message)
	return nil
}
