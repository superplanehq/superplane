package middleware

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestLoggingMiddleware_OnlySendsApprovedWebhookHeadersToSentry(t *testing.T) {
	const path = "/webhooks/test-delivery"
	const panicValue = "webhook handler panic"
	for _, tc := range []struct {
		name        string
		contentType string
		forwarded   string
		wantScheme  string
		wantHeaders map[string]string
	}{
		{
			name:        "normalized JSON over HTTPS",
			contentType: "Application/JSON; profile=synthetic-json-parameter",
			forwarded:   "https",
			wantScheme:  "https",
			wantHeaders: map[string]string{
				"Host":              "example.com",
				"Content-Type":      "application/json",
				"X-Forwarded-Proto": "https",
			},
		},
		{
			name:        "credentials in diagnostic headers",
			contentType: "synthetic-content-type-token",
			forwarded:   "synthetic-forwarded-proto-token",
			wantScheme:  "http",
			wantHeaders: map[string]string{"Host": "example.com"},
		},
	} {
		for _, failure := range []string{"500", "panic"} {
			t.Run(tc.name+"/"+failure, func(t *testing.T) {
				capture := sentrytest.BindHub(t)
				logger, _ := newJSONLogger()
				request := httptest.NewRequest(http.MethodPost, path, nil)
				request.Header.Set("X-Webhook-Secret", "synthetic-azure-secret")
				request.Header.Set("X-Workspace-Token", "synthetic-workspace-token")
				request.Header.Set("Authorization", "Bearer synthetic-bearer-token")
				request.Header.Set("Cookie", "session=synthetic-cookie-token")
				request.Header.Set("Content-Type", tc.contentType)
				request.Header.Set("X-Forwarded-Proto", tc.forwarded)
				originalHeaders := request.Header.Clone()

				var handled *http.Request
				handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					handled = r
					assert.Equal(t, originalHeaders, r.Header)
					if failure == "panic" {
						panic(panicValue)
					}
					w.WriteHeader(http.StatusInternalServerError)
				}))
				response := httptest.NewRecorder()
				if failure == "panic" {
					require.PanicsWithValue(t, panicValue, func() { handler.ServeHTTP(response, request) })
				} else {
					handler.ServeHTTP(response, request)
					require.Equal(t, http.StatusInternalServerError, response.Code)
				}
				require.NotNil(t, handled)
				assert.Equal(t, originalHeaders, handled.Header)
				assert.Equal(t, originalHeaders, request.Header)

				events := capture.Events()
				require.Len(t, events, 1)
				event := events[0]
				require.NotNil(t, event.Request)
				assert.Equal(t, tc.wantHeaders, event.Request.Headers)
				assert.Equal(t, tc.wantScheme+"://example.com"+path, event.Request.URL)
				payload, err := json.Marshal(event)
				require.NoError(t, err)
				assert.False(t, bytes.Contains(payload, []byte("synthetic-")), "Sentry event contains an original header value")
			})
		}
	}
}

func TestLoggingMiddleware_RedactsPasswordLoginCredentials(t *testing.T) {
	const redirect = "/invitations/test-invitation-token"
	const form = "email=login-test%40example.com&password=test-login-password"
	capture := sentrytest.BindHub(t)
	sentry.CurrentHub().PushScope().SetRequestBody([]byte(form))
	t.Cleanup(func() { sentry.CurrentHub().PopScope() })

	logger, _ := newJSONLogger()
	var handled *http.Request
	handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handled = r
		require.NoError(t, r.ParseForm())
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	request := httptest.NewRequest(http.MethodPost, "/login?redirect="+url.QueryEscape(redirect), strings.NewReader(form))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Equal(t, redirect, handled.URL.Query().Get("redirect"))
	assert.Equal(t, "test-login-password", handled.PostForm.Get("password"))
	events := capture.Events()
	require.Len(t, events, 1)
	require.NotNil(t, events[0].Request)
	assert.Equal(t, "http://example.com/login", events[0].Request.URL)
	assert.Empty(t, events[0].Request.QueryString)
	assert.Empty(t, events[0].Request.Data)
}

func TestLoggingMiddleware_RedactsLinkCredentialsInSentry(t *testing.T) {
	const pathCredential = "dummy-path-credential"
	const queryCredential = "dummy-query-credential"
	const safeQuery = "source=test"
	const panicValue = "middleware test panic"
	badgeQuery := safeQuery + "&link=" + url.QueryEscape("/api/v1/public/badges/"+queryCredential+".svg")
	artifactQuery := safeQuery + "&link=" + url.QueryEscape("/api/v1/public/artifacts/"+queryCredential+"/report.pdf")
	verifyQuery := safeQuery + "&token=" + queryCredential
	callbackQuery := "code=" + queryCredential + "&state=" + queryCredential
	routes := []struct {
		name      string
		method    string
		path      string
		redacted  string
		referer   string
		query     string
		wantQuery string
	}{
		{"invitation", http.MethodPost, "/api/v1/invitations/" + pathCredential + "/accept", "/api/v1/invitations/[redacted]/accept", "http://example.com/invitations/" + pathCredential, safeQuery, safeQuery},
		{"invite link", http.MethodPost, "/api/v1/invite-links/" + pathCredential + "/accept", "/api/v1/invite-links/[redacted]/accept", "http://example.com/invite/" + pathCredential, "", ""},
		{"account from invitation page", http.MethodGet, "/account", "/account", "http://example.com/invitations/" + pathCredential, "", ""},
		{"auth config from invitation login", http.MethodGet, "/auth/config", "/auth/config", "http://example.com/login?redirect=%2Finvitations%2F" + pathCredential, "", ""},
		{"badge", http.MethodGet, "/api/v1/public/badges/" + pathCredential + ".svg", "/api/v1/public/badges/[redacted]", "", badgeQuery, ""},
		{"artifact GET", http.MethodGet, "/api/v1/public/artifacts/" + pathCredential + "/report.pdf", "/api/v1/public/artifacts/[redacted]/report.pdf", "", artifactQuery, ""},
		{"artifact HEAD", http.MethodHead, "/api/v1/public/artifacts/" + pathCredential + "/report.pdf", "/api/v1/public/artifacts/[redacted]/report.pdf", "", artifactQuery, ""},
		{"magic link GET", http.MethodGet, "/auth/magic-code/verify", "/auth/magic-code/verify", "", verifyQuery, ""},
		{"magic code POST", http.MethodPost, "/auth/magic-code/verify", "/auth/magic-code/verify", "", verifyQuery, ""},
		{"OAuth sign-in callback", http.MethodGet, "/auth/github/callback", "/auth/github/callback", "", callbackQuery, ""},
		{"SSO sign-in callback", http.MethodGet, "/auth/sso/connection/callback", "/auth/sso/connection/callback", "", callbackQuery, ""},
		{"unrelated badge prefix", http.MethodGet, "/api/v1/public/badges-preview", "/api/v1/public/badges-preview", "", safeQuery, safeQuery},
		{"unrelated artifact prefix", http.MethodGet, "/api/v1/public/artifacts-preview", "/api/v1/public/artifacts-preview", "", safeQuery, safeQuery},
		{"unrelated verification prefix", http.MethodGet, "/auth/magic-code/verify-preview", "/auth/magic-code/verify-preview", "", safeQuery, safeQuery},
		{"unrelated sign-in route", http.MethodGet, "/auth/github/callback-preview", "/auth/github/callback-preview", "", safeQuery, safeQuery},
	}
	for _, route := range routes {
		for _, failure := range []string{"500", "panic"} {
			t.Run(route.name+"/"+failure, func(t *testing.T) {
				transport := bindMiddlewareSentryHub(t)
				logger, _ := newJSONLogger()
				target := route.path
				if route.query != "" {
					target += "?" + route.query
				}
				request := httptest.NewRequest(route.method, target, nil)
				if route.referer != "" {
					request.Header.Set("Referer", route.referer)
				}
				originalURL := *request.URL
				assertOriginal := func(r *http.Request) {
					assert.Equal(t, originalURL, *r.URL)
					assert.Equal(t, target, r.RequestURI)
					assert.Equal(t, route.referer, r.Referer())
				}
				var handledRequest *http.Request
				handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					handledRequest = r
					assertOriginal(r)
					if failure == "panic" {
						panic(panicValue)
					}
					w.WriteHeader(http.StatusInternalServerError)
				}))
				recorder := httptest.NewRecorder()
				if failure == "panic" {
					require.PanicsWithValue(t, panicValue, func() { handler.ServeHTTP(recorder, request) })
				} else {
					handler.ServeHTTP(recorder, request)
					assert.Equal(t, http.StatusInternalServerError, recorder.Code)
				}
				require.NotNil(t, handledRequest)
				assertOriginal(handledRequest)
				assertOriginal(request)

				events := transport.Events()
				require.Len(t, events, 1)
				event := events[0]
				require.NotNil(t, event.Request)
				assert.Equal(t, "http://example.com"+route.redacted, event.Request.URL)
				assert.Equal(t, "500", event.Tags["status"])
				assert.Equal(t, route.wantQuery, event.Request.QueryString)
				payload, err := json.Marshal(event)
				require.NoError(t, err)
				assert.False(t, bytes.Contains(payload, []byte(pathCredential)), "Sentry event contains the path credential")
				assert.False(t, bytes.Contains(payload, []byte(queryCredential)), "Sentry event contains the query credential")
				if failure == "500" {
					assert.Equal(t, "HTTP 500 "+route.redacted, event.Message)
				}
			})
		}
	}
}

func TestLoggingMiddleware_RedactsProviderCallbackCredentials(t *testing.T) {
	const integrationPath = "/api/v1/integrations/a2c704af-35d6-4074-b4d5-f10c5e1956fd"
	const forgeHeader = "X-Forge-OAuth-System"
	const dummyCredential = "dummy-callback-credential"
	const secondCredential = "another-dummy-query-credential"
	const harmlessQuery = "source=test&source=callback"
	const panicValue = "callback handler panic"

	paths := []string{
		integrationPath + "/events",
		integrationPath + "/cloud-build-events",
		integrationPath + "/artifact-push-events",
		integrationPath + "/artifact-analysis-events",
		integrationPath + "/pubsub-events",
		"/api/v1/bitbucket/forge/lifecycle",
		"/api/v1/bitbucket/forge/events",
		"/api/v1/bitbucket/forge/scheduled",
		"/api/v1/bitbucket/forge/bootstrap",
		"/api/v1/bitbucket/forge/uninstall",
	}
	for _, path := range paths {
		for _, failure := range []string{"HTTP 500", "panic"} {
			t.Run(strings.TrimPrefix(path, "/api/v1/")+"/"+failure, func(t *testing.T) {
				transport := bindMiddlewareSentryHub(t)
				logger, _ := newJSONLogger()
				target := path + "?" + harmlessQuery
				queryCredential := strings.HasPrefix(path, integrationPath+"/")
				if queryCredential {
					target += "&token=" + dummyCredential + "&token=" + secondCredential
				}
				request := httptest.NewRequest(http.MethodPost, target, nil)
				if !queryCredential {
					request.Header.Set(forgeHeader, dummyCredential)
				}
				originalQuery := request.URL.RawQuery
				originalHeader := request.Header.Get(forgeHeader)
				assertOriginal := func(r *http.Request) {
					assert.Equal(t, originalQuery, r.URL.RawQuery)
					assert.Equal(t, target, r.RequestURI)
					assert.Equal(t, originalHeader, r.Header.Get(forgeHeader))
				}
				var handledRequest *http.Request
				handler := LoggingMiddleware(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					handledRequest = r
					assertOriginal(r)
					if failure == "panic" {
						panic(panicValue)
					}
					w.WriteHeader(http.StatusInternalServerError)
				}))
				recorder := httptest.NewRecorder()
				if failure == "panic" {
					require.PanicsWithValue(t, panicValue, func() { handler.ServeHTTP(recorder, request) })
				} else {
					handler.ServeHTTP(recorder, request)
					require.Equal(t, http.StatusInternalServerError, recorder.Code)
				}
				assertOriginal(request)
				require.NotNil(t, handledRequest)
				assertOriginal(handledRequest)

				events := transport.Events()
				require.Len(t, events, 1)
				event := events[0]
				payload, err := json.Marshal(event)
				require.NoError(t, err)
				assert.False(t, bytes.Contains(payload, []byte(dummyCredential)), "Sentry event contains the callback credential")
				assert.False(t, bytes.Contains(payload, []byte(secondCredential)), "Sentry event contains the second query credential")
				assert.Equal(t, "500", event.Tags["status"])
				require.NotNil(t, event.Request)
				assert.Equal(t, "http://example.com"+path, event.Request.URL)
				query, err := url.ParseQuery(event.Request.QueryString)
				require.NoError(t, err)
				assert.Equal(t, []string{"test", "callback"}, query["source"])
				assert.NotContains(t, query, "token")
			})
		}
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
