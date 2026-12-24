package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/models"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
)

func TestShouldCaptureHTTPError(t *testing.T) {
	t.Run("captures real 5xx server errors", func(t *testing.T) {
		assert.True(t, shouldCaptureHTTPError(http.StatusInternalServerError))
		assert.True(t, shouldCaptureHTTPError(http.StatusBadGateway))
		assert.True(t, shouldCaptureHTTPError(http.StatusServiceUnavailable))
		assert.True(t, shouldCaptureHTTPError(http.StatusGatewayTimeout))
	})

	t.Run("skips non-5xx responses", func(t *testing.T) {
		assert.False(t, shouldCaptureHTTPError(http.StatusOK))
		assert.False(t, shouldCaptureHTTPError(http.StatusNotFound))
		assert.False(t, shouldCaptureHTTPError(http.StatusUnauthorized))
		assert.False(t, shouldCaptureHTTPError(http.StatusTeapot))
		assert.False(t, shouldCaptureHTTPError(499))
	})

	t.Run("skips 501 Not Implemented", func(t *testing.T) {
		// grpc-gateway responds with 501 when a route exists but the HTTP
		// method has no mapping (e.g. POST /api/v1/triggers/start). That is a
		// client-caused error, not a server bug, so we should not spam Sentry.
		assert.False(t, shouldCaptureHTTPError(http.StatusNotImplemented))
	})

	t.Run("skips 505 HTTP Version Not Supported", func(t *testing.T) {
		assert.False(t, shouldCaptureHTTPError(http.StatusHTTPVersionNotSupported))
	})
}

func TestLoggingMiddleware_GeneratesAndEchoesRequestID(t *testing.T) {
	logger, buffer := newJSONLogger()
	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, w.Header().Get(requestIDHeader), RequestIDFromContext(r.Context()))
		w.WriteHeader(http.StatusOK)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/devzero-inc", nil)
	request.Header.Set("X-Forwarded-For", "203.0.113.8, 35.191.62.152")
	request.Header.Set("X-Cloud-Trace-Context", "105445aa7843bc8bf206b12000100000/1;o=1")
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, request)

	requestID := recorder.Header().Get(requestIDHeader)
	_, err := uuid.Parse(requestID)
	require.NoError(t, err)

	payload := decodeLogLine(t, buffer.String())
	assert.Equal(t, "info", payload["level"])
	assert.Equal(t, "handled request /api/v1/organizations/devzero-inc", payload["msg"])
	assert.Equal(t, "/api/v1/organizations/devzero-inc", payload["path"])
	assert.Equal(t, requestID, payload["request_id"])
	assert.Equal(t, "105445aa7843bc8bf206b12000100000", payload["trace_id"])
	assert.EqualValues(t, http.StatusOK, payload["status"])
	_, hasDuration := payload["duration_ms"]
	assert.True(t, hasDuration)
	_, hasDurationNanos := payload["duration"]
	assert.False(t, hasDurationNanos)
}

func TestRequestLogAccountIdentity_UsesEffectiveAccount(t *testing.T) {
	admin := &models.Account{ID: uuid.New()}
	effective := &models.Account{ID: uuid.New()}

	logged, adminID := requestLogAccountIdentity(admin, effective, admin.ID.String())
	assert.Equal(t, effective.ID, logged.ID)
	assert.Equal(t, admin.ID.String(), adminID)

	logged, adminID = requestLogAccountIdentity(admin, nil, admin.ID.String())
	assert.Equal(t, admin.ID, logged.ID)
	assert.Empty(t, adminID)
}

func TestLoggingMiddleware_RedactsInvitePageTokens(t *testing.T) {
	for _, route := range []string{"invite", "invitations"} {
		t.Run(route, func(t *testing.T) {
			logger, buffer := newJSONLogger()
			handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/"+route+"/invite-token", nil))
			assert.NotContains(t, buffer.String(), "invite-token")
			assert.Equal(t, "/"+route+"/[redacted]", decodeLogLine(t, buffer.String())["path"])
		})
	}
}

func TestLoggingMiddleware_KeepsIncomingRequestID(t *testing.T) {
	logger, buffer := newJSONLogger()
	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/devzero-inc", nil)
	request.Header.Set(requestIDHeader, "req-123")
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, request)

	assert.Equal(t, "req-123", recorder.Header().Get(requestIDHeader))
	payload := decodeLogLine(t, buffer.String())
	assert.Equal(t, "req-123", payload["request_id"])
	assert.Equal(t, "info", payload["level"])
}

func TestLoggingMiddleware_ReplacesUnsafeRequestID(t *testing.T) {
	logger, buffer := newJSONLogger()
	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/devzero-inc", nil)
	request.Header.Set(requestIDHeader, "bad\nid")
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, request)

	requestID := recorder.Header().Get(requestIDHeader)
	assert.NotContains(t, requestID, "\n")
	_, err := uuid.Parse(requestID)
	require.NoError(t, err)
	payload := decodeLogLine(t, buffer.String())
	assert.Equal(t, requestID, payload["request_id"])
}

func TestLoggingMiddleware_LogsIdentityFromRequest(t *testing.T) {
	logger, buffer := newJSONLogger()
	organizationID := uuid.New()
	userID := uuid.New()
	accountID := uuid.New()
	user := &models.User{
		ID:             userID,
		OrganizationID: organizationID,
		AccountID:      &accountID,
	}

	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SetRequestLogUser(r.Context(), user)
		SetRequestLogSupportAdmin(r.Context(), "admin-account")
		w.WriteHeader(http.StatusOK)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/devzero-inc/integrations", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	payload := decodeLogLine(t, buffer.String())
	assert.Equal(t, organizationID.String(), payload["organization_id"])
	assert.Equal(t, userID.String(), payload["user_id"])
	assert.Equal(t, accountID.String(), payload["account_id"])
	assert.Equal(t, "admin-account", payload["support_admin_account_id"])
}

func TestLoggingMiddleware_ServerErrorUsesErrorLevel(t *testing.T) {
	logger, buffer := newJSONLogger()
	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/devzero-inc", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	payload := decodeLogLine(t, buffer.String())
	assert.Equal(t, "error", payload["level"])
	assert.Equal(t, "handled request /api/v1/organizations/devzero-inc", payload["msg"])
	assert.EqualValues(t, http.StatusInternalServerError, payload["status"])
}

func TestLoggingMiddleware_ServerErrorWithoutCauseKeepsStatusMessage(t *testing.T) {
	transport := bindMiddlewareSentryHub(t)
	logger, _ := newJSONLogger()
	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))

	request := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/missing", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusBadGateway, recorder.Code)
	events := transport.Events()
	require.Len(t, events, 1)
	assert.Equal(t, "HTTP 502 /api/v1/webhooks/missing", events[0].Message)
	assert.Empty(t, events[0].Exception)
	assert.Equal(t, "502", events[0].Tags["status"])
}

func TestLoggingMiddleware_RedactsPathCredentialsInSentry(t *testing.T) {
	credential := uuid.NewString()
	const panicValue = "middleware test panic"
	routes := []struct {
		name     string
		method   string
		path     string
		redacted string
		referer  string
	}{
		{"invitation", http.MethodPost, "/api/v1/invitations/" + credential + "/accept", "/api/v1/invitations/[redacted]/accept", "http://example.com/invitations/" + credential},
		{"invite link", http.MethodPost, "/api/v1/invite-links/" + credential + "/accept", "/api/v1/invite-links/[redacted]/accept", "http://example.com/invite/" + credential},
		{"account from invitation page", http.MethodGet, "/account", "/account", "http://example.com/invitations/" + credential},
		{"auth config from invitation login", http.MethodGet, "/auth/config", "/auth/config", "http://example.com/login?redirect=%2Finvitations%2F" + credential},
		{"badge", http.MethodGet, "/api/v1/public/badges/" + credential + ".svg", "/api/v1/public/badges/[redacted]", ""},
		{"artifact", http.MethodGet, "/api/v1/public/artifacts/" + credential + "/report.pdf", "/api/v1/public/artifacts/[redacted]/report.pdf", ""},
	}
	for _, route := range routes {
		for _, failure := range []string{"500", "panic"} {
			t.Run(route.name+"/"+failure, func(t *testing.T) {
				transport := bindMiddlewareSentryHub(t)
				logger, _ := newJSONLogger()
				handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, route.path, r.URL.Path)
					assert.Equal(t, route.path, r.RequestURI)
					if failure == "panic" {
						panic(panicValue)
					}
					w.WriteHeader(http.StatusInternalServerError)
				}))
				request := httptest.NewRequest(route.method, route.path, nil)
				if route.referer != "" {
					request.Header.Set("Referer", route.referer)
				}
				recorder := httptest.NewRecorder()
				if failure == "panic" {
					require.PanicsWithValue(t, panicValue, func() { handler.ServeHTTP(recorder, request) })
				} else {
					handler.ServeHTTP(recorder, request)
					assert.Equal(t, http.StatusInternalServerError, recorder.Code)
				}
				assert.Equal(t, route.path, request.URL.Path)
				assert.Equal(t, route.path, request.RequestURI)
				assert.Equal(t, route.referer, request.Referer())

				events := transport.Events()
				require.Len(t, events, 1)
				event := events[0]
				payload, err := json.Marshal(event)
				require.NoError(t, err)
				require.False(t, bytes.Contains(payload, []byte(credential)), "Sentry event contains the path credential")
				require.NotNil(t, event.Request)
				assert.Equal(t, "http://example.com"+route.redacted, event.Request.URL)
				assert.Equal(t, "500", event.Tags["status"])
				if failure == "500" {
					assert.Equal(t, "HTTP 500 "+route.redacted, event.Message)
				}
			})
		}
	}
}

func TestLoggingMiddleware_RedactsWebhookCredentials(t *testing.T) {
	const base = "/custom/api/v1"
	const mount = base + "/integrations/{integrationID}"
	const panicValue = "webhook handler panic"
	privateValue := uuid.NewString()
	integrationPath := base + "/integrations/" + privateValue + "-path"
	query := "token=" + privateValue + "-query&source=callback"
	body := privateValue + "-body"
	deliveryID := uuid.NewString()

	for _, tc := range []struct {
		path, template, routeName string
		panics                    bool
	}{
		{integrationPath + "/events", mount, IntegrationRequestRoute, false},
		{integrationPath + "/cloud-build-events", mount, IntegrationRequestRoute, false},
		{integrationPath + "/artifact-push-events", mount, IntegrationRequestRoute, false},
		{integrationPath + "/artifact-analysis-events", mount, IntegrationRequestRoute, false},
		{integrationPath + "/pubsub-events", mount, IntegrationRequestRoute, false},
		{integrationPath + "/webhook", mount, IntegrationRequestRoute, true},
		{integrationPath + "/interactions", mount, IntegrationRequestRoute, false},
		{integrationPath + "/messages", mount, IntegrationRequestRoute, false},
		{base + "/bitbucket/forge/lifecycle", "", "", false},
		{base + "/bitbucket/forge/events", "", "", true},
		{base + "/bitbucket/forge/scheduled", "", "", false},
		{base + "/bitbucket/forge/bootstrap", "", "", false},
		{base + "/bitbucket/forge/uninstall", "", "", false},
		{base + "/github/app/webhook", "", "", true},
		{base + "/sentry/app/webhook", "", "", true},
		{base + "/linear/webhook", "", "", false},
		{"/api/v1/polar/webhooks", "", "", false},
	} {
		t.Run(strings.TrimPrefix(strings.TrimPrefix(tc.path, base), "/"), func(t *testing.T) {
			capture := sentrytest.BindHub(t)
			scope := sentry.CurrentHub().PushScope()
			t.Cleanup(sentry.CurrentHub().PopScope)
			scope.SetRequestBody([]byte(privateValue + "-buffered-body"))

			request := httptest.NewRequest(http.MethodPost, tc.path+"?"+query, strings.NewReader(body))
			originalBody := request.Body
			for name, value := range map[string]string{
				"X-Gitlab-Token":        privateValue + "-gitlab-token",
				"X-Hub-Signature-256":   privateValue + "-github-signature",
				"X-Forge-OAuth-System":  privateValue + "-forge-token",
				"Sentry-Hook-Signature": privateValue + "-sentry-signature",
				"Webhook-Signature":     privateValue + "-polar-signature",
				"X-Custom-Auth":         privateValue + "-custom-token",
				"Authorization":         "Bearer " + privateValue + "-authorization",
				"Cookie":                "session=" + privateValue + "-cookie",
				"X-Request-Id":          privateValue + "-correlation-token",
			} {
				request.Header.Set(name, value)
			}
			request.Header.Set("X-GitHub-Delivery", deliveryID)
			originalHeaders := request.Header.Clone()
			logger, _ := newJSONLogger()
			router := mux.NewRouter()
			router.Use(LoggingMiddleware(logger))
			var handledRequest *http.Request
			handler := func(w http.ResponseWriter, r *http.Request) {
				handledRequest = r
				if tc.panics {
					panic(panicValue)
				}
				w.WriteHeader(http.StatusInternalServerError)
			}
			wantRoute := tc.path
			if tc.routeName != "" {
				router.PathPrefix(tc.template).HandlerFunc(handler).Methods(http.MethodPost).Name(tc.routeName)
				wantRoute = tc.template + strings.TrimPrefix(tc.path, integrationPath)
			} else {
				router.HandleFunc(tc.path, handler).Methods(http.MethodPost)
			}

			recorder := httptest.NewRecorder()
			if tc.panics {
				require.PanicsWithValue(t, panicValue, func() { router.ServeHTTP(recorder, request) })
			} else {
				router.ServeHTTP(recorder, request)
				assert.Equal(t, http.StatusInternalServerError, recorder.Code)
			}
			require.NotNil(t, handledRequest)
			for _, r := range []*http.Request{request, handledRequest} {
				assert.Equal(t, originalHeaders, r.Header)
				assert.Equal(t, query, r.URL.RawQuery)
				assert.Equal(t, tc.path+"?"+query, r.RequestURI)
				assert.True(t, r.Body == originalBody, "reporting replaced the live body")
			}
			readBody, err := io.ReadAll(handledRequest.Body)
			require.NoError(t, err)
			assert.Equal(t, body, string(readBody))

			events := capture.Events()
			require.Len(t, events, 1)
			event := events[0]
			payload, err := json.Marshal(event)
			require.NoError(t, err)
			assert.False(t, bytes.Contains(payload, []byte(privateValue)), "Sentry event contains a private request value")
			assert.Equal(t, "500", event.Tags["status"])
			require.NotNil(t, event.Request)
			assert.Equal(t, wantRoute, event.Request.URL)
			assert.Equal(t, http.MethodPost, event.Request.Method)
			assert.Empty(t, event.Request.QueryString)
			assert.Equal(t, deliveryID, event.Request.Headers["X-Github-Delivery"])
			if tc.panics {
				assert.Contains(t, string(payload), panicValue)
			} else {
				assert.Equal(t, "HTTP 500 "+wantRoute, event.Message)
			}
		})
	}
}

func TestLoggingMiddleware_RedactsIntegrationOAuthQueries(t *testing.T) {
	const callbackQuery = "code=synthetic-oauth-code&state=synthetic-oauth-state&grant=synthetic-oauth-grant"
	const safeQuery = "source=test"
	const panicValue = "callback handler panic"
	const integrationPath = "/custom/api/v1/integrations/a2c704af-35d6-4074-b4d5-f10c5e1956fd"
	const integrationMount = "/custom/api/v1/integrations/{integrationID}"

	for _, tc := range []struct {
		path      string
		routeName string
		mount     string
		wantQuery string
		panics    bool
	}{
		{path: "/api/v1/sentry/app/setup", routeName: SentryAppSetupRoute},
		{path: "/api/v1/jira/oauth/callback", routeName: JiraOAuthCallbackRoute},
		{path: "/custom/api/v1/linear/oauth/callback", routeName: LinearOAuthCallbackRoute},
		{path: integrationPath + "/setup", routeName: IntegrationRequestRoute, mount: integrationMount},
		{path: integrationPath + "/redirect", routeName: IntegrationRequestRoute, mount: integrationMount},
		{path: integrationPath + "/callback", routeName: IntegrationRequestRoute, mount: integrationMount},
		{path: integrationPath + "/callback", routeName: IntegrationRequestRoute, mount: integrationMount, panics: true},
		{path: integrationPath + "/install", routeName: IntegrationRequestRoute, mount: integrationMount, wantQuery: safeQuery},
		{path: "/api/v1/sentry/app/install", wantQuery: safeQuery},
		{path: "/unrelated/callback", wantQuery: safeQuery},
	} {
		name := strings.TrimPrefix(tc.path, "/")
		if tc.panics {
			name += "/panic"
		}
		t.Run(name, func(t *testing.T) {
			capture := sentrytest.BindHub(t)
			logger, _ := newJSONLogger()
			router := mux.NewRouter()
			router.Use(LoggingMiddleware(logger))
			query := callbackQuery
			if tc.wantQuery != "" {
				query = tc.wantQuery
			}
			target := tc.path + "?" + query
			assertOriginal := func(r *http.Request) {
				assert.Equal(t, query, r.URL.RawQuery)
				assert.Equal(t, target, r.RequestURI)
			}
			var handledRequest *http.Request
			handler := func(w http.ResponseWriter, r *http.Request) {
				handledRequest = r
				assertOriginal(r)
				if tc.panics {
					panic(panicValue)
				}
				w.WriteHeader(http.StatusInternalServerError)
			}
			if tc.mount != "" {
				router.PathPrefix(tc.mount).HandlerFunc(handler).Methods(http.MethodGet, http.MethodPost).Name(tc.routeName)
			} else {
				router.HandleFunc(tc.path, handler).Methods(http.MethodGet).Name(tc.routeName)
			}

			request := httptest.NewRequest(http.MethodGet, target, nil)
			recorder := httptest.NewRecorder()
			if tc.panics {
				require.PanicsWithValue(t, panicValue, func() { router.ServeHTTP(recorder, request) })
			} else {
				router.ServeHTTP(recorder, request)
				require.Equal(t, http.StatusInternalServerError, recorder.Code)
			}
			require.NotNil(t, handledRequest)
			assertOriginal(handledRequest)
			assertOriginal(request)

			events := capture.Events()
			require.Len(t, events, 1)
			event := events[0]
			require.NotNil(t, event.Request)
			assert.Equal(t, "http://example.com"+tc.path, event.Request.URL)
			assert.Equal(t, "500", event.Tags["status"])
			assert.Equal(t, tc.wantQuery, event.Request.QueryString)
			payload, err := json.Marshal(event)
			require.NoError(t, err)
			assert.False(t, bytes.Contains(payload, []byte("synthetic-oauth-")), "Sentry event contains a callback credential")
		})
	}
}

func TestLoggingMiddleware_RedactsGitHubAppCreationPanic(t *testing.T) {
	const path = "/custom/api/v1/github/app/created"
	const query = "code=dummy-setup-code&state=dummy-signed-state"
	const panicValue = "callback handler panic"
	capture := sentrytest.BindHub(t)
	logger, _ := newJSONLogger()
	router := mux.NewRouter()
	router.Use(LoggingMiddleware(logger))
	var handledRequest *http.Request
	router.HandleFunc(path, func(_ http.ResponseWriter, r *http.Request) {
		handledRequest = r
		assert.Equal(t, query, r.URL.RawQuery)
		assert.Equal(t, path+"?"+query, r.RequestURI)
		panic(panicValue)
	}).Methods(http.MethodGet).Name(GitHubAppCreatedRoute)

	request := httptest.NewRequest(http.MethodGet, path+"?"+query, nil)
	require.PanicsWithValue(t, panicValue, func() { router.ServeHTTP(httptest.NewRecorder(), request) })
	require.NotNil(t, handledRequest)
	assert.Equal(t, query, handledRequest.URL.RawQuery)
	assert.Equal(t, path+"?"+query, handledRequest.RequestURI)

	events := capture.Events()
	require.Len(t, events, 1)
	event := events[0]
	require.NotNil(t, event.Request)
	assert.Equal(t, "http://example.com"+path, event.Request.URL)
	assert.Equal(t, "500", event.Tags["status"])
	assert.Empty(t, event.Request.QueryString)
	payload, err := json.Marshal(event)
	require.NoError(t, err)
	assert.False(t, bytes.Contains(payload, []byte("dummy-setup-code")), "Sentry event contains the conversion code")
	assert.False(t, bytes.Contains(payload, []byte("dummy-signed-state")), "Sentry event contains the callback state")
}

func bindMiddlewareSentryHub(t *testing.T) *memorySentryTransport {
	t.Helper()
	transport := &memorySentryTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:       "https://public@localhost/1",
		Transport: transport,
	})
	require.NoError(t, err)
	hub := sentry.CurrentHub()
	previous := hub.Client()
	hub.BindClient(client)
	t.Cleanup(func() {
		hub.BindClient(previous)
	})
	return transport
}

type memorySentryTransport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (t *memorySentryTransport) Configure(sentry.ClientOptions) {}

func (t *memorySentryTransport) Flush(time.Duration) bool { return true }

func (t *memorySentryTransport) SendEvent(event *sentry.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	clone := *event
	t.events = append(t.events, &clone)
}

func (t *memorySentryTransport) Events() []*sentry.Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]*sentry.Event, len(t.events))
	copy(out, t.events)
	return out
}

func newJSONLogger() (*log.Logger, *bytes.Buffer) {
	logger := log.New()
	buffer := &bytes.Buffer{}
	logger.SetOutput(buffer)
	logger.SetFormatter(&log.JSONFormatter{})
	return logger, buffer
}

func decodeLogLine(t *testing.T, raw string) map[string]any {
	t.Helper()

	payload := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(raw), &payload))
	return payload
}
