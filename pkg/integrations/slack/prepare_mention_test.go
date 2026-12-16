package slack

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestPrepareMentionForTask(t *testing.T) {
	const permalink = "https://example.slack.com/archives/C42/p1700000000000001"
	for _, test := range []struct {
		name, ts, threadTS, text, parent, title, description string
		bot, permalinkError                                  bool
	}{
		{name: "top level", ts: "1700000000.000001", text: "Please <@UBOT> investigate", title: "Please investigate", description: "Please  investigate"},
		{name: "reply", ts: "1700000000.000002", threadTS: "1700000000.000001", text: "<@UBOT> Look at <@UOTHER>", parent: "Build time is wrong", title: "Build time is wrong", description: "Original message\n\nBuild time is wrong\n\nMention\n\nLook at <@UOTHER>"},
		{name: "bare mention with unavailable parent", ts: "1700000000.000002", threadTS: "1700000000.000001", text: "<@UBOT>", title: "Slack request"},
		{name: "bot", ts: "1700000000.000001", text: "<@UBOT> bot message", bot: true},
		{name: "permalink is required", ts: "1700000000.000001", text: "<@UBOT> investigate", permalinkError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := map[string]any{"channel": "C42", "ts": test.ts, "thread_ts": test.threadTS, "text": test.text, "user": "UHUMAN"}
			if test.bot {
				event["bot_id"] = "BOTHER"
			}
			state := &contexts.ExecutionStateContext{}
			action := &PrepareMention{}
			err := action.Execute(core.ExecutionContext{
				Configuration: map[string]any{"channel": "C42", "mention": event},
				Integration: &contexts.IntegrationContext{
					Configuration: map[string]any{"botToken": "test-bot"},
					Metadata:      map[string]any{"user_id": "UBOT"},
				},
				ExecutionState: state,
				HTTP: actionHTTP(func(req *http.Request) (*http.Response, error) {
					require.False(t, test.bot)
					require.Equal(t, "C42", req.URL.Query().Get("channel"))
					switch req.URL.Path {
					case "/api/chat.getPermalink":
						require.Equal(t, "1700000000.000001", req.URL.Query().Get("message_ts"))
						if test.permalinkError {
							return jsonResponse(http.StatusOK, `{"ok":false,"error":"message_not_found"}`), nil
						}
						return jsonResponse(http.StatusOK, `{"ok":true,"channel":"C42","permalink":"`+permalink+`"}`), nil
					case "/api/conversations.history":
						require.NotEmpty(t, test.threadTS)
						require.Equal(t, test.threadTS, req.URL.Query().Get("latest"))
						require.Equal(t, "true", req.URL.Query().Get("inclusive"))
						require.Equal(t, "1", req.URL.Query().Get("limit"))
						if test.parent == "" {
							return jsonResponse(http.StatusOK, `{"ok":false,"error":"missing_scope"}`), nil
						}
						return jsonResponse(http.StatusOK, `{"ok":true,"messages":[{"ts":"`+test.threadTS+`","text":"`+test.parent+`"}]}`), nil
					default:
						t.Fatalf("unexpected Slack call %s", req.URL.Path)
						return nil, nil
					}
				}),
			})
			if test.permalinkError {
				require.ErrorContains(t, err, "Slack did not return a link to the thread")
				return
			}
			require.NoError(t, err)
			if test.bot {
				assert.Empty(t, state.Payloads)
				return
			}
			require.Len(t, state.Payloads, 1)
			assert.Equal(t, map[string]any{"title": test.title, "description": test.description, "threadUrl": permalink}, state.Payloads[0].(map[string]any)["data"])
		})
	}
}
