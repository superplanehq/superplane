package bitbucket

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/core"
	contexts "github.com/superplanehq/superplane/test/support/contexts"
)

const (
	commentAuthorID = "{e401aafa-d676-4ee0-a3f1-8b94c681feaa}"
	commentRepoID   = "{b7f10c3a-2a1e-4c36-af54-7e818f3b6e1d}"
)

func commentResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func commentRepoGrant(fullName, permission string) *http.Response {
	return commentResponse(http.StatusOK, fmt.Sprintf(`{"values":[{"permission":%q,"user":{"uuid":%q},"repository":{"uuid":%q,"full_name":%q}}]}`,
		permission, commentAuthorID, commentRepoID, fullName))
}

func TestForgeCommentFetchesContentBeforeMentionFilter(t *testing.T) {
	bitbucketapp.SetSystemTokenSource(func(string) (string, time.Time, error) { return "token", time.Now().Add(time.Hour), nil })
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	for _, test := range []struct {
		name                 string
		status               int
		response             string
		wantCode, wantEvents int
	}{
		{"mention", http.StatusOK, `{"id":7,"content":{"raw":"@superplaneagent fix conflicts"},"user":{"nickname":"ada","uuid":"` + commentAuthorID + `"},"inline":{"path":"README.md","to":3}}`, http.StatusOK, 1},
		{"no mention", http.StatusOK, `{"id":7,"content":{"raw":"looks good"}}`, http.StatusOK, 0},
		{"allowed bot", http.StatusOK, `{"id":7,"content":{"raw":"Fix this race"},"user":{"type":"app_user","display_name":"open-code-review[bot]"}}`, http.StatusOK, 1},
		{"own comment", http.StatusOK, `{"id":7,"content":{"raw":"@superplaneagent fix this"},"user":{"type":"app_user","display_name":"SuperPlane"}}`, http.StatusOK, 0},
		{"other bot", http.StatusOK, `{"id":7,"content":{"raw":"@superplaneagent fix this"},"user":{"type":"app_user","display_name":"other[bot]"}}`, http.StatusOK, 0},
		{"fetch failure", http.StatusServiceUnavailable, `{}`, http.StatusInternalServerError, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := ForgePullRequestPayload("avi:bitbucket:created:pullrequest-comment", time.Now().Format(time.RFC3339), commentRepoID, "acme/widgets", map[string]any{"id": 2}, nil)
			payload["comment"] = map[string]any{"id": 7}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			headers := http.Header{}
			headers.Set("X-Event-Key", ForgeEventKey("avi:bitbucket:created:pullrequest-comment"))
			headers.Set("X-Hub-Signature", "sha256="+signBitbucketPayload("secret", body))
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{commentResponse(test.status, test.response)}}
			wantRequests := 1
			if test.name == "mention" {
				httpContext.Responses = append(httpContext.Responses, commentRepoGrant("acme/widgets", "write"))
				wantRequests++
			}
			events := &contexts.EventContext{}
			code, _, err := (&OnPullRequestComment{}).HandleWebhook(core.WebhookRequestContext{
				Body: body, Headers: headers, Webhook: &contexts.NodeWebhookContext{Secret: "secret"}, HTTP: httpContext,
				Integration:   &contexts.IntegrationContext{Metadata: map[string]any{"authType": AuthTypeForgeApp, "forgeInstallationId": "installation"}},
				Configuration: map[string]any{"repository": "acme/widgets", "contentFilter": "@superplaneagent", "allowedBots": []string{"open-code-review"}, "ignoreBots": true}, Events: events,
			})
			assert.Equal(t, test.wantCode, code)
			assert.Equal(t, test.wantEvents, events.Count())
			if test.wantCode == http.StatusInternalServerError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, httpContext.Requests, wantRequests)
			assert.Equal(t, "/2.0/repositories/acme/widgets/pullrequests/2/comments/7", httpContext.Requests[0].URL.Path)
			if test.name == "mention" {
				comment := events.Payloads[0].Data.(map[string]any)["comment"].(map[string]any)
				assert.Equal(t, "@superplaneagent fix conflicts", comment["body"])
				assert.Equal(t, "ada", comment["nickname"])
				assert.Equal(t, "README.md", comment["path"])
			}
		})
	}
}

func TestOnPullRequestCommentAddressAllBots(t *testing.T) {
	cases := []struct {
		name string
		user map[string]any
		body string
		want int
	}{
		{name: "other bot without mention starts a run", user: map[string]any{"type": "app_user", "display_name": "open-code-review[bot]"}, body: "please fix the race", want: 1},
		{name: "superplane comment does not start a run", user: map[string]any{"type": "app_user", "display_name": "SuperPlane", "nickname": "SuperPlane"}, body: "@superplaneagent please", want: 0},
		{name: "human without mention does not start a run", user: map[string]any{"type": "user", "nickname": "ada"}, body: "please fix the race", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{
				"comment": map[string]any{
					"id":      7,
					"content": map[string]any{"raw": tc.body},
					"user":    tc.user,
				},
				"pullrequest": map[string]any{"id": 2},
				"repository":  map[string]any{"full_name": "acme/widgets"},
			}
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			headers := http.Header{}
			headers.Set("X-Event-Key", pullRequestCommentCreated)
			headers.Set("X-Hub-Signature", "sha256="+signBitbucketPayload("secret", body))
			events := &contexts.EventContext{}
			code, _, err := (&OnPullRequestComment{}).HandleWebhook(core.WebhookRequestContext{
				Body:    body,
				Headers: headers,
				Webhook: &contexts.NodeWebhookContext{Secret: "secret"},
				Configuration: map[string]any{
					"repository":     "acme/widgets",
					"contentFilter":  "@superplaneagent",
					"ignoreBots":     true,
					"addressAllBots": true,
				},
				Events: events,
			})
			assert.Equal(t, http.StatusOK, code)
			require.NoError(t, err)
			assert.Equal(t, tc.want, events.Count())
		})
	}
}

func pullRequestCommentFixture(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile("example_data_on_pull_request_comment.json")
	require.NoError(t, err)
	return body
}

func Test__OnPullRequestComment__Setup(t *testing.T) {
	trigger := OnPullRequestComment{}
	metadata := Metadata{
		AuthType: AuthTypeWorkspaceAccessToken,
		Workspace: &WorkspaceMetadata{
			Slug: "acme",
		},
	}

	t.Run("repository is required", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"token": "token"},
			Metadata:      metadata,
		}

		err := trigger.Setup(core.TriggerContext{
			HTTP:          &contexts.HTTPContext{},
			Integration:   integrationCtx,
			Metadata:      &contexts.MetadataContext{},
			Configuration: map[string]any{"repository": ""},
		})

		require.ErrorContains(t, err, "repository is required")
	})

	t.Run("webhook requests comment events", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(
						`{"values":[{"uuid":"{repo-uuid}","name":"widgets","full_name":"acme/widgets","slug":"widgets"}]}`,
					)),
				},
			},
		}
		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{"token": "token"},
			Metadata:      metadata,
		}

		require.NoError(t, trigger.Setup(core.TriggerContext{
			HTTP:        httpCtx,
			Integration: integrationCtx,
			Metadata:    &contexts.MetadataContext{},
			Configuration: map[string]any{
				"repository": "acme/widgets",
			},
		}))

		require.Len(t, integrationCtx.WebhookRequests, 1)
		webhookRequest, ok := integrationCtx.WebhookRequests[0].(WebhookConfiguration)
		require.True(t, ok)
		assert.ElementsMatch(t, []string{"pullrequest:comment_created"}, webhookRequest.EventTypes)
		assert.Equal(t, "widgets", webhookRequest.RepositorySlug)
	})

	t.Run("a workspace trigger listens on every workspace repository", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{Responses: []*http.Response{{
			StatusCode: http.StatusOK,
			Body: io.NopCloser(strings.NewReader(
				`{"values":[{"uuid":"{repo-uuid}","name":"widgets","full_name":"acme/widgets","slug":"widgets"}]}`,
			)),
		}}}
		integrationCtx := &contexts.IntegrationContext{Configuration: map[string]any{"token": "token"}, Metadata: metadata}

		require.NoError(t, trigger.Setup(core.TriggerContext{
			HTTP:          httpCtx,
			Integration:   integrationCtx,
			Metadata:      &contexts.MetadataContext{},
			Factory:       &recordingBitbucketFactory{repositories: []string{"acme/widgets", "acme/web"}},
			Configuration: map[string]any{"repository": "{{ workspace().repositories }}"},
		}))

		require.Len(t, integrationCtx.WebhookRequests, 1)
		webhookRequest, ok := integrationCtx.WebhookRequests[0].(WebhookConfiguration)
		require.True(t, ok)
		assert.Equal(t, []string{"pullrequest:comment_created"}, webhookRequest.EventTypes)
		assert.Equal(t, []string{"acme/widgets", "acme/web"}, webhookRequest.Repositories)
	})
}

func TestForgeCommentInWorkspaceFetchesFromTheEventRepository(t *testing.T) {
	bitbucketapp.SetSystemTokenSource(func(string) (string, time.Time, error) { return "token", time.Now().Add(time.Hour), nil })
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	payload := ForgePullRequestPayload("avi:bitbucket:created:pullrequest-comment", time.Now().Format(time.RFC3339), commentRepoID, "acme/web", map[string]any{"id": 2}, map[string]any{"uuid": "{157dd66b-8971-4bdf-96aa-09dc03d53280}"})
	payload["comment"] = map[string]any{"id": 7}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	headers := http.Header{}
	headers.Set("X-Event-Key", ForgeEventKey("avi:bitbucket:created:pullrequest-comment"))
	headers.Set("X-Hub-Signature", "sha256="+signBitbucketPayload("secret", body))
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		commentResponse(http.StatusOK, `{"id":7,"content":{"raw":"@superplaneagent fix it"},"user":{"nickname":"ada","uuid":"`+commentAuthorID+`"}}`),
		commentRepoGrant("acme/web", "write"),
	}}
	events := &contexts.EventContext{}

	code, _, err := (&OnPullRequestComment{}).HandleWebhook(core.WebhookRequestContext{
		Body: body, Headers: headers, Webhook: &contexts.NodeWebhookContext{Secret: "secret"}, HTTP: httpContext,
		Metadata: &contexts.MetadataContext{Metadata: NodeMetadata{Repository: &RepositoryMetadata{
			UUID: "{widgets}", FullName: "acme/widgets", Slug: "widgets", Name: "widgets",
		}}},
		Integration:   &contexts.IntegrationContext{Metadata: map[string]any{"authType": AuthTypeForgeApp, "forgeInstallationId": "installation"}},
		Configuration: map[string]any{"repository": "{{ workspace().repositories }}", "contentFilter": "@superplaneagent"},
		Events:        events,
	})

	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, 1, events.Count())
	require.Len(t, httpContext.Requests, 2)
	assert.Equal(t, "/2.0/repositories/acme/web/pullrequests/2/comments/7", httpContext.Requests[0].URL.Path)
	assert.Equal(t, "/2.0/workspaces/acme/permissions/repositories/web", httpContext.Requests[1].URL.Path)
	assert.Equal(t, `user.uuid="`+commentAuthorID+`"`, httpContext.Requests[1].URL.Query().Get("q"))
	assert.Equal(t, "Bearer token", httpContext.Requests[1].Header.Get("Authorization"))
}

func Test__OnPullRequestComment__HandleWebhook(t *testing.T) {
	trigger := &OnPullRequestComment{}

	configuration := map[string]any{
		"repository": "acme/widgets",
	}

	signed := func(t *testing.T, eventKey string, body []byte) (http.Header, *contexts.EventContext) {
		t.Helper()
		headers := http.Header{}
		headers.Set("X-Event-Key", eventKey)
		headers.Set("X-Hub-Signature", "sha256="+signBitbucketPayload("test-secret", body))
		return headers, &contexts.EventContext{}
	}

	t.Run("no X-Event-Key -> 400", func(t *testing.T) {
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{Headers: http.Header{}})
		assert.Equal(t, http.StatusBadRequest, code)
		assert.ErrorContains(t, err, "missing X-Event-Key header")
	})

	t.Run("comment updates do not start runs", func(t *testing.T) {
		body := pullRequestCommentFixture(t)
		headers, eventContext := signed(t, "pullrequest:comment_updated", body)

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:          body,
			Headers:       headers,
			Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
			Configuration: configuration,
			Events:        eventContext,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Zero(t, eventContext.Count())
	})

	t.Run("invalid signature -> 403", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-Event-Key", "pullrequest:comment_created")
		headers.Set("X-Hub-Signature", "sha256=invalid")

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    pullRequestCommentFixture(t),
			Headers: headers,
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
		})

		assert.Equal(t, http.StatusForbidden, code)
		assert.ErrorContains(t, err, "invalid signature")
	})

	t.Run("repository mismatch -> event is not emitted", func(t *testing.T) {
		body := pullRequestCommentFixture(t)
		headers, eventContext := signed(t, "pullrequest:comment_created", body)

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Metadata: &contexts.MetadataContext{Metadata: NodeMetadata{Repository: &RepositoryMetadata{
				UUID:     "{other-uuid}",
				FullName: "acme/other",
				Slug:     "other",
				Name:     "other",
			}}},
			Configuration: configuration,
			Events:        eventContext,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Zero(t, eventContext.Count())
	})

	emptyPermissions := func() *http.Response { return commentResponse(http.StatusOK, `{"values":[]}`) }
	workspaceRole := func(role string) *http.Response {
		return commentResponse(http.StatusOK, fmt.Sprintf(`{"values":[{"permission":%q,"user":{"uuid":%q},"workspace":{"slug":"acme"}}]}`, role, commentAuthorID))
	}
	for _, tc := range []struct {
		name, authType       string
		responses            []*http.Response
		wantCode, wantEvents int
	}{
		{"writer", AuthTypeAPIToken, []*http.Response{commentRepoGrant("acme/widgets", "write")}, http.StatusOK, 1},
		{"repository admin", AuthTypeWorkspaceAccessToken, []*http.Response{commentRepoGrant("acme/widgets", "admin")}, http.StatusOK, 1},
		{"workspace owner", AuthTypeAPIToken, []*http.Response{emptyPermissions(), workspaceRole("owner")}, http.StatusOK, 1},
		{"workspace admin", AuthTypeAPIToken, []*http.Response{emptyPermissions(), workspaceRole("admin")}, http.StatusOK, 1},
		{"reader", AuthTypeAPIToken, []*http.Response{commentRepoGrant("acme/widgets", "read"), workspaceRole("member")}, http.StatusOK, 0},
		{"no access", AuthTypeAPIToken, []*http.Response{emptyPermissions(), emptyPermissions()}, http.StatusOK, 0},
		{"repository lookup refused", AuthTypeRepositoryAccessToken, []*http.Response{commentResponse(http.StatusForbidden, `private response`)}, http.StatusInternalServerError, 0},
		{"workspace lookup unavailable", AuthTypeAPIToken, []*http.Response{emptyPermissions(), commentResponse(http.StatusNotFound, `private response`)}, http.StatusInternalServerError, 0},
		{"missing permission values", AuthTypeAPIToken, []*http.Response{commentResponse(http.StatusOK, `{}`)}, http.StatusInternalServerError, 0},
		{"incomplete permission result", AuthTypeAPIToken, []*http.Response{commentResponse(http.StatusOK, `{"values":[],"next":"https://api.bitbucket.org/2.0/another-page"}`)}, http.StatusInternalServerError, 0},
		{"grant for a different author", AuthTypeAPIToken, []*http.Response{commentResponse(http.StatusOK, `{"values":[{"permission":"write","user":{"uuid":"{157dd66b-8971-4bdf-96aa-09dc03d53280}"},"repository":{"uuid":"`+commentRepoID+`"}}]}`)}, http.StatusInternalServerError, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := pullRequestCommentFixture(t)
			headers, events := signed(t, pullRequestCommentCreated, body)
			httpContext := &contexts.HTTPContext{Responses: tc.responses}
			code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
				Body: body, Headers: headers, Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
				Configuration: map[string]any{"repository": "acme/widgets", "contentFilter": "@ada"},
				Integration:   commentTokenIntegration(tc.authType), HTTP: httpContext, Events: events,
			})
			assert.Equal(t, tc.wantCode, code)
			assert.Equal(t, tc.wantEvents, events.Count())
			if tc.wantCode == http.StatusOK {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.NotContains(t, err.Error(), "private response")
			}
			require.Len(t, httpContext.Requests, len(tc.responses))
			for _, request := range httpContext.Requests {
				assert.Equal(t, `user.uuid="`+commentAuthorID+`"`, request.URL.Query().Get("q"))
				if tc.authType == AuthTypeAPIToken {
					email, token, ok := request.BasicAuth()
					assert.True(t, ok)
					assert.Equal(t, "test@example.com", email)
					assert.Equal(t, "token", token)
				} else {
					assert.Equal(t, "Bearer token", request.Header.Get("Authorization"))
				}
			}
			assert.Equal(t, "/2.0/workspaces/acme/permissions/repositories/widgets", httpContext.Requests[0].URL.Path)
			if len(httpContext.Requests) == 2 {
				assert.Equal(t, "/2.0/workspaces/acme/permissions", httpContext.Requests[1].URL.Path)
			}
		})
	}

	t.Run("missing comment author UUID does not use the delivery actor", func(t *testing.T) {
		body := []byte(strings.Replace(string(pullRequestCommentFixture(t)), commentAuthorID, "", 1))
		headers, events := signed(t, pullRequestCommentCreated, body)
		httpContext := &contexts.HTTPContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body: body, Headers: headers, Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Configuration: map[string]any{"repository": "acme/widgets", "contentFilter": "@ada"},
			Integration:   commentTokenIntegration(AuthTypeAPIToken), HTTP: httpContext, Events: events,
		})
		require.Error(t, err)
		assert.Equal(t, http.StatusInternalServerError, code)
		assert.Zero(t, events.Count())
		assert.Empty(t, httpContext.Requests)
	})

	for _, tc := range []struct {
		name, mention string
		factoryOnly   bool
	}{
		{"no matching mention", "@grace", false},
		{"pull request not in the factory", "@ada", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := pullRequestCommentFixture(t)
			headers, events := signed(t, pullRequestCommentCreated, body)
			httpContext := &contexts.HTTPContext{}
			code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
				Body: body, Headers: headers, Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
				Configuration: map[string]any{"repository": "acme/widgets", "contentFilter": tc.mention, "onlyFactoryPullRequests": tc.factoryOnly},
				Integration:   commentTokenIntegration(AuthTypeAPIToken), HTTP: httpContext, Events: events,
				Factory: &recordingBitbucketFactory{err: core.ErrPullRequestNotFound},
			})
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, code)
			assert.Zero(t, events.Count())
			assert.Empty(t, httpContext.Requests)
		})
	}

	t.Run("created comment emits inline context", func(t *testing.T) {
		body := pullRequestCommentFixture(t)
		headers, eventContext := signed(t, "pullrequest:comment_created", body)

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:          body,
			Headers:       headers,
			Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
			Configuration: configuration,
			Events:        eventContext,
			Integration:   commentTokenIntegration(AuthTypeAPIToken),
			HTTP:          &contexts.HTTPContext{Responses: []*http.Response{commentRepoGrant("acme/widgets", "write")}},
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		require.Equal(t, 1, eventContext.Count())
		assert.Equal(t, "bitbucket.pullRequestComment", eventContext.Payloads[0].Type)
		event, ok := eventContext.Payloads[0].Data.(map[string]any)
		require.True(t, ok)
		comment, ok := event["comment"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "@ada please check the retry backoff on line 42", comment["body"])
		assert.Equal(t, "grace", comment["nickname"])
		inline, ok := comment["inline"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "pkg/workers/retry.go", inline["path"])
		pullRequest, ok := event["pullrequest"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, float64(42), pullRequest["id"])
	})
}

func commentTokenIntegration(authType string) *contexts.IntegrationContext {
	return &contexts.IntegrationContext{
		Configuration: map[string]any{"email": "test@example.com", "token": "token"},
		Metadata:      Metadata{AuthType: authType},
	}
}

func Test__MatchBitbucketContentFilter(t *testing.T) {
	event := map[string]any{"comment": map[string]any{
		"body":     "looks good, /solve it @Ada",
		"nickname": "grace",
	}}

	assert.True(t, matchBitbucketContentFilter("", event))
	assert.True(t, matchBitbucketContentFilter("@ada", event))
	assert.True(t, matchBitbucketContentFilter("@Ada", event))
	assert.False(t, matchBitbucketContentFilter("@grace", event))
	assert.False(t, matchBitbucketContentFilter("@ad", event))
	assert.False(t, matchBitbucketContentFilter("@adalovelace", event))
	assert.True(t, matchBitbucketContentFilter("/solve", event))
	assert.False(t, matchBitbucketContentFilter("/deploy", event))
}
