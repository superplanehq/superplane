package slack

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support/contexts"
)

type actionHTTP func(*http.Request) (*http.Response, error)

func (f actionHTTP) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestSlackCatalogCallsValidateProviderResults(t *testing.T) {
	reg, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	calls, err := reg.CallableActions()
	require.NoError(t, err)
	schemas := map[string]map[string]any{}
	for _, call := range calls {
		schemas[call.Name] = call.OutputSchema
	}
	const posted = `{"ok":true,"channel":"C42","ts":"1700.000001","message":{"text":"Ready"}}`
	for _, tc := range []struct {
		method, endpoint, verb, input, response, expected string
		query, body                                       string
	}{
		{"sendTextMessage", "chat.postMessage", "POST", `{"channel":"C42","text":"Ready"}`, posted, `{"channel":"C42","ts":"1700.000001","message":{"text":"Ready"}}`, "", `{"channel":"C42","text":"Ready"}`},
		{"sendThreadReply", "chat.postMessage", "POST", `{"channel":"C42","text":"Reply","threadTs":"1700.000000"}`, posted, `{"channel":"C42","ts":"1700.000001","message":{"text":"Ready"}}`, "", `{"channel":"C42","text":"Reply","thread_ts":"1700.000000"}`},
		{"updateMessage", "chat.update", "POST", `{"channel":"C42","ts":"1700.000001","blocks":[],"linkNames":false}`, `{"ok":true,"channel":"C42","ts":"1700.000001","text":"Ready"}`, `{"channel":"C42","ts":"1700.000001","text":"Ready"}`, "", `{"channel":"C42","ts":"1700.000001","blocks":[],"link_names":false}`},
		{"deleteMessage", "chat.delete", "POST", `{"channel":"C42","ts":"1700.000001"}`, `{"ok":true}`, `{"channel":"C42","ts":"1700.000001"}`, "", `{"channel":"C42","ts":"1700.000001"}`},
		{"listConversations", "conversations.list", "GET", `{"limit":2,"cursor":"first=","excludeArchived":false}`, `{"ok":true,"channels":[{"id":"C42"}],"response_metadata":{"next_cursor":"second="}}`, `{"channels":[{"id":"C42"}],"nextCursor":"second=","hasMore":true}`, "cursor=first%3D&exclude_archived=false&limit=2", ""},
		{"getConversation", "conversations.info", "GET", `{"channel":"C42"}`, `{"ok":true,"channel":{"id":"C42","name":"alerts"}}`, `{"id":"C42","name":"alerts"}`, "channel=C42", ""},
		{"getConversationHistory", "conversations.history", "GET", `{"channel":"C42","oldest":"0","limit":1}`, `{"ok":true,"messages":[],"response_metadata":{"next_cursor":""}}`, `{"messages":[],"nextCursor":"","hasMore":false}`, "channel=C42&limit=1&oldest=0", ""},
		{"getThreadReplies", "conversations.replies", "GET", `{"channel":"C42","ts":"1700.000001","cursor":"first"}`, `{"ok":true,"messages":[{"ts":"1700.000002"}],"response_metadata":{"next_cursor":"second"}}`, `{"messages":[{"ts":"1700.000002"}],"nextCursor":"second","hasMore":true}`, "channel=C42&cursor=first&ts=1700.000001", ""},
		{"getMessagePermalink", "chat.getPermalink", "GET", `{"channel":"C42","ts":"1700.000001"}`, `{"ok":true,"channel":"C42","permalink":"https://example.slack.com/archives/C42/p1700000000000001?thread_ts=1700.000000&cid=C42"}`, `{"channel":"C42","permalink":"https://example.slack.com/archives/C42/p1700000000000001?thread_ts=1700.000000&cid=C42"}`, "channel=C42&message_ts=1700.000001", ""},
		{"getUser", "users.info", "GET", `{"user":"U42"}`, `{"ok":true,"user":{"id":"U42"}}`, `{"id":"U42"}`, "user=U42", ""},
		{"lookupUserByEmail", "users.lookupByEmail", "GET", `{"email":"a+b@example.com"}`, `{"ok":true,"user":{"id":"U42"}}`, `{"id":"U42"}`, "email=a%2Bb%40example.com", ""},
		{"addReaction", "reactions.add", "POST", `{"channel":"C42","ts":"1700.000001","name":"thumbsup"}`, `{"ok":true}`, `{"channel":"C42","ts":"1700.000001"}`, "", `{"channel":"C42","timestamp":"1700.000001","name":"thumbsup"}`},
		{"removeReaction", "reactions.remove", "POST", `{"channel":"C42","ts":"1700.000001","name":"thumbsup"}`, `{"ok":true}`, `{"channel":"C42","ts":"1700.000001"}`, "", `{"channel":"C42","timestamp":"1700.000001","name":"thumbsup"}`},
		{"getReactions", "reactions.get", "GET", `{"channel":"C42","ts":"1700.000001"}`, `{"ok":true,"message":{"reactions":[{"name":"thumbsup","count":2}]}}`, `{"reactions":[{"name":"thumbsup","count":2}]}`, "channel=C42&timestamp=1700.000001", ""},
		{"getFile", "files.info", "GET", `{"file":"F42"}`, `{"ok":true,"file":{"id":"F42","size":128}}`, `{"id":"F42","size":128}`, "file=F42", ""},
	} {
		t.Run(tc.method, func(t *testing.T) {
			requests := 0
			httpContext := actionHTTP(func(req *http.Request) (*http.Response, error) {
				requests++
				require.Equal(t, tc.verb, req.Method)
				require.Equal(t, "https://slack.com/api/"+tc.endpoint, req.URL.Scheme+"://"+req.URL.Host+req.URL.Path)
				require.Equal(t, tc.query, req.URL.RawQuery)
				require.Equal(t, "Bearer test-bot", req.Header.Get("Authorization"))
				if tc.body != "" {
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.JSONEq(t, tc.body, string(body))
				}
				return jsonResponse(http.StatusOK, tc.response), nil
			})
			result, err := invokeSlackAction(t, reg, httpContext, tc.method, tc.input)
			require.NoError(t, err)
			require.Equal(t, 1, requests)
			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			require.JSONEq(t, tc.expected, string(encoded))
			schemaJSON, err := json.Marshal(schemas["slack."+tc.method])
			require.NoError(t, err)
			var schema, output any
			require.NoError(t, json.Unmarshal(schemaJSON, &schema))
			require.NoError(t, json.Unmarshal(encoded, &output))
			compiler := jsonschema.NewCompiler()
			require.NoError(t, compiler.AddResource("urn:result", schema))
			require.NoError(t, compiler.MustCompile("urn:result").Validate(output))
		})
	}
}

func TestSlackActionRejectsInvalidInputAndSanitizesProviderErrors(t *testing.T) {
	reg, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	for _, row := range []struct{ method, input string }{
		{"listConversations", `{"limit":1.5}`},
		{"updateMessage", `{"channel":"C42","ts":"1700.000001"}`},
		{"deleteMessage", `{"channel":"C42","ts":1700.000001}`},
		{"getMessagePermalink", `{"channel":"C42"}`},
		{"uploadFile", `{"filename":"report.txt","contentBase64":"aGk=","length":3}`},
	} {
		_, err := invokeSlackAction(t, reg, actionHTTP(func(*http.Request) (*http.Response, error) {
			t.Fatal("invalid input made a provider request")
			return nil, nil
		}), row.method, row.input)
		require.Error(t, err, row.method)
	}
	for _, response := range []*http.Response{
		jsonResponse(http.StatusOK, `{"ok":false,"error":"ratelimited","private":"secret"}`),
		jsonResponse(http.StatusTooManyRequests, `secret`),
	} {
		calls := 0
		_, err := invokeSlackAction(t, reg, actionHTTP(func(*http.Request) (*http.Response, error) {
			calls++
			return response, nil
		}), "deleteMessage", `{"channel":"C42","ts":"1700.000001"}`)
		var rejected *APIError
		require.ErrorAs(t, err, &rejected)
		require.Equal(t, http.StatusTooManyRequests, rejected.StatusCode)
		require.NotContains(t, err.Error(), "secret")
		require.Equal(t, 1, calls)
	}
}

func TestSlackMessagePermalinkProviderErrors(t *testing.T) {
	reg, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	for _, test := range []struct {
		name, response string
		status         int
	}{
		{"missing message", `{"ok":false,"error":"message_not_found"}`, http.StatusNotFound},
		{"missing permalink", `{"ok":true,"channel":"C42"}`, 0},
		{"invalid permalink", `{"ok":true,"channel":"C42","permalink":"/archives/C42"}`, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := invokeSlackAction(t, reg, actionHTTP(func(*http.Request) (*http.Response, error) {
				return jsonResponse(http.StatusOK, test.response), nil
			}), "getMessagePermalink", `{"channel":"C42","ts":"1700.000001"}`)
			require.Nil(t, result)
			if test.status == 0 {
				require.Error(t, err)
				return
			}
			var rejected *APIError
			require.ErrorAs(t, err, &rejected)
			require.Equal(t, test.status, rejected.StatusCode)
		})
	}
}

func TestSlackTextUpdateKeepsExistingBlocks(t *testing.T) {
	reg, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	const blocks = `[{"type":"section","text":{"type":"mrkdwn","text":"keep"}}]`
	var methods []string
	_, err = invokeSlackAction(t, reg, actionHTTP(func(req *http.Request) (*http.Response, error) {
		methods = append(methods, req.URL.Path)
		if req.Method == http.MethodGet {
			require.Equal(t, "C42", req.URL.Query().Get("channel"))
			require.Equal(t, "1700.000001", req.URL.Query().Get("timestamp"))
			return jsonResponse(http.StatusOK, `{"ok":true,"message":{"blocks":`+blocks+`}}`), nil
		}
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"channel":"C42","ts":"1700.000001","text":"New fallback","blocks":`+blocks+`}`, string(body))
		return jsonResponse(http.StatusOK, `{"ok":true,"channel":"C42","ts":"1700.000001","text":"New fallback"}`), nil
	}), "updateMessage", `{"channel":"C42","ts":"1700.000001","text":"New fallback"}`)
	require.NoError(t, err)
	require.Equal(t, []string{"/api/reactions.get", "/api/chat.update"}, methods)
}

func invokeSlackAction(t *testing.T, reg *registry.Registry, httpContext core.HTTPContext, method, raw string) (any, error) {
	t.Helper()
	name := "slack." + method
	callable, err := reg.GetCallableAction(name)
	require.NoError(t, err)
	var input map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &input))
	ctx, err := (core.ActionCallContext{Context: t.Context(), Configuration: input, HTTP: httpContext,
		Integration: &contexts.IntegrationContext{Configuration: map[string]any{"botToken": "test-bot"}},
	}).Prepare(callable, callable.CallDefinition())
	if err != nil {
		return nil, err
	}
	return callable.Call(ctx)
}
