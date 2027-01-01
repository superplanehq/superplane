package telegram

import (
	"encoding/json"
	"io"
	"net/http"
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

	t.Run("missing chat id -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"text": "Hello",
			},
		})

		require.ErrorContains(t, err, "chatId is required")
	})

	t.Run("missing text -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"chatId": "-1001234567890",
			},
		})

		require.ErrorContains(t, err, "text is required")
	})

	t.Run("text over 4096 characters -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"chatId": "-1001234567890",
				"text":   strings.Repeat("a", MaxMessageTextLength+1),
			},
		})

		require.ErrorContains(t, err, "text must be at most 4096 characters")
	})

	t.Run("invalid parse mode -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata: &contexts.MetadataContext{},
			Configuration: map[string]any{
				"chatId":    "-1001234567890",
				"text":      "Hello",
				"parseMode": "Markdown",
			},
		})

		require.ErrorContains(t, err, `invalid parseMode "Markdown"`)
	})

	t.Run("valid configuration -> stores metadata", func(t *testing.T) {
		metadata := &contexts.MetadataContext{}

		err := component.Setup(core.SetupContext{
			Metadata: metadata,
			Configuration: map[string]any{
				"chatId":    "-1001234567890",
				"text":      "Hello",
				"parseMode": "MarkdownV2",
			},
		})

		require.NoError(t, err)

		stored, ok := metadata.Metadata.(SendMessageMetadata)
		require.True(t, ok)
		assert.Equal(t, "-1001234567890", stored.ChatID)
		assert.Equal(t, "Hello", stored.Text)
		assert.Equal(t, ParseModeMarkdownV2, stored.ParseMode)
	})

	t.Run("empty parse mode defaults to none", func(t *testing.T) {
		metadata := &contexts.MetadataContext{}

		err := component.Setup(core.SetupContext{
			Metadata: metadata,
			Configuration: map[string]any{
				"chatId": "123",
				"text":   "Hello",
			},
		})

		require.NoError(t, err)

		stored, ok := metadata.Metadata.(SendMessageMetadata)
		require.True(t, ok)
		assert.Equal(t, ParseModeNone, stored.ParseMode)
	})
}

func Test__SendMessage__Execute(t *testing.T) {
	component := &SendMessage{}

	newIntegration := func() *contexts.IntegrationContext {
		return &contexts.IntegrationContext{
			Configuration: map[string]any{"botToken": "123456:AAExampleToken"},
		}
	}

	t.Run("plain text -> sends message and emits", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":6789,"chat":{"id":-1001234567890,"type":"channel"},"text":"Deployment finished","date":1767240000}}`)),
				},
			},
		}
		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: execState,
			Configuration: map[string]any{
				"chatId": "-1001234567890",
				"text":   "Deployment finished",
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)

		request := httpCtx.Requests[0]
		assert.Equal(t, http.MethodPost, request.Method)
		assert.Equal(t, "https://api.telegram.org/bot123456:AAExampleToken/sendMessage", request.URL.String())

		body, err := io.ReadAll(request.Body)
		require.NoError(t, err)

		payload := map[string]any{}
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.Equal(t, "-1001234567890", payload["chat_id"])
		assert.Equal(t, "Deployment finished", payload["text"])
		assert.NotContains(t, payload, "parse_mode")
		assert.NotContains(t, payload, "link_preview_options")

		assert.Equal(t, core.DefaultOutputChannel.Name, execState.Channel)
		assert.Equal(t, SendMessagePayloadType, execState.Type)
		require.Len(t, execState.Payloads, 1)

		emitted := execState.Payloads[0].(map[string]any)
		data := emitted["data"].(map[string]any)
		assert.Equal(t, int64(6789), data["messageId"])
		assert.Equal(t, int64(-1001234567890), data["chatId"])
		assert.Equal(t, "channel", data["chatType"])
		assert.Equal(t, "Deployment finished", data["text"])
		assert.Equal(t, int64(1767240000), data["timestamp"])
	})

	t.Run("markdown with disabled link preview -> sends formatting options", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":6790,"chat":{"id":555000111,"type":"private"},"text":"*Hello*","date":1767240060}}`)),
				},
			},
		}
		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: execState,
			Configuration: map[string]any{
				"chatId":             "555000111",
				"text":               "*Hello*",
				"parseMode":          "MarkdownV2",
				"disableLinkPreview": true,
			},
		})

		require.NoError(t, err)

		body, err := io.ReadAll(httpCtx.Requests[0].Body)
		require.NoError(t, err)

		payload := map[string]any{}
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.Equal(t, "MarkdownV2", payload["parse_mode"])
		assert.Equal(t, map[string]any{"is_disabled": true}, payload["link_preview_options"])

		emitted := execState.Payloads[0].(map[string]any)
		data := emitted["data"].(map[string]any)
		assert.Equal(t, int64(6790), data["messageId"])
		assert.Equal(t, "private", data["chatType"])
	})

	t.Run("API error -> surfaced", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)),
				},
			},
		}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: &contexts.ExecutionStateContext{KVs: map[string]string{}},
			Configuration: map[string]any{
				"chatId": "-100999",
				"text":   "Hello",
			},
		})

		require.ErrorContains(t, err, "failed to send message")
		require.ErrorContains(t, err, "chat not found")
	})
}
