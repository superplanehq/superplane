package zulip

import (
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

func Test__Zulip__Sync(t *testing.T) {
	integration := &Zulip{}

	t.Run("reject unsafe server URLs before sending credentials", func(t *testing.T) {
		for _, server := range []string{"http://example.com", "https://user@example.com", "https://example.com/?path=other", "https://example.com/#anchor"} {
			config := map[string]any{"serverUrl": server, "botEmail": "bot@example.com", "apiKey": "test-key"}
			transport := &contexts.HTTPContext{}
			err := integration.Sync(core.SyncContext{
				HTTP:          transport,
				Configuration: config,
				Integration:   &contexts.IntegrationContext{Configuration: config},
			})
			require.ErrorContains(t, err, "serverUrl")
			assert.Empty(t, transport.Requests)
		}
	})

	t.Run("missing server url -> error", func(t *testing.T) {
		err := integration.Sync(core.SyncContext{
			Configuration: map[string]any{
				"serverUrl": "",
				"botEmail":  "bot@example.com",
				"apiKey":    "key",
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverUrl": "",
					"botEmail":  "bot@example.com",
					"apiKey":    "key",
				},
			},
		})

		require.ErrorContains(t, err, "serverUrl is required")
	})

	t.Run("missing bot email -> error", func(t *testing.T) {
		err := integration.Sync(core.SyncContext{
			Configuration: map[string]any{
				"serverUrl": "https://acme.zulipchat.com",
				"botEmail":  "",
				"apiKey":    "key",
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverUrl": "https://acme.zulipchat.com",
					"botEmail":  "",
					"apiKey":    "key",
				},
			},
		})

		require.ErrorContains(t, err, "botEmail is required")
	})

	t.Run("invalid server url -> error", func(t *testing.T) {
		err := integration.Sync(core.SyncContext{
			Configuration: map[string]any{
				"serverUrl": "not a url",
				"botEmail":  "bot@example.com",
				"apiKey":    "key",
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverUrl": "not a url",
					"botEmail":  "bot@example.com",
					"apiKey":    "key",
				},
			},
		})

		require.ErrorContains(t, err, "serverUrl must be a valid HTTPS URL")
	})

	t.Run("valid credentials -> verifies bot and exposes webhook setup", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"user_id":7,"email":"bot@example.com","full_name":"SuperPlane Bot","is_bot":true}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			IntegrationID: "00000000-0000-0000-0000-000000000001",
			Configuration: map[string]any{
				"serverUrl": "https://acme.zulipchat.com/",
				"botEmail":  "bot@example.com",
				"apiKey":    "key",
			},
		}

		err := integration.Sync(core.SyncContext{
			HTTP:            httpCtx,
			Integration:     integrationCtx,
			Configuration:   integrationCtx.Configuration,
			WebhooksBaseURL: "https://hooks.superplane.test",
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", integrationCtx.State)

		require.Len(t, httpCtx.Requests, 1)
		request := httpCtx.Requests[0]
		assert.Equal(t, http.MethodGet, request.Method)
		assert.Equal(t, "https://acme.zulipchat.com/api/v1/users/me", request.URL.String())

		username, password, ok := request.BasicAuth()
		require.True(t, ok)
		assert.Equal(t, "bot@example.com", username)
		assert.Equal(t, "key", password)

		metadata, ok := integrationCtx.Metadata.(Metadata)
		require.True(t, ok)
		assert.Equal(t, int64(7), metadata.UserID)
		assert.Equal(t, "bot@example.com", metadata.Email)
		assert.Equal(t, "SuperPlane Bot", metadata.FullName)

		require.NotNil(t, integrationCtx.BrowserAction)
		assert.Contains(t, integrationCtx.BrowserAction.Description, "https://hooks.superplane.test/api/v1/integrations/00000000-0000-0000-0000-000000000001/events")
	})

	t.Run("invalid credentials -> error", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader(`{"result":"error","code":"INVALID_ACCOUNT","msg":"Invalid email or API key"}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"serverUrl": "https://acme.zulipchat.com",
				"botEmail":  "bot@example.com",
				"apiKey":    "bad",
			},
		}

		err := integration.Sync(core.SyncContext{
			HTTP:          httpCtx,
			Integration:   integrationCtx,
			Configuration: integrationCtx.Configuration,
		})

		require.ErrorContains(t, err, "failed to verify Zulip credentials")
		require.ErrorContains(t, err, "Invalid email or API key")
		assert.NotEqual(t, "ready", integrationCtx.State)
	})
}

func Test__Zulip__HandleRequest__Webhook(t *testing.T) {
	integration := &Zulip{}

	streamPayload := `{"token":"zulip-token","bot_email":"bot@example.com","bot_full_name":"SuperPlane Bot","data":"@**SuperPlane Bot** hello","trigger":"mention","message":{"id":112,"sender_email":"iago@zulip.com","sender_full_name":"Iago","subject":"Verona2","display_recipient":"Verona","stream_id":5,"timestamp":1527876931,"type":"stream","content":"@**SuperPlane Bot** hello"}}`

	deliver := func(body string, configuredToken string) (int, []any) {
		subscription := &recordingSubscription{}
		integrationCtx := &messageIntegration{
			IntegrationContext: contexts.IntegrationContext{
				Configuration: map[string]any{"webhookToken": configuredToken},
			},
			subscription: subscription,
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/events", strings.NewReader(body))
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: integrationCtx,
		})

		return resp.Code, subscription.messages
	}

	t.Run("valid payload is dispatched to subscriptions", func(t *testing.T) {
		status, messages := deliver(streamPayload, "zulip-token")

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)

		event, ok := messages[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, int64(112), event["id"])
		assert.Equal(t, "iago@zulip.com", event["senderEmail"])
		assert.Equal(t, "Iago", event["senderFullName"])
		assert.Equal(t, "Verona", event["stream"])
		assert.Equal(t, "Verona2", event["topic"])
		assert.Equal(t, "@**SuperPlane Bot** hello", event["text"])
		assert.Equal(t, int64(1527876931), event["timestamp"])
		assert.Equal(t, "mention", event["trigger"])
	})

	t.Run("wrong token is rejected", func(t *testing.T) {
		status, messages := deliver(streamPayload, "other-token")

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("missing configured token is rejected", func(t *testing.T) {
		status, messages := deliver(streamPayload, "")

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("direct message event exposes sender and text without a stream", func(t *testing.T) {
		body := `{"token":"zulip-token","trigger":"direct_message","message":{"id":9,"sender_email":"iago@zulip.com","sender_full_name":"Iago","subject":"","display_recipient":[{"id":3,"email":"bot@example.com","full_name":"SuperPlane Bot"}],"timestamp":1527876999,"type":"private","content":"hello there"}}`

		status, messages := deliver(body, "zulip-token")

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)

		event, ok := messages[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "hello there", event["text"])
		assert.Equal(t, "", event["stream"])
		assert.Equal(t, "direct_message", event["trigger"])
	})

	t.Run("invalid payload returns bad request", func(t *testing.T) {
		status, messages := deliver(`not-json`, "zulip-token")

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
			Integration: &contexts.IntegrationContext{Configuration: map[string]any{"webhookToken": "zulip-token"}},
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
