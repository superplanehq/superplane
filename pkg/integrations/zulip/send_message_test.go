package zulip

import (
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

func Test__SendMessage__Setup(t *testing.T) {
	component := &SendMessage{}

	t.Run("invalid configuration -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata:      &contexts.MetadataContext{},
			Configuration: "invalid",
		})

		require.ErrorContains(t, err, "failed to decode configuration")
	})

	t.Run("stream message missing stream -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"messageType": "stream",
				"topic":       "general",
				"text":        "Hello",
			},
		})

		require.ErrorContains(t, err, "stream is required")
	})

	t.Run("stream message missing topic -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"messageType": "stream",
				"stream":      "general",
				"text":        "Hello",
			},
		})

		require.ErrorContains(t, err, "topic is required")
	})

	t.Run("direct message missing recipients -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"messageType": "direct",
				"text":        "Hello",
			},
		})

		require.ErrorContains(t, err, "recipients are required")
	})

	t.Run("missing text -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"messageType": "stream",
				"stream":      "general",
				"topic":       "general",
			},
		})

		require.ErrorContains(t, err, "text is required")
	})

	t.Run("stream message -> stores metadata", func(t *testing.T) {
		metadata := &contexts.MetadataContext{}

		err := component.Setup(core.SetupContext{
			Metadata: metadata,
			Configuration: map[string]any{
				"messageType": "stream",
				"stream":      "general",
				"topic":       "general",
				"text":        "Hello",
			},
		})

		require.NoError(t, err)
		stored, ok := metadata.Metadata.(SendMessageMetadata)
		require.True(t, ok)
		assert.Equal(t, "stream", stored.MessageType)
		assert.Equal(t, "general", stored.Stream)
		assert.Equal(t, "general", stored.Topic)
	})
}

func Test__SendMessage__Execute(t *testing.T) {
	component := &SendMessage{}

	newIntegration := func() *contexts.IntegrationContext {
		return &contexts.IntegrationContext{
			Configuration: map[string]any{
				"serverUrl": "https://acme.zulipchat.com",
				"botEmail":  "bot@example.com",
				"apiKey":    "key",
			},
		}
	}

	t.Run("stream message -> sends form payload and emits", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":113,"result":"success","msg":""}`)),
				},
			},
		}
		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: execState,
			Configuration: map[string]any{
				"messageType": "stream",
				"stream":      "general",
				"topic":       "alerts",
				"text":        "Hello from SuperPlane",
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)

		request := httpCtx.Requests[0]
		assert.Equal(t, http.MethodPost, request.Method)
		assert.Equal(t, "https://acme.zulipchat.com/api/v1/messages", request.URL.String())
		assert.Equal(t, "application/x-www-form-urlencoded", request.Header.Get("Content-Type"))

		body, err := io.ReadAll(request.Body)
		require.NoError(t, err)

		form, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		assert.Equal(t, "stream", form.Get("type"))
		assert.Equal(t, "general", form.Get("to"))
		assert.Equal(t, "alerts", form.Get("topic"))
		assert.Equal(t, "Hello from SuperPlane", form.Get("content"))

		assert.Equal(t, core.DefaultOutputChannel.Name, execState.Channel)
		assert.Equal(t, SendMessagePayloadType, execState.Type)
		require.Len(t, execState.Payloads, 1)

		emitted := execState.Payloads[0].(map[string]any)
		data := emitted["data"].(map[string]any)
		assert.Equal(t, int64(113), data["messageId"])
		assert.Equal(t, "stream", data["messageType"])
		assert.Equal(t, "general", data["stream"])
		assert.Equal(t, "alerts", data["topic"])
	})

	t.Run("direct message with emails -> sends recipient list and emits", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":114,"result":"success","msg":""}`)),
				},
			},
		}
		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: execState,
			Configuration: map[string]any{
				"messageType": "direct",
				"recipients":  []string{"iago@zulip.com"},
				"text":        "Hello",
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)

		body, err := io.ReadAll(httpCtx.Requests[0].Body)
		require.NoError(t, err)

		form, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		assert.Equal(t, "private", form.Get("type"))
		assert.Equal(t, `["iago@zulip.com"]`, form.Get("to"))
		assert.Empty(t, form.Get("topic"))

		emitted := execState.Payloads[0].(map[string]any)
		data := emitted["data"].(map[string]any)
		assert.Equal(t, int64(114), data["messageId"])
		assert.Equal(t, "direct", data["messageType"])
	})

	t.Run("direct message with user IDs -> sends integer list", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":115,"result":"success","msg":""}`)),
				},
			},
		}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			Configuration: map[string]any{
				"messageType": "direct",
				"recipients":  []string{"7", "42"},
				"text":        "Hello",
			},
		})

		require.NoError(t, err)

		body, err := io.ReadAll(httpCtx.Requests[0].Body)
		require.NoError(t, err)

		form, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		assert.Equal(t, "[7,42]", form.Get("to"))
	})

	t.Run("mixed recipients -> error", func(t *testing.T) {
		err := component.Execute(core.ExecutionContext{
			HTTP: &contexts.HTTPContext{},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"serverUrl": "https://acme.zulipchat.com",
					"botEmail":  "bot@example.com",
					"apiKey":    "key",
				},
			},
			ExecutionState: &contexts.ExecutionStateContext{},
			Configuration: map[string]any{
				"messageType": "direct",
				"recipients":  []string{"7", "iago@zulip.com"},
				"text":        "Hello",
			},
		})

		require.ErrorContains(t, err, "but not both")
	})

	t.Run("API error -> returns actionable error", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader(`{"result":"error","code":"STREAM_DOES_NOT_EXIST","msg":"Channel 'nope' does not exist"}`)),
				},
			},
		}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: &contexts.ExecutionStateContext{},
			Configuration: map[string]any{
				"messageType": "stream",
				"stream":      "nope",
				"topic":       "alerts",
				"text":        "Hello",
			},
		})

		require.ErrorContains(t, err, "Channel 'nope' does not exist")
	})
}
