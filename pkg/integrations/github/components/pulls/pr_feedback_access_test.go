package pulls

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func TestPRFeedbackAuthorAccess(t *testing.T) {
	for _, delivery := range []struct {
		name, event, body string
		trigger           core.Trigger
	}{
		{"conversation comment", "issue_comment", `{"action":"created","issue":{"pull_request":{}},"comment":{"body":"@reviewer please","user":{"login":"jules","type":"User"}},"repository":{"full_name":"testhq/hello"}}`, &OnPRComment{}},
		{"review reply", "pull_request_review_comment", `{"action":"created","comment":{"body":"@reviewer please","in_reply_to_id":99,"user":{"login":"jules","type":"User"}},"pull_request":{"number":42,"head":{"repo":{"full_name":"jules/hello"}},"base":{"repo":{"full_name":"testhq/hello"}}},"repository":{"full_name":"testhq/hello"}}`, &OnPRReviewComment{}},
		{"review submission on comment trigger", "pull_request_review", `{"action":"submitted","review":{"id":987,"body":"@reviewer please","user":{"login":"jules","type":"User"}},"pull_request":{"number":42},"repository":{"full_name":"testhq/hello"}}`, &OnPRReviewComment{}},
		{"review submission", "pull_request_review", `{"action":"submitted","review":{"id":987,"body":"@reviewer please","user":{"login":"jules","type":"User"}},"pull_request":{"number":42},"repository":{"full_name":"testhq/hello"}}`, &OnPRReview{}},
	} {
		t.Run(delivery.name, func(t *testing.T) {
			for _, access := range []struct {
				name, permission string
				status, want     int
			}{
				{"no repository access", `{"permission":"none","role_name":"none"}`, http.StatusOK, 0},
				{"repository collaborator", `{"permission":"write","role_name":"write"}`, http.StatusOK, 1},
				{"permission lookup failure", `{"message":"Resource not accessible"}`, http.StatusForbidden, 0},
			} {
				t.Run(access.name, func(t *testing.T) {
					body := []byte(delivery.body)
					events := &contexts.EventContext{}
					const permissionPath = "/repos/testhq/hello/collaborators/jules/permission"
					response := mocks.GitHubResponse(access.status, access.permission)
					response.Request = &http.Request{Method: http.MethodGet, URL: &url.URL{Path: permissionPath}}
					httpCtx := &contexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
						permissionPath: {response},
						"/repos/testhq/hello/pulls/42/reviews/987/comments": {mocks.GitHubResponse(http.StatusOK, `[]`)},
					}}
					status, _, err := delivery.trigger.HandleWebhook(reviewWebhookContext(body, signedHeaders(body, "test-secret", delivery.event), events, httpCtx, map[string]any{
						"repository": "{{ workspace().repositories }}", "contentFilter": "@reviewer", "commentScope": "replies",
					}))
					require.Equal(t, access.want, events.Count())
					if access.status == http.StatusOK {
						require.NoError(t, err)
						require.Equal(t, http.StatusOK, status)
						return
					}
					require.ErrorContains(t, err, "Resource not accessible")
					require.Equal(t, http.StatusInternalServerError, status)
				})
			}
		})
	}
}

func TestPRCommentRepositoryPermission(t *testing.T) {
	for _, access := range []struct {
		name, permission string
		want             int
	}{
		{"public read", `{"permission":"read","role_name":"read"}`, 0},
		{"triage with legacy read permission", `{"permission":"read","role_name":"triage"}`, 1},
		{"empty permission", `{}`, 0},
		{"unknown permission", `{"permission":"unknown"}`, 0},
	} {
		t.Run(access.name, func(t *testing.T) {
			body := []byte(`{"action":"edited","issue":{"pull_request":{}},"comment":{"body":"@reviewer please","user":{"login":"jules","type":"User"}},"sender":{"login":"maintainer","type":"User"}}`)
			events := &contexts.EventContext{}
			const permissionPath = "/repos/testhq/hello/collaborators/jules/permission"
			httpCtx := &contexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
				permissionPath: {mocks.GitHubResponse(http.StatusOK, access.permission)},
			}}
			status, _, err := (&OnPRComment{}).HandleWebhook(reviewWebhookContext(body, signedHeaders(body, "test-secret", "issue_comment"), events, httpCtx, map[string]any{
				"repository": "testhq/hello", "contentFilter": "@reviewer",
			}))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, status)
			require.Equal(t, access.want, events.Count())
			require.Len(t, httpCtx.Requests, 1)
			require.Equal(t, permissionPath, httpCtx.Requests[0].URL.Path)
		})
	}
}

func TestPRCommentRequiresAuthorAndRepository(t *testing.T) {
	for _, tc := range []struct{ name, body, repository string }{
		{"missing author", `{"action":"edited","issue":{"pull_request":{}},"comment":{"body":"Please review"},"sender":{"login":"reviewbot[bot]","type":"Bot"}}`, "testhq/hello"},
		{"missing event repository for workspace trigger", `{"action":"created","issue":{"pull_request":{}},"comment":{"body":"Please review","user":{"login":"reviewbot[bot]","type":"Bot"}}}`, "{{ workspace().repositories }}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			events := &contexts.EventContext{}
			status, _, err := (&OnPRComment{}).HandleWebhook(reviewWebhookContext(body, signedHeaders(body, "test-secret", "issue_comment"), events, &contexts.HTTPContext{}, map[string]any{
				"repository": tc.repository, "addressAllBots": true,
			}))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, status)
			require.Zero(t, events.Count())
		})
	}
}

func collaboratorPermissionResponse() *http.Response {
	return mocks.GitHubResponse(http.StatusOK, `{"permission":"write","role_name":"write"}`)
}

func collaboratorHTTPContext() *contexts.HTTPContext {
	return &contexts.HTTPContext{Responses: []*http.Response{collaboratorPermissionResponse()}}
}
