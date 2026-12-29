package whatsapp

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

	t.Run("missing recipient -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata:      &contexts.MetadataContext{},
			Configuration: map[string]any{"to": "", "messageType": "text", "text": "Hello"},
		})

		require.ErrorContains(t, err, "to is required")
	})

	t.Run("missing text -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata:      &contexts.MetadataContext{},
			Configuration: map[string]any{"to": "15551234567", "messageType": "text", "text": ""},
		})

		require.ErrorContains(t, err, "text is required")
	})

	t.Run("missing template name -> error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Metadata:      &contexts.MetadataContext{},
			Configuration: map[string]any{"to": "15551234567", "messageType": "template"},
		})

		require.ErrorContains(t, err, "templateName is required")
	})

	t.Run("text message -> stores metadata", func(t *testing.T) {
		metadata := &contexts.MetadataContext{}

		err := component.Setup(core.SetupContext{
			Metadata:      metadata,
			Configuration: map[string]any{"to": "15551234567", "text": "Hello"},
		})

		require.NoError(t, err)
		stored, ok := metadata.Metadata.(SendMessageMetadata)
		require.True(t, ok)
		assert.Equal(t, "15551234567", stored.To)
		assert.Equal(t, "text", stored.MessageType)
	})
}

func Test__SendMessage__Execute(t *testing.T) {
	component := &SendMessage{}

	newIntegration := func() *contexts.IntegrationContext {
		return &contexts.IntegrationContext{
			Configuration: map[string]any{
				"phoneNumberId": "123456789012345",
				"accessToken":   "test-token",
			},
		}
	}

	t.Run("missing recipient -> error", func(t *testing.T) {
		err := component.Execute(core.ExecutionContext{
			Integration:    newIntegration(),
			ExecutionState: &contexts.ExecutionStateContext{},
			Configuration:  map[string]any{"to": ""},
		})

		require.ErrorContains(t, err, "to is required")
	})

	t.Run("text message -> sends text payload and emits", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"messaging_product":"whatsapp","contacts":[{"input":"15551234567","wa_id":"15551234567"}],"messages":[{"id":"wamid.123"}]}`)),
				},
			},
		}
		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: execState,
			Configuration: map[string]any{
				"to":          "15551234567",
				"messageType": "text",
				"text":        "Hello from SuperPlane",
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)

		request := httpCtx.Requests[0]
		assert.Equal(t, http.MethodPost, request.Method)
		assert.Equal(t, "https://graph.facebook.com/v22.0/123456789012345/messages", request.URL.String())
		assert.Equal(t, "Bearer test-token", request.Header.Get("Authorization"))

		body, err := io.ReadAll(request.Body)
		require.NoError(t, err)

		var payload SendMessageRequest
		require.NoError(t, json.Unmarshal(body, &payload))
		assert.Equal(t, "whatsapp", payload.MessagingProduct)
		assert.Equal(t, "15551234567", payload.To)
		assert.Equal(t, "text", payload.Type)
		require.NotNil(t, payload.Text)
		assert.Equal(t, "Hello from SuperPlane", payload.Text.Body)
		assert.Nil(t, payload.Template)

		assert.Equal(t, core.DefaultOutputChannel.Name, execState.Channel)
		assert.Equal(t, SendMessagePayloadType, execState.Type)
		require.Len(t, execState.Payloads, 1)

		emitted := execState.Payloads[0].(map[string]any)
		data := emitted["data"].(map[string]any)
		assert.Equal(t, "wamid.123", data["messageId"])
		assert.Equal(t, "15551234567", data["to"])
		assert.Equal(t, "text", data["type"])
		assert.Equal(t, "Hello from SuperPlane", data["text"])
	})

	t.Run("template message -> sends template with body parameters", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"messaging_product":"whatsapp","messages":[{"id":"wamid.456"}]}`)),
				},
			},
		}
		execState := &contexts.ExecutionStateContext{KVs: map[string]string{}}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: execState,
			Configuration: map[string]any{
				"to":                 "15551234567",
				"messageType":        "template",
				"templateName":       "order_update",
				"languageCode":       "en_US",
				"templateParameters": []string{"ORD-123", "Shipped"},
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)

		body, err := io.ReadAll(httpCtx.Requests[0].Body)
		require.NoError(t, err)

		var request SendMessageRequest
		require.NoError(t, json.Unmarshal(body, &request))
		assert.Equal(t, "template", request.Type)
		assert.Nil(t, request.Text)
		require.NotNil(t, request.Template)
		assert.Equal(t, "order_update", request.Template.Name)
		assert.Equal(t, "en_US", request.Template.Language.Code)
		require.Len(t, request.Template.Components, 1)
		assert.Equal(t, "body", request.Template.Components[0].Type)
		require.Len(t, request.Template.Components[0].Parameters, 2)
		assert.Equal(t, "ORD-123", request.Template.Components[0].Parameters[0].Text)

		emitted := execState.Payloads[0].(map[string]any)
		data := emitted["data"].(map[string]any)
		assert.Equal(t, "wamid.456", data["messageId"])
		assert.Equal(t, "order_update", data["templateName"])
	})

	t.Run("API error -> returns actionable error", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"(#131030) Recipient phone number not in allowed list","type":"OAuthException","code":131030}}`)),
				},
			},
		}

		err := component.Execute(core.ExecutionContext{
			HTTP:           httpCtx,
			Integration:    newIntegration(),
			ExecutionState: &contexts.ExecutionStateContext{},
			Configuration: map[string]any{
				"to":          "15551234567",
				"messageType": "text",
				"text":        "Hello",
			},
		})

		require.ErrorContains(t, err, "Recipient phone number not in allowed list")
	})
}
