package googlechat

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

type failingHTTPContext struct {
	err error
}

func (f *failingHTTPContext) Do(req *http.Request) (*http.Response, error) {
	return nil, f.err
}

func Test__SendMessage__Setup(t *testing.T) {
	component := &SendMessage{}

	t.Run("invalid configuration -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: "invalid",
		})

		require.ErrorContains(t, err, "failed to decode configuration")
	})

	t.Run("missing text -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{},
		})

		require.ErrorContains(t, err, "text is required")
	})

	t.Run("valid configuration", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"text":      "Deploy finished",
				"threadKey": "deploy-42",
			},
		})

		require.NoError(t, err)
	})
}

func Test__SendMessage__Execute(t *testing.T) {
	component := &SendMessage{}

	t.Run("posts message to webhook", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"name":"spaces/AAAAspace/messages/BBBBmessage","text":"Deploy finished"}`)),
				},
			},
		}

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"webhookUrl": testWebhookURL},
		}

		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			Integration:    integrationCtx,
			ExecutionState: execState,
			HTTP:           httpContext,
			Configuration: map[string]any{
				"text": "Deploy finished",
			},
		})

		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 1)

		req := httpContext.Requests[0]
		assert.Equal(t, http.MethodPost, req.Method)
		assert.Equal(t, "chat.googleapis.com", req.URL.Host)
		assert.Equal(t, "/v1/spaces/AAAAspace/messages", req.URL.Path)
		assert.Equal(t, "secret-key", req.URL.Query().Get("key"))
		assert.Equal(t, "secret-token", req.URL.Query().Get("token"))
		assert.Empty(t, req.URL.Query().Get("messageReplyOption"))
		assert.Equal(t, "application/json", req.Header.Get("Content-Type"))

		var body map[string]any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		assert.Equal(t, map[string]any{"text": "Deploy finished"}, body)

		assert.Equal(t, core.DefaultOutputChannel.Name, execState.Channel)
		assert.Equal(t, "googlechat.message.sent", execState.Type)
		require.Len(t, execState.Payloads, 1)

		payload := execState.Payloads[0].(map[string]any)
		data := payload["data"].(map[string]any)
		assert.Equal(t, "spaces/AAAAspace/messages/BBBBmessage", data["name"])
		assert.Equal(t, "Deploy finished", data["text"])
		assert.Equal(t, "", data["thread"])
	})

	t.Run("posts threaded message with thread key", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"name":"spaces/AAAAspace/messages/BBBBmessage","text":"Deploy finished","thread":{"name":"spaces/AAAAspace/threads/CCCCthread"}}`)),
				},
			},
		}

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"webhookUrl": testWebhookURL},
		}

		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			Integration:    integrationCtx,
			ExecutionState: execState,
			HTTP:           httpContext,
			Configuration: map[string]any{
				"text":      "Deploy finished",
				"threadKey": "deploy-42",
			},
		})

		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 1)

		req := httpContext.Requests[0]
		assert.Equal(t, "REPLY_MESSAGE_FALLBACK_TO_NEW_THREAD", req.URL.Query().Get("messageReplyOption"))

		var body map[string]any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		assert.Equal(t, "Deploy finished", body["text"])
		thread, ok := body["thread"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "deploy-42", thread["threadKey"])

		require.Len(t, execState.Payloads, 1)
		payload := execState.Payloads[0].(map[string]any)
		data := payload["data"].(map[string]any)
		assert.Equal(t, "spaces/AAAAspace/threads/CCCCthread", data["thread"])
	})

	t.Run("missing text -> error", func(t *testing.T) {
		err := component.Execute(core.ExecutionContext{
			Integration:    &contexts.IntegrationContext{Configuration: map[string]any{"webhookUrl": testWebhookURL}},
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			HTTP:           &contexts.HTTPContext{},
			Configuration:  map[string]any{},
		})

		require.ErrorContains(t, err, "text is required")
	})

	t.Run("missing webhook url -> error", func(t *testing.T) {
		err := component.Execute(core.ExecutionContext{
			Integration:    &contexts.IntegrationContext{Configuration: map[string]any{}},
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			HTTP:           &contexts.HTTPContext{},
			Configuration:  map[string]any{"text": "Deploy finished"},
		})

		require.ErrorContains(t, err, "webhookUrl is required")
	})

	t.Run("invalid webhook url -> error", func(t *testing.T) {
		err := component.Execute(core.ExecutionContext{
			Integration:    &contexts.IntegrationContext{Configuration: map[string]any{"webhookUrl": "https://example.com/hook"}},
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			HTTP:           &contexts.HTTPContext{},
			Configuration:  map[string]any{"text": "Deploy finished"},
		})

		require.ErrorContains(t, err, "webhookUrl must be a Google Chat webhook URL")
	})

	t.Run("non-2xx response -> error without leaking webhook secrets", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusForbidden,
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"The caller does not have permission"}}`)),
				},
			},
		}

		err := component.Execute(core.ExecutionContext{
			Integration:    &contexts.IntegrationContext{Configuration: map[string]any{"webhookUrl": testWebhookURL}},
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			HTTP:           httpContext,
			Configuration:  map[string]any{"text": "Deploy finished"},
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "status 403")
		assert.Contains(t, err.Error(), "The caller does not have permission")
		assert.NotContains(t, err.Error(), "secret-key")
		assert.NotContains(t, err.Error(), "secret-token")
	})

	t.Run("transport error -> redacts webhook url", func(t *testing.T) {
		transportErr := &url.Error{
			Op:  "Post",
			URL: testWebhookURL,
			Err: errors.New("dial tcp: connection refused"),
		}

		err := component.Execute(core.ExecutionContext{
			Integration:    &contexts.IntegrationContext{Configuration: map[string]any{"webhookUrl": testWebhookURL}},
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			HTTP:           &failingHTTPContext{err: transportErr},
			Configuration:  map[string]any{"text": "Deploy finished"},
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "connection refused")
		assert.NotContains(t, err.Error(), "secret-key")
		assert.NotContains(t, err.Error(), "secret-token")
	})
}
