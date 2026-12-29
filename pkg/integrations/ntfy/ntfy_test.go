package ntfy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__NTFY__Sync(t *testing.T) {
	integration := &NTFY{}

	t.Run("default server URL and no token -> health check", func(t *testing.T) {
		var path string
		var authorization string

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			authorization = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"healthy":true}`))
		}))
		defer server.Close()

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"serverURL": server.URL,
			},
		}

		err := integration.Sync(core.SyncContext{
			Configuration: integrationCtx.Configuration,
			HTTP:          server.Client(),
			Integration:   integrationCtx,
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", integrationCtx.State)
		assert.Equal(t, "/v1/health", path)
		assert.Empty(t, authorization)
	})

	t.Run("empty server URL uses the default ntfy.sh URL", func(t *testing.T) {
		client, err := NewClient(&http.Client{}, &contexts.IntegrationContext{
			Configuration: map[string]any{},
		})
		require.NoError(t, err)
		assert.Equal(t, defaultServerURL, client.ServerURL)
	})

	t.Run("token -> account check with bearer authorization", func(t *testing.T) {
		var path string
		var authorization string

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			authorization = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"username":"shahzain"}`))
		}))
		defer server.Close()

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"serverURL":   server.URL,
				"accessToken": "tk_secret",
			},
		}

		err := integration.Sync(core.SyncContext{
			Configuration: integrationCtx.Configuration,
			HTTP:          server.Client(),
			Integration:   integrationCtx,
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", integrationCtx.State)
		assert.Equal(t, "/v1/account", path)
		assert.Equal(t, "Bearer tk_secret", authorization)
	})

	t.Run("unauthorized token -> error and not ready", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		}))
		defer server.Close()

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"serverURL":   server.URL,
				"accessToken": "tk_bad",
			},
		}

		err := integration.Sync(core.SyncContext{
			Configuration: integrationCtx.Configuration,
			HTTP:          server.Client(),
			Integration:   integrationCtx,
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "ntfy connection test failed")
		assert.Contains(t, err.Error(), "status 401")
		assert.NotEqual(t, "ready", integrationCtx.State)
	})

	t.Run("invalid server URL -> error", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"serverURL": "ftp://ntfy.example.com",
			},
		}

		err := integration.Sync(core.SyncContext{
			Configuration: integrationCtx.Configuration,
			HTTP:          &http.Client{},
			Integration:   integrationCtx,
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "server URL must use http or https")
		assert.NotEqual(t, "ready", integrationCtx.State)
	})
}

func Test__SendNotification__Setup(t *testing.T) {
	component := &SendNotification{}

	t.Run("topic is required", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"topic":   "",
				"message": "Build failed",
			},
		})
		require.ErrorContains(t, err, "topic is required")
	})

	t.Run("message is required", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"topic":   "superplane-alerts",
				"message": "   ",
			},
		})
		require.ErrorContains(t, err, "message is required")
	})

	t.Run("priority must be between 1 and 5", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"topic":    "superplane-alerts",
				"message":  "Build failed",
				"priority": "9",
			},
		})
		require.ErrorContains(t, err, "priority must be between 1 and 5")
	})

	t.Run("valid configuration", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"topic":    "superplane-alerts",
				"message":  "Build failed on main",
				"title":    "CI",
				"priority": "4",
				"tags":     "warning,skull",
				"clickURL": "https://example.com/run",
			},
		})
		require.NoError(t, err)
	})
}

func Test__SendNotification__Execute(t *testing.T) {
	component := &SendNotification{}

	t.Run("maps configuration to ntfy headers and bearer auth", func(t *testing.T) {
		var method string
		var path string
		var title string
		var priority string
		var tags string
		var click string
		var authorization string
		var contentType string
		var body string

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method = r.Method
			path = r.URL.Path
			title = r.Header.Get("Title")
			priority = r.Header.Get("Priority")
			tags = r.Header.Get("Tags")
			click = r.Header.Get("Click")
			authorization = r.Header.Get("Authorization")
			contentType = r.Header.Get("Content-Type")
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"abc123","time":1767000000,"event":"message","topic":"superplane-alerts","title":"CI","message":"Build failed on main","priority":4,"tags":["warning","skull"],"click":"https://example.com/run"}`))
		}))
		defer server.Close()

		execCtx := &contexts.ExecutionStateContext{}
		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"topic":    "superplane-alerts",
				"message":  "Build failed on main",
				"title":    "CI",
				"priority": "4",
				"tags":     "warning,skull",
				"clickURL": "https://example.com/run",
			},
			HTTP: server.Client(),
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverURL":   server.URL,
					"accessToken": "tk_secret",
				},
			},
			ExecutionState: execCtx,
		})

		require.NoError(t, err)
		assert.Equal(t, http.MethodPost, method)
		assert.Equal(t, "/superplane-alerts", path)
		assert.Equal(t, "text/plain; charset=utf-8", contentType)
		assert.Equal(t, "CI", title)
		assert.Equal(t, "4", priority)
		assert.Equal(t, "warning,skull", tags)
		assert.Equal(t, "https://example.com/run", click)
		assert.Equal(t, "Bearer tk_secret", authorization)
		assert.Equal(t, "Build failed on main", body)

		assert.True(t, execCtx.Finished)
		assert.True(t, execCtx.Passed)
		assert.Equal(t, "ntfy.notification.sent", execCtx.Type)
		require.Len(t, execCtx.Payloads, 1)

		wrapped, ok := execCtx.Payloads[0].(map[string]any)
		require.True(t, ok)
		payload, ok := wrapped["data"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "superplane-alerts", payload["topic"])
		assert.Equal(t, "Build failed on main", payload["message"])
		assert.Equal(t, "CI", payload["title"])
		assert.Equal(t, "4", payload["priority"])
		assert.Equal(t, "warning,skull", payload["tags"])
		assert.Equal(t, "https://example.com/run", payload["clickURL"])
		assert.Equal(t, "abc123", payload["id"])
	})

	t.Run("minimal configuration without token", func(t *testing.T) {
		var path string
		var headers http.Header

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			headers = r.Header.Clone()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer server.Close()

		execCtx := &contexts.ExecutionStateContext{}
		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"topic":   "superplane-alerts",
				"message": "Hello",
			},
			HTTP: server.Client(),
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverURL": server.URL,
				},
			},
			ExecutionState: execCtx,
		})

		require.NoError(t, err)
		assert.Equal(t, "/superplane-alerts", path)
		assert.Empty(t, headers.Get("Authorization"))
		assert.Empty(t, headers.Get("Title"))
		assert.Empty(t, headers.Get("Priority"))
		assert.Empty(t, headers.Get("Tags"))
		assert.Empty(t, headers.Get("Click"))
		assert.Equal(t, "text/plain; charset=utf-8", headers.Get("Content-Type"))
	})

	t.Run("non-2xx response -> error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden"}`))
		}))
		defer server.Close()

		execCtx := &contexts.ExecutionStateContext{}
		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"topic":   "superplane-alerts",
				"message": "Hello",
			},
			HTTP: server.Client(),
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverURL": server.URL,
				},
			},
			ExecutionState: execCtx,
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to send notification")
		assert.Contains(t, err.Error(), "status 403")
		assert.Contains(t, err.Error(), "forbidden")
		assert.Empty(t, execCtx.Payloads)
	})

	t.Run("missing message -> error", func(t *testing.T) {
		execCtx := &contexts.ExecutionStateContext{}
		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"topic":   "superplane-alerts",
				"message": "",
			},
			Integration:    &contexts.IntegrationContext{Configuration: map[string]any{}},
			ExecutionState: execCtx,
		})
		require.ErrorContains(t, err, "message is required")
	})
}

func Test__NTFY__Registration(t *testing.T) {
	integration := &NTFY{}
	assert.Equal(t, "ntfy", integration.Name())
	assert.Equal(t, "ntfy", integration.Label())
	require.Len(t, integration.Actions(), 1)
	assert.Equal(t, "ntfy.sendNotification", integration.Actions()[0].Name())
	assert.Empty(t, integration.Triggers())
	assert.True(t, strings.Contains(integration.Actions()[0].Documentation(), "Send Notification"))
}
