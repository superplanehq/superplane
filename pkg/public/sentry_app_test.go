package public

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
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

func TestWriteSentryWebhookDatabaseError(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelDeadline := context.WithTimeout(context.Background(), 0)
	defer cancelDeadline()

	for _, tt := range []struct {
		name   string
		ctx    context.Context
		err    error
		status int
	}{
		{"wrapped request cancellation", canceled, fmt.Errorf("store receipt: %w", context.Canceled), statusClientClosedRequest},
		{"cancellation with live request", context.Background(), context.Canceled, http.StatusInternalServerError},
		{"independent failure after cancellation", canceled, errors.New("receipt write failed"), http.StatusInternalServerError},
		{"request deadline expired", expired, context.DeadlineExceeded, http.StatusInternalServerError},
		{"operation deadline after request cancellation", canceled, context.DeadlineExceeded, http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			transport := bindSentryWebhookTestClient(t)
			req := httptest.NewRequestWithContext(tt.ctx, http.MethodPost, "/api/v1/sentry/app/webhook", nil)
			req.Header.Set("Sentry-Hook-Resource", "issue")
			rec := httptest.NewRecorder()
			writeSentryWebhookDatabaseError(rec, req, tt.err, "failed to list Sentry app integrations", map[string]string{
				"installation_uuid": "inst-abc",
			})

			assert.Equal(t, tt.status, rec.Code)
			if tt.status == statusClientClosedRequest {
				assert.Nil(t, transport.lastEvent)
				return
			}
			require.NotNil(t, transport.lastEvent)
			require.NotEmpty(t, transport.lastEvent.Exception)
			assert.Equal(t, tt.err.Error(), transport.lastEvent.Exception[0].Value)
			assert.Equal(t, "inst-abc", transport.lastEvent.Tags["installation_uuid"])
			assert.Equal(t, "issue", transport.lastEvent.Tags["hook_resource"])
			require.NotNil(t, transport.lastEvent.Request)
			assert.Equal(t, http.MethodPost, transport.lastEvent.Request.Method)
		})
	}
}

func Test__applySentryWebhookErrorTags_noRequestAddsOnlyManualTags(t *testing.T) {
	transport := &captureTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:              "https://examplePublicKey@o0.ingest.sentry.io/0",
		Transport:        transport,
		AttachStacktrace: false,
	})
	require.NoError(t, err)
	defer client.Flush(0)

	hub := sentry.NewHub(client, sentry.NewScope())

	hub.WithScope(func(scope *sentry.Scope) {
		applySentryWebhookErrorTags(scope, nil, map[string]string{"installation_uuid": "inst-abc"})
		hub.CaptureException(errors.New("test error"))
	})
	hub.Flush(0)

	require.NotNil(t, transport.lastEvent)
	assert.Equal(t, "inst-abc", transport.lastEvent.Tags["installation_uuid"])
	_, hasHookResource := transport.lastEvent.Tags["hook_resource"]
	assert.False(t, hasHookResource)
}

func TestHandleSentryAppWebhook_canceledIntegrationLookup(t *testing.T) {
	_, server := sentryAdmissionServer(t)
	transport := bindSentryWebhookTestClient(t)
	req := signedSentryRequest("/api/v1/sentry/app/webhook", []byte(issueWebhookBody), "csecret")

	rec := httptest.NewRecorder()
	serveCanceledSentryWebhook(rec, req, server.HandleSentryAppWebhook)

	assert.Equal(t, statusClientClosedRequest, rec.Code)
	assert.Nil(t, transport.lastEvent)
}

func serveCanceledSentryWebhook(w http.ResponseWriter, r *http.Request, handler http.HandlerFunc) {
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	logger := log.New()
	logger.SetOutput(io.Discard)
	middleware.LoggingMiddleware(logger)(handler).ServeHTTP(w, r.WithContext(ctx))
}

func bindSentryWebhookTestClient(t *testing.T) *captureTransport {
	t.Helper()
	transport := &captureTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:       "https://examplePublicKey@o0.ingest.sentry.io/0",
		Transport: transport,
	})
	require.NoError(t, err)
	hub := sentry.CurrentHub()
	previous := hub.Client()
	hub.BindClient(client)
	t.Cleanup(func() { hub.BindClient(previous) })
	return transport
}

type captureTransport struct {
	lastEvent *sentry.Event
}

func (t *captureTransport) Configure(options sentry.ClientOptions) {}

func (t *captureTransport) SendEvent(event *sentry.Event) {
	t.lastEvent = event
}

func (t *captureTransport) Flush(timeout time.Duration) bool {
	return true
}
