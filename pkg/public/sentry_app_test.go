package public

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
	"gorm.io/datatypes"
)

func TestHandleSentryAppInstall_missingState(t *testing.T) {
	server := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sentry/app/install", nil)
	rec := httptest.NewRecorder()

	server.HandleSentryAppInstall(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestHandleSentryAppWebhook_notConfigured(t *testing.T) {
	t.Setenv(config.EnvSentryAppSlug, "")
	t.Setenv(config.EnvSentryAppClientID, "")
	t.Setenv(config.EnvSentryAppClientSecret, "")

	server := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sentry/app/webhook", nil)
	rec := httptest.NewRecorder()

	server.HandleSentryAppWebhook(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func captureSentryWebhookLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	logger := logging.SentryWebhookLogger()
	previous := logger.Out
	buffer := &bytes.Buffer{}
	logger.SetOutput(buffer)
	t.Cleanup(func() {
		logger.SetOutput(previous)
	})
	return buffer
}

func sentryWebhookLogLine(t *testing.T, raw string, message string) map[string]any {
	t.Helper()

	for _, line := range bytes.Split([]byte(raw), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		payload := map[string]any{}
		require.NoError(t, json.Unmarshal(line, &payload))
		if payload["message"] == message {
			return payload
		}
	}
	t.Fatalf("missing Sentry webhook log %q", message)
	return nil
}

func Test__isHostedSentryAppBrowserCallback(t *testing.T) {
	hosted := &models.Integration{
		AppName: "sentry",
		Metadata: datatypes.NewJSONType(map[string]any{
			"hostedApp": true,
		}),
	}
	legacy := &models.Integration{
		AppName: "sentry",
		Metadata: datatypes.NewJSONType(map[string]any{
			"hostedApp": false,
		}),
	}

	setup := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/"+uuid.NewString()+"/setup", nil)
	install := httptest.NewRequest(http.MethodGet, "/api/v1/integrations/"+uuid.NewString()+"/install", nil)
	webhook := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/"+uuid.NewString()+"/webhook", nil)

	assert.True(t, isHostedSentryAppBrowserCallback(setup, hosted))
	assert.True(t, isHostedSentryAppBrowserCallback(install, hosted))
	assert.False(t, isHostedSentryAppBrowserCallback(setup, legacy))
	assert.False(t, isHostedSentryAppBrowserCallback(webhook, hosted))
}

func TestCaptureSentryWebhookError_OmitsRequestCredentials(t *testing.T) {
	const path = "/api/v1/sentry/app/webhook"
	const cause = "could not store delivery"
	privateValue := uuid.NewString()
	query := "token=" + privateValue + "-query"
	body := privateValue + "-body"
	transport := sentrytest.BindHub(t)
	scope := sentry.CurrentHub().PushScope()
	t.Cleanup(sentry.CurrentHub().PopScope)
	scope.SetRequestBody([]byte(privateValue + "-buffered-body"))
	req := httptest.NewRequest(http.MethodPost, path+"?"+query, strings.NewReader(body))
	req.Header.Set("Sentry-Hook-Resource", "issue")
	req.Header.Set("Sentry-Hook-Signature", privateValue+"-signature")
	req.Header.Set("X-Custom-Auth", privateValue+"-custom-token")
	req.Header.Set("Authorization", "Bearer "+privateValue+"-authorization")
	req.Header.Set("Cookie", "session="+privateValue+"-cookie")
	req.Header.Set("X-GitHub-Delivery", privateValue+"-fake-delivery")
	originalHeaders := req.Header.Clone()
	originalBody := req.Body

	captureSentryWebhookErrorToSentry(req, errors.New(cause),
		"installation_uuid", "inst-abc", "integration_id", "int-123", "inner_status", "500")

	assert.Equal(t, originalHeaders, req.Header)
	assert.Equal(t, query, req.URL.RawQuery)
	assert.Equal(t, path+"?"+query, req.RequestURI)
	assert.True(t, req.Body == originalBody, "reporting replaced the live body")
	readBody, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, body, string(readBody))

	events := transport.Events()
	require.Len(t, events, 1)
	event := events[0]
	payload, err := json.Marshal(event)
	require.NoError(t, err)
	assert.False(t, bytes.Contains(payload, []byte(privateValue)), "Sentry event contains a private request value")
	assert.Contains(t, sentrytest.ExceptionText(event), cause)
	assert.Equal(t, "inst-abc", event.Tags["installation_uuid"])
	assert.Equal(t, "int-123", event.Tags["integration_id"])
	assert.Equal(t, "500", event.Tags["inner_status"])
	assert.Equal(t, "issue", event.Tags["hook_resource"])
	require.NotNil(t, event.Request)
	assert.Equal(t, http.MethodPost, event.Request.Method)
}

func TestHandleSentryAppWebhook_canceledCommitReturnsServerError(t *testing.T) {
	t.Setenv(config.EnvSentryAppSlug, "superplane")
	t.Setenv(config.EnvSentryAppClientID, "cid")
	t.Setenv(config.EnvSentryAppClientSecret, "csecret")

	r := support.Setup(t)
	signer := jwt.NewSigner("test-client-secret")
	server, err := NewServer(
		r.Encryptor, r.Registry, signer, support.NewOIDCProvider(),
		"", "", "", "test", "/app/templates", r.AuthService, false,
		nil,
	)
	require.NoError(t, err)

	body := []byte(`{"action":"created","installation":{"uuid":"install-1"},"data":{"issue":{"id":"1"}}}`)
	req := signedSentryRequest("/api/v1/sentry/app/webhook", body, "csecret")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	server.HandleSentryAppWebhook(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}
