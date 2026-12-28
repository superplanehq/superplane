package dash0

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__buildNotificationChannelDefinition(t *testing.T) {
	def := buildNotificationChannelDefinition("SuperPlane (test)", "https://hooks.example.com/webhook", "dummy-secret")

	assert.Equal(t, "Dash0NotificationChannel", def.Kind)
	assert.Equal(t, "SuperPlane (test)", def.Metadata.Name)
	assert.Equal(t, "webhook", def.Spec.Type)
	assert.Equal(t, "https://hooks.example.com/webhook", def.Spec.Config.URL)
	require.NotNil(t, def.Spec.Routing)
	assert.Empty(t, def.Spec.Routing.Assets)
	require.Len(t, def.Spec.Routing.Filters, 1)
	require.Len(t, def.Spec.Routing.Filters[0], 1)
	assert.Equal(t, "dash0.failed_check.max_status", def.Spec.Routing.Filters[0][0].Key)
	assert.Equal(t, "is_any", def.Spec.Routing.Filters[0][0].Operator)
}

func Test__Client__CreateNotificationChannel(t *testing.T) {
	httpContext := &contexts.HTTPContext{
		Responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"kind": "Dash0NotificationChannel",
					"metadata": {
						"name": "SuperPlane (test)",
						"labels": { "dash0.com/id": "channel-uuid-123" }
					},
					"spec": { "type": "webhook", "config": { "url": "https://hooks.example.com/webhook" } }
				}`)),
			},
		},
	}

	integrationCtx := &contexts.IntegrationContext{
		Configuration: map[string]any{
			"apiToken": "token123",
			"baseURL":  "https://api.us-west-2.aws.dash0.com",
		},
	}

	client, err := NewClient(httpContext, integrationCtx)
	require.NoError(t, err)

	id, err := client.CreateNotificationChannel("SuperPlane (test)", "https://hooks.example.com/webhook", "dummy-secret")
	require.NoError(t, err)
	assert.Equal(t, "channel-uuid-123", id)

	require.Len(t, httpContext.Requests, 1)
	assert.Equal(t, http.MethodPost, httpContext.Requests[0].Method)
	assert.Contains(t, httpContext.Requests[0].URL.String(), "/api/notification-channels")

	body, err := io.ReadAll(httpContext.Requests[0].Body)
	require.NoError(t, err)

	var sent NotificationChannelDefinition
	require.NoError(t, json.Unmarshal(body, &sent))
	assert.Equal(t, "is_any", sent.Spec.Routing.Filters[0][0].Operator)
	assert.Equal(t, "dummy-secret", sent.Spec.Config.Headers["X-SuperPlane-Webhook-Secret"])
}

func Test__Client__ListNotificationChannels(t *testing.T) {
	httpContext := &contexts.HTTPContext{
		Responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`[
					{
						"kind": "Dash0NotificationChannel",
						"metadata": {
							"name": "SuperPlane (abc)",
							"labels": { "dash0.com/id": "id-1" }
						},
						"spec": { "type": "webhook", "config": { "url": "https://example.com" } }
					}
				]`)),
			},
		},
	}

	integrationCtx := &contexts.IntegrationContext{
		Configuration: map[string]any{
			"apiToken": "token123",
			"baseURL":  "https://api.us-west-2.aws.dash0.com",
		},
	}

	client, err := NewClient(httpContext, integrationCtx)
	require.NoError(t, err)

	channels, err := client.ListNotificationChannels()
	require.NoError(t, err)
	require.Len(t, channels, 1)
	assert.Equal(t, "id-1", channels[0].ID)
	assert.Equal(t, "SuperPlane (abc)", channels[0].Name)
}

func Test__Client__UpdateNotificationChannel(t *testing.T) {
	const existing = `{
		"kind":"Dash0NotificationChannel",
		"metadata":{"name":"Custom name","labels":{"dash0.com/id":"channel-uuid-123","dash0.com/origin":"custom"}},
		"spec":{"type":"webhook","config":{"url":"https://hooks.example.com/old","headers":{"X-Custom":"keep","x-superplane-webhook-secret":"stale"}},
		"routing":{"assets":[{"kind":"check_rule","id":"asset-1"}],"filters":[[{"key":"service.name","operator":"equals","value":"checkout"}]]}}
	}`
	httpContext := &contexts.HTTPContext{
		Responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(existing))},
			{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			},
		},
	}

	integrationCtx := &contexts.IntegrationContext{
		Configuration: map[string]any{
			"apiToken": "token123",
			"baseURL":  "https://api.us-west-2.aws.dash0.com",
		},
	}

	client, err := NewClient(httpContext, integrationCtx)
	require.NoError(t, err)

	err = client.UpdateNotificationChannel("channel-uuid-123", "https://hooks.example.com/new", "dummy-secret")
	require.NoError(t, err)

	require.Len(t, httpContext.Requests, 2)
	assert.Equal(t, http.MethodGet, httpContext.Requests[0].Method)
	assert.Equal(t, http.MethodPut, httpContext.Requests[1].Method)
	assert.Equal(t, "/api/notification-channels/channel-uuid-123", httpContext.Requests[0].URL.Path)
	assert.Equal(t, httpContext.Requests[0].URL.Path, httpContext.Requests[1].URL.Path)
	sent, err := io.ReadAll(httpContext.Requests[1].Body)
	require.NoError(t, err)
	expected := strings.Replace(existing, "/old", "/new", 1)
	expected = strings.Replace(expected, `"x-superplane-webhook-secret":"stale"`, `"X-SuperPlane-Webhook-Secret":"dummy-secret"`, 1)
	assert.JSONEq(t, expected, string(sent))
}

type notificationChannelHTTPFunc func(*http.Request) (*http.Response, error)

func (f notificationChannelHTTPFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDash0SyncRetriesTransientChannelUpdateFailures(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		transportError error
		readError      error
		retry          bool
	}{
		{name: "connection reset", transportError: syscall.ECONNRESET, retry: true},
		{name: "connection refused", transportError: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, retry: true},
		{name: "temporary DNS failure", transportError: &net.DNSError{Name: "dash0.invalid", Err: "server misbehaving", IsTemporary: true}, retry: true},
		{name: "unknown DNS name", transportError: &net.DNSError{Name: "dash0.invalid", Err: "no such host", IsNotFound: true}},
		{name: "truncated success response", status: http.StatusOK, readError: io.ErrUnexpectedEOF, retry: true},
		{name: "unreadable 503 response", status: http.StatusServiceUnavailable, readError: io.ErrClosedPipe, retry: true},
		{name: "truncated 401 response", status: http.StatusUnauthorized, readError: io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			integration := &contexts.IntegrationContext{
				IntegrationID: uuid.NewString(),
				Configuration: map[string]any{"apiToken": "dummy-token", "baseURL": "https://dash0.invalid"},
				Metadata:      Metadata{NotificationChannelID: "existing-channel"},
			}
			var updated bool
			httpCtx := notificationChannelHTTPFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodPut {
					updated = true
					if tc.transportError != nil {
						return nil, tc.transportError
					}
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(iotest.ErrReader(tc.readError))}, nil
				}
				body := `{"status":"success","data":{"result":[]}}`
				if strings.HasPrefix(req.URL.Path, "/api/notification-channels/") {
					body = `{"spec":{"type":"webhook","config":{"url":"https://hooks.example.com/old"}}}`
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			err := (&Dash0{}).Sync(core.SyncContext{Configuration: integration.Configuration, Integration: integration, HTTP: httpCtx, WebhooksBaseURL: "https://hooks.example.com"})
			require.True(t, updated)
			if tc.retry {
				require.ErrorIs(t, err, core.ErrRetryIntegrationSync)
				return
			}
			require.Error(t, err)
			require.NotErrorIs(t, err, core.ErrRetryIntegrationSync)
		})
	}
}

func Test__Client__DeleteNotificationChannel(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
				},
			},
		}

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"apiToken": "token123",
				"baseURL":  "https://api.us-west-2.aws.dash0.com",
			},
		}

		client, err := NewClient(httpContext, integrationCtx)
		require.NoError(t, err)

		err = client.DeleteNotificationChannel("channel-uuid-123")
		require.NoError(t, err)
		assert.Equal(t, http.MethodDelete, httpContext.Requests[0].Method)
	})

	t.Run("404 -> success", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				},
			},
		}

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"apiToken": "token123",
				"baseURL":  "https://api.us-west-2.aws.dash0.com",
			},
		}

		client, err := NewClient(httpContext, integrationCtx)
		require.NoError(t, err)

		err = client.DeleteNotificationChannel("missing-channel")
		require.NoError(t, err)
	})
}

func Test__provisionNotificationChannel(t *testing.T) {
	integrationID := uuid.MustParse("8f5fbc57-2738-409a-a6f8-af65c2de733c")
	webhookURL := "https://hooks.example.com/api/v1/integrations/8f5fbc57-2738-409a-a6f8-af65c2de733c/webhook"
	channelName := notificationChannelName(integrationID)

	t.Run("creates channel when none exists", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[]`)),
				},
				{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"kind": "Dash0NotificationChannel",
						"metadata": {
							"name": "` + channelName + `",
							"labels": { "dash0.com/id": "new-channel-id" }
						},
						"spec": { "type": "webhook", "config": { "url": "` + webhookURL + `" } }
					}`)),
				},
			},
		}

		integrationCtx := &contexts.IntegrationContext{
			IntegrationID: integrationID.String(),
			Configuration: map[string]any{
				"apiToken": "token123",
				"baseURL":  "https://api.us-west-2.aws.dash0.com",
			},
		}

		client, err := NewClient(httpContext, integrationCtx)
		require.NoError(t, err)

		id, err := provisionNotificationChannel(client, integrationCtx, webhookURL, "dummy-secret")
		require.NoError(t, err)
		assert.Equal(t, "new-channel-id", id)
		require.Len(t, httpContext.Requests, 2)
		assert.Equal(t, http.MethodGet, httpContext.Requests[0].Method)
		assert.Equal(t, http.MethodPost, httpContext.Requests[1].Method)
	})

	t.Run("reuses channel id from metadata", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"spec":{"type":"webhook","config":{}}}`))},
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				},
			},
		}

		integrationCtx := &contexts.IntegrationContext{
			IntegrationID: integrationID.String(),
			Configuration: map[string]any{
				"apiToken": "token123",
				"baseURL":  "https://api.us-west-2.aws.dash0.com",
			},
			Metadata: Metadata{
				NotificationChannelID: "existing-channel-id",
			},
		}

		client, err := NewClient(httpContext, integrationCtx)
		require.NoError(t, err)

		id, err := provisionNotificationChannel(client, integrationCtx, webhookURL, "dummy-secret")
		require.NoError(t, err)
		assert.Equal(t, "existing-channel-id", id)
		require.Len(t, httpContext.Requests, 2)
		assert.Equal(t, http.MethodPut, httpContext.Requests[1].Method)
		var sent map[string]any
		require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&sent))
		assert.Equal(t, "dummy-secret", sent["spec"].(map[string]any)["config"].(map[string]any)["headers"].(map[string]any)["X-SuperPlane-Webhook-Secret"])
	})

	t.Run("discovers existing channel by name", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[{"metadata":{"name":"` + channelName + `","labels":{"dash0.com/id":"discovered-channel"}}}]`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"spec":{"type":"webhook","config":{}}}`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		integrationCtx := &contexts.IntegrationContext{IntegrationID: integrationID.String(), Configuration: map[string]any{"apiToken": "dummy-token", "baseURL": "https://dash0.invalid"}}
		client, err := NewClient(httpContext, integrationCtx)
		require.NoError(t, err)
		id, err := provisionNotificationChannel(client, integrationCtx, webhookURL, "dummy-secret")
		require.NoError(t, err)
		require.Equal(t, "discovered-channel", id)
		require.Len(t, httpContext.Requests, 3)
		require.Equal(t, http.MethodPut, httpContext.Requests[2].Method)
		require.Equal(t, "/api/notification-channels/discovered-channel", httpContext.Requests[2].URL.Path)
		var sent map[string]any
		require.NoError(t, json.NewDecoder(httpContext.Requests[2].Body).Decode(&sent))
		require.Equal(t, "dummy-secret", sent["spec"].(map[string]any)["config"].(map[string]any)["headers"].(map[string]any)["X-SuperPlane-Webhook-Secret"])
	})
}
