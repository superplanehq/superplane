package pulls

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	contexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func Test__OnPRReview__HandleWebhook(t *testing.T) {
	trigger := &OnPRReview{}
	eventType := "pull_request_review"
	reviewBody := `{
		"action":"submitted",
		"review":{"id":987,"body":"Please fix this @superplaneagent","user":{"login":"jules","type":"User"}},
		"pull_request":{"number":42,"title":"Add widget","html_url":"https://github.com/testhq/hello/pull/42"},
		"repository":{"full_name":"testhq/hello"}
	}`

	t.Run("no X-Hub-Signature-256 -> 403", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-GitHub-Event", eventType)
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{Headers: headers, Logger: logrus.NewEntry(logrus.New())})

		assert.Equal(t, http.StatusForbidden, code)
		assert.ErrorContains(t, err, "invalid signature")
	})

	t.Run("no X-GitHub-Event -> 400", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-Hub-Signature-256", "sha256=asdasd")

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Events:  &contexts.EventContext{},
			Webhook: &contexts.NodeWebhookContext{},
		})

		assert.Equal(t, http.StatusBadRequest, code)
		assert.ErrorContains(t, err, "missing X-GitHub-Event header")
	})

	t.Run("submitted review with mention in summary -> one event", func(t *testing.T) {
		body := []byte(reviewBody)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[{"id":1,"body":"@superplaneagent fix","user":{"login":"jules"}}]`, collaboratorPermissionResponse())

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
		require.Len(t, httpCtx.Requests, 2)
		assert.NotContains(t, events.Payloads[0].Data, "review_comment")
		assert.Contains(t, httpCtx.Requests[0].URL.Path, "/pulls/42/reviews/987/comments")
	})

	for _, tc := range []struct{ name, filter, body string }{
		{"inline mention with a filter", "@superplaneagent", "Contact dev@superplaneagent.example"},
		{"inline mention when any comment starts a run", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Appendf(nil, `{
			"action":"submitted",
			"review":{"id":987,"body":%q,"user":{"login":"jules","type":"User"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`, tc.body)
			headers := signedHeaders(body, "test-secret", eventType)
			events := &contexts.EventContext{}
			httpCtx := reviewCommentsHTTPContext(
				`[{"id":1,"body":"optional nit"},{"id":2,"body":"Please @superplaneagent rename this","html_url":"https://github.com/testhq/hello/pull/42#discussion_r2","user":{"login":"jules"}}]`,
				collaboratorPermissionResponse(),
			)

			code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
				"repository":    "hello",
				"contentFilter": tc.filter,
			}))

			assert.Equal(t, http.StatusOK, code)
			assert.NoError(t, err)
			require.Equal(t, 1, events.Count())
			data := events.Payloads[0].Data.(map[string]any)
			require.Equal(t, data["review_comments"].([]any)[1], data["review_comment"])
		})
	}

	t.Run("the reply trigger owns replies in managed reviews", func(t *testing.T) {
		body := []byte(strings.Replace(reviewBody, "Please fix this @superplaneagent", "", 1))
		headers := signedHeaders(body, "test-secret", eventType)
		for _, tc := range []struct {
			scope string
			want  int
		}{{"topLevel", 0}, {"", 1}} {
			events := &contexts.EventContext{}
			httpCtx := reviewCommentsHTTPContext(`[{"id":2,"in_reply_to_id":1,"body":"@superplaneagent please explain","user":{"login":"jules"}}]`, collaboratorPermissionResponse())
			code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
				"repository": "hello", "contentFilter": "@superplaneagent", "commentScope": tc.scope,
			}))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, code)
			require.Equal(t, tc.want, events.Count(), "scope %q", tc.scope)
		}
	})

	t.Run("five inline comments still emit one event", func(t *testing.T) {
		body := []byte(reviewBody)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[
			{"id":1,"body":"one"},
			{"id":2,"body":"two"},
			{"id":3,"body":"three"},
			{"id":4,"body":"four"},
			{"id":5,"body":"five"}
		]`, collaboratorPermissionResponse())

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository": "hello",
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
	})

	t.Run("paginated review comments are all fetched", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"","user":{"login":"jules","type":"User"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}

		page1 := mocks.GitHubResponse(http.StatusOK, `[{"id":1,"body":"page one"}]`)
		page1.Header.Set("Link", `<https://api.github.com/repos/testhq/hello/pulls/42/reviews/987/comments?page=2>; rel="next"`)
		page2 := mocks.GitHubResponse(http.StatusOK, `[{"id":2,"body":"@superplaneagent page two"}]`)
		httpCtx := &contexts.HTTPContext{Responses: []*http.Response{page1, page2, collaboratorPermissionResponse()}}

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
		require.Len(t, httpCtx.Requests, 3)
	})

	t.Run("a team mention does not target the organization login", func(t *testing.T) {
		assert.True(t, mentionMatches("@acme/reviewers", "Please @Acme/Reviewers check"))
		assert.False(t, mentionMatches("@acme", "Please @Acme/Reviewers check"))
	})

	t.Run("near mention does not match", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"Hey @superplaneagent-old","user":{"login":"jules","type":"User"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[{"id":1,"body":"no mention"}]`)

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("bot review is ignored", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"@superplaneagent please","user":{"login":"codecov","type":"Bot"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, &contexts.HTTPContext{}, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
			"ignoreBots":    true,
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("allowed bot review with no mention -> event is emitted", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"Consider renaming this variable.","user":{"login":"coderabbitai[bot]","type":"Bot"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[]`)

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
			"allowedBots":   []string{"coderabbitai"},
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
	})

	t.Run("bot not on allowlist with no mention -> ignored", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"Consider renaming this variable.","user":{"login":"codecov","type":"Bot"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[]`)

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
			"allowedBots":   []string{"coderabbitai"},
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("allowed bot review while ignoreBots is true -> still emitted", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"Consider renaming this variable.","user":{"login":"coderabbitai[bot]","type":"Bot"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[]`)

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
			"ignoreBots":    true,
			"allowedBots":   []string{"@CodeRabbitAI"},
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
	})

	t.Run("non-bot author matching allowlist name -> normal content filter behavior", func(t *testing.T) {
		body := []byte(`{
			"action":"submitted",
			"review":{"id":987,"body":"Consider renaming this variable.","user":{"login":"coderabbitai","type":"User"}},
			"pull_request":{"number":42,"title":"Add widget"},
			"repository":{"full_name":"testhq/hello"}
		}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := reviewCommentsHTTPContext(`[]`)

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository":    "hello",
			"contentFilter": "@superplaneagent",
			"allowedBots":   []string{"coderabbitai"},
		}))

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("disconnected hosted integration skips a signed review", func(t *testing.T) {
		body := []byte(reviewBody)
		events := &contexts.EventContext{}
		client := reviewCommentsHTTPContext("[]")
		ctx := reviewWebhookContext(body, signedHeaders(body, "test-secret", eventType), events, client, map[string]any{"repository": "hello"})
		ctx.Integration = &contexts.IntegrationContext{Metadata: common.Metadata{HostedApp: true}}
		code, _, err := trigger.HandleWebhook(ctx)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, code)
		assert.Empty(t, client.Requests)
		assert.Zero(t, events.Count())
	})

	t.Run("comment loading failure is retriable", func(t *testing.T) {
		body := []byte(reviewBody)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{mocks.GitHubResponse(http.StatusInternalServerError, `{"message":"boom"}`)},
		}

		code, _, err := trigger.HandleWebhook(reviewWebhookContext(body, headers, events, httpCtx, map[string]any{
			"repository": "hello",
		}))

		assert.Equal(t, http.StatusInternalServerError, code)
		assert.Error(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("dismissed review is ignored", func(t *testing.T) {
		body := []byte(`{"action":"dismissed","review":{"id":987,"body":"nope"},"pull_request":{"number":42}}`)
		headers := signedHeaders(body, "test-secret", eventType)
		events := &contexts.EventContext{}

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:          body,
			Headers:       headers,
			Logger:        logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{"repository": "hello"},
			Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:        events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("pull_request_review_comment event type -> ignored", func(t *testing.T) {
		body := []byte(`{"action":"created","comment":{"body":"@superplaneagent"}}`)
		headers := signedHeaders(body, "test-secret", "pull_request_review_comment")
		events := &contexts.EventContext{}

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:          body,
			Headers:       headers,
			Logger:        logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{"repository": "hello"},
			Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:        events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})
}

func Test__OnPRReview__Setup(t *testing.T) {
	trigger := OnPRReview{}

	t.Run("webhook is requested for pull_request_review", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusOK, `{
					"id": 123456,
					"name": "hello",
					"html_url": "https://github.com/testhq/hello"
				}`),
			},
		}

		require.NoError(t, trigger.Setup(core.TriggerContext{
			Integration:   integrationCtx,
			HTTP:          httpCtx,
			Metadata:      &contexts.MetadataContext{},
			Configuration: map[string]any{"repository": "hello"},
		}))

		require.Len(t, integrationCtx.WebhookRequests, 1)
		webhookRequest := integrationCtx.WebhookRequests[0].(common.WebhookConfiguration)
		assert.Equal(t, "hello", webhookRequest.Repository)
		assert.Equal(t, "pull_request_review", webhookRequest.EventType)
	})
}

func Test__ContentFilterMatchesMention(t *testing.T) {
	t.Run("exact mention matches", func(t *testing.T) {
		matched, err := contentFilterMatches("@superplaneagent", "please @superplaneagent fix this")
		require.NoError(t, err)
		assert.True(t, matched)
	})

	t.Run("near mention does not match", func(t *testing.T) {
		matched, err := contentFilterMatches("@superplaneagent", "please @superplaneagent-old fix this")
		require.NoError(t, err)
		assert.False(t, matched)
	})

	t.Run("mention match is case insensitive", func(t *testing.T) {
		matched, err := contentFilterMatches("@SuperPlaneAgent", "Ping @superplaneagent")
		require.NoError(t, err)
		assert.True(t, matched)
	})

	t.Run("regex filter still matches substrings", func(t *testing.T) {
		matched, err := contentFilterMatches("/deploy", "please /deploy now")
		require.NoError(t, err)
		assert.True(t, matched)
	})
}

func TestOnPRReviewAddressAllBots(t *testing.T) {
	trigger := &OnPRReview{}
	configuration := map[string]any{
		"repository":     "hello",
		"contentFilter":  "@superplaneagent",
		"ignoreBots":     true,
		"addressAllBots": true,
	}
	cases := []struct {
		name     string
		userType string
		login    string
		body     string
		want     int
	}{
		{name: "other bot without mention starts a run", userType: "Bot", login: "coderabbitai[bot]", body: "please fix the race", want: 1},
		{name: "superplane comment does not start a run", userType: "Bot", login: "superplaneagent[bot]", body: "@superplaneagent please", want: 0},
		{name: "human without mention does not start a run", userType: "User", login: "octocat", body: "please fix the race", want: 0},
		{name: "human mention starts a run", userType: "User", login: "octocat", body: "@superplaneagent please", want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(fmt.Sprintf(
				`{"action":"submitted","review":{"id":987,"body":%q,"user":{"login":%q,"type":%q}},"pull_request":{"number":42},"repository":{"full_name":"testhq/hello"}}`,
				tc.body, tc.login, tc.userType,
			))
			events := &contexts.EventContext{}
			code, _, err := trigger.HandleWebhook(reviewWebhookContext(
				body,
				signedHeaders(body, "test-secret", "pull_request_review"),
				events,
				reviewCommentsHTTPContext(`[]`, collaboratorPermissionResponse()),
				configuration,
			))
			assert.Equal(t, http.StatusOK, code)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, events.Count())
		})
	}
}

func reviewWebhookContext(
	body []byte,
	headers http.Header,
	events *contexts.EventContext,
	httpCtx *contexts.HTTPContext,
	configuration map[string]any,
) core.WebhookRequestContext {
	return core.WebhookRequestContext{
		Body:          body,
		Headers:       headers,
		Logger:        logrus.NewEntry(logrus.New()),
		Configuration: configuration,
		Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
		Events:        events,
		HTTP:          httpCtx,
		Integration:   mocks.IntegrationContextForNewSetupFlow(),
	}
}

func reviewCommentsHTTPContext(body string, following ...*http.Response) *contexts.HTTPContext {
	return &contexts.HTTPContext{
		Responses: append([]*http.Response{mocks.GitHubResponse(http.StatusOK, body)}, following...),
	}
}

func TestSuperPlaneReviewBatch(t *testing.T) {
	head := strings.Repeat("a", 40)
	batch := fmt.Sprintf("%x", sha256.Sum256([]byte("testhq/hello#42:"+head)))
	marker := "<!-- superplane-reviewer:v1 batch=" + batch + " head=" + head + " -->"
	finding := func(root, priority string) string {
		return "<!-- superplane-reviewer:v1 finding=" + root + " priority=" + priority + " head=" + head + " -->\n**SuperPlane Reviewer · " + priority + "**\nFix the regression."
	}
	login := "custom-app[bot]"
	comments := fmt.Sprintf(`[{"id":1,"body":%q,"user":{"login":%q,"type":"Bot"}},{"id":2,"body":%q,"user":{"login":%q,"type":"Bot"}}]`, finding("one", "P0"), login, finding("two", "P2"), login)
	for _, tc := range []struct {
		name, author, source, revision, body, comments string
		disabled                                       bool
		want                                           int
	}{
		{"all comments in one review", login, "testhq/hello", head, marker, comments, false, 1},
		{"unanchored finding", login, "testhq/hello", head, marker + "\n" + finding("three", "P1"), "[]", false, 1},
		{"disabled", login, "testhq/hello", head, marker, comments, true, 0},
		{"copied marker", "other-app[bot]", "testhq/hello", head, marker, comments, false, 0},
		{"stale", login, "testhq/hello", strings.Repeat("b", 40), marker, comments, false, 0},
		{"fork", login, "someone/hello", head, marker, comments, false, 0},
		{"no findings", login, "testhq/hello", head, marker, "[]", false, 0},
		{"minor finding", login, "testhq/hello", head, marker + "\n" + finding("three", "P3"), "[]", false, 0},
		{"verification", login, "testhq/hello", head, "<!-- superplane-reviewer:v1 verification=" + head + " -->", comments, false, 0},
		{"invalid batch", login, "testhq/hello", head, strings.Replace(marker, batch, strings.Repeat("0", 64), 1), comments, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"action":       "submitted",
				"review":       map[string]any{"id": 987, "body": tc.body, "state": "commented", "commit_id": head, "user": map[string]string{"login": tc.author, "type": "Bot"}},
				"pull_request": map[string]any{"number": 42, "state": "open", "draft": false, "head": map[string]any{"sha": tc.revision, "repo": map[string]string{"full_name": tc.source}}},
				"repository":   map[string]string{"full_name": "testhq/hello"},
			})
			require.NoError(t, err)
			ctx := reviewWebhookContext(body, signedHeaders(body, "test-secret", "pull_request_review"), nil, reviewCommentsHTTPContext(tc.comments), map[string]any{
				"repository": "testhq/hello", "contentFilter": "@custom-app", "ignoreBots": true, "addressAllBots": true, "fixSuperPlaneReviews": !tc.disabled,
			})
			ctx.Integration.(*contexts.IntegrationContext).CurrentProperties["appSlug"] = "custom-app"
			events := &contexts.EventContext{}
			ctx.Events = events
			status, _, err := (&OnPRReview{}).HandleWebhook(ctx)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, status)
			require.Equal(t, tc.want, events.Count())
			if tc.want != 0 {
				data := events.Payloads[0].Data.(map[string]any)
				assert.Equal(t, batch, data["superplane_review_batch"])
				if tc.comments != "[]" {
					assert.Len(t, data["review_comments"], 2)
				}
			}
		})
	}
}
