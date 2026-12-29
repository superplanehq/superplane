package whatsapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

func Test__WhatsApp__Sync(t *testing.T) {
	integration := &WhatsApp{}

	t.Run("missing phone number id -> error", func(t *testing.T) {
		err := integration.Sync(core.SyncContext{
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"phoneNumberId":      "",
					"accessToken":        "test-token",
					"webhookVerifyToken": "verify-token",
				},
			},
			Configuration: map[string]any{
				"phoneNumberId":      "",
				"accessToken":        "test-token",
				"webhookVerifyToken": "verify-token",
			},
		})

		require.ErrorContains(t, err, "phoneNumberId is required")
	})

	t.Run("missing access token -> error", func(t *testing.T) {
		err := integration.Sync(core.SyncContext{
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"phoneNumberId":      "123456789012345",
					"accessToken":        "",
					"webhookVerifyToken": "verify-token",
				},
			},
			Configuration: map[string]any{
				"phoneNumberId":      "123456789012345",
				"accessToken":        "",
				"webhookVerifyToken": "verify-token",
			},
		})

		require.ErrorContains(t, err, "accessToken is required")
	})

	t.Run("valid credentials -> verifies phone number and exposes webhook setup", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"display_phone_number":"15551234567","verified_name":"SuperPlane"}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			IntegrationID: "00000000-0000-0000-0000-000000000001",
			Configuration: map[string]any{
				"phoneNumberId":      "123456789012345",
				"accessToken":        "test-token",
				"webhookVerifyToken": "verify-token",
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
		assert.Contains(t, request.URL.String(), "/v22.0/123456789012345")
		assert.Equal(t, "Bearer test-token", request.Header.Get("Authorization"))

		metadata, ok := integrationCtx.Metadata.(Metadata)
		require.True(t, ok)
		assert.Equal(t, "15551234567", metadata.DisplayPhoneNumber)
		assert.Equal(t, "SuperPlane", metadata.VerifiedName)

		require.NotNil(t, integrationCtx.BrowserAction)
		assert.Contains(t, integrationCtx.BrowserAction.Description, "https://hooks.superplane.test/api/v1/integrations/00000000-0000-0000-0000-000000000001/messages")
	})

	t.Run("invalid credentials -> error", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Invalid OAuth access token","code":190}}`)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"phoneNumberId":      "123456789012345",
				"accessToken":        "bad-token",
				"webhookVerifyToken": "verify-token",
			},
		}

		err := integration.Sync(core.SyncContext{
			HTTP:          httpCtx,
			Integration:   integrationCtx,
			Configuration: integrationCtx.Configuration,
		})

		require.ErrorContains(t, err, "failed to verify WhatsApp credentials")
		assert.NotEqual(t, "ready", integrationCtx.State)
	})
}

func Test__WhatsApp__HandleRequest__Verification(t *testing.T) {
	integration := &WhatsApp{}

	newIntegration := func() *contexts.IntegrationContext {
		return &contexts.IntegrationContext{
			Configuration: map[string]any{"webhookVerifyToken": "verify-token"},
		}
	}

	t.Run("matching verify token returns challenge", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/test/messages?hub.mode=subscribe&hub.verify_token=verify-token&hub.challenge=challenge-123", nil)
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: newIntegration(),
		})

		assert.Equal(t, http.StatusOK, resp.Code)
		assert.Equal(t, "challenge-123", resp.Body.String())
	})

	t.Run("wrong verify token is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/test/messages?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=challenge-123", nil)
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: newIntegration(),
		})

		assert.Equal(t, http.StatusForbidden, resp.Code)
		assert.Empty(t, resp.Body.String())
	})

	t.Run("unsupported method is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/integrations/test/messages", nil)
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: newIntegration(),
		})

		assert.Equal(t, http.StatusMethodNotAllowed, resp.Code)
	})
}

func Test__WhatsApp__HandleRequest__MessageEvents(t *testing.T) {
	integration := &WhatsApp{}
	messageBody := `{"object":"whatsapp_business_account","entry":[{"id":"123","changes":[{"field":"messages","value":{"messaging_product":"whatsapp","metadata":{"display_phone_number":"15551234567","phone_number_id":"123456789012345"},"contacts":[{"profile":{"name":"Jane Doe"},"wa_id":"15557654321"}],"messages":[{"from":"15557654321","id":"wamid.123","timestamp":"1700000000","type":"text","text":{"body":"Hello"}}]}}]}]}`

	deliver := func(body string, secret string, signature string) (int, []any) {
		subscription := &recordingSubscription{}
		integrationCtx := &messageIntegration{
			IntegrationContext: contexts.IntegrationContext{
				Configuration: map[string]any{
					"phoneNumberId":      "123456789012345",
					"webhookVerifyToken": "verify-token",
					"appSecret":          secret,
				},
			},
			subscription: subscription,
		}

		headers := http.Header{}
		if signature != "" {
			headers.Set(signatureHeader, signature)
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", strings.NewReader(body))
		req.Header = headers
		resp := httptest.NewRecorder()

		integration.HandleRequest(core.HTTPRequestContext{
			Logger:      logrus.NewEntry(logrus.New()),
			Request:     req,
			Response:    resp,
			Integration: integrationCtx,
		})

		return resp.Code, subscription.messages
	}

	t.Run("valid message payload is dispatched to subscriptions", func(t *testing.T) {
		status, messages := deliver(messageBody, "", "")

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)

		event, ok := messages[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "wamid.123", event["id"])
		assert.Equal(t, "15557654321", event["from"])
		assert.Equal(t, "Jane Doe", event["fromName"])
		assert.Equal(t, "text", event["type"])
		assert.Equal(t, "Hello", event["text"])
		assert.Equal(t, "1700000000", event["timestamp"])
	})

	t.Run("message for another phone number is ignored", func(t *testing.T) {
		body := strings.Replace(messageBody, `"phone_number_id":"123456789012345"`, `"phone_number_id":"999999999999999"`, 1)
		status, messages := deliver(body, "", "")

		assert.Equal(t, http.StatusOK, status)
		assert.Empty(t, messages)
	})

	t.Run("valid signature is accepted", func(t *testing.T) {
		status, messages := deliver(messageBody, "app-secret", whatsappSignature("app-secret", []byte(messageBody)))

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)
	})

	t.Run("invalid signature is rejected", func(t *testing.T) {
		status, messages := deliver(messageBody, "app-secret", whatsappSignature("different-secret", []byte(messageBody)))

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("missing signature is rejected when app secret is configured", func(t *testing.T) {
		status, messages := deliver(messageBody, "app-secret", "")

		assert.Equal(t, http.StatusForbidden, status)
		assert.Empty(t, messages)
	})

	t.Run("invalid payload returns bad request", func(t *testing.T) {
		status, messages := deliver(`not-json`, "", "")

		assert.Equal(t, http.StatusBadRequest, status)
		assert.Empty(t, messages)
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

func whatsappSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
