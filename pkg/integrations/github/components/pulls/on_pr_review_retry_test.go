package pulls_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"gorm.io/datatypes"
)

func TestRateLimitedReviewDelivery(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	trigger := &pulls.OnPRReview{}
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "review", Name: "Review", Type: models.NodeTypeTrigger,
		Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: trigger.Name()}}),
	}}, nil)
	reset := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	const permissionPath = "/repos/testhq/hello/collaborators/user/permission"
	limited := func(path string) *http.Response {
		response := mocks.GitHubResponse(http.StatusForbidden, `{"message":"API rate limit exceeded"}`)
		response.Request = &http.Request{Method: http.MethodGet, URL: &url.URL{Path: path}}
		response.Header.Set("X-RateLimit-Remaining", "0")
		response.Header.Set("X-RateLimit-Reset", fmt.Sprint(reset.Unix()))
		return response
	}
	inlineMention := func() *http.Response {
		return mocks.GitHubResponse(http.StatusOK, `[{"body":"Please @agent fix this"}]`)
	}
	client := &contexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
		"/repos/testhq/hello/pulls/42/reviews/987/comments": {limited("/repos/testhq/hello/pulls/42/reviews/987/comments")},
		"/repos/testhq/hello/pulls/42/reviews/988/comments": {inlineMention()},
		permissionPath: {limited(permissionPath)},
	}}
	events := &contexts.EventContext{}
	ctx := core.WebhookRequestContext{
		WorkflowID: canvas.ID.String(), NodeID: "review", Context: t.Context(),
		Configuration: map[string]any{"repository": "hello", "contentFilter": "@agent"},
		Headers:       http.Header{}, Webhook: &contexts.NodeWebhookContext{Secret: "secret"},
		Logger: logrus.NewEntry(logrus.New()), Integration: mocks.IntegrationContextForNewSetupFlow(),
		HTTP: client, Events: events,
	}
	ctx.Headers.Set("X-GitHub-Event", "pull_request_review")
	for _, id := range []int{987, 987, 988} {
		ctx.Body = []byte(fmt.Sprintf(`{"action":"submitted","review":{"id":%d,"body":"Check","user":{"login":"user","type":"User"}},"pull_request":{"number":42},"repository":{"full_name":"testhq/hello"}}`, id))
		mac := hmac.New(sha256.New, []byte("secret"))
		mac.Write(ctx.Body)
		ctx.Headers.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		code, _, err := trigger.HandleWebhook(ctx)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, code)
	}
	require.Zero(t, events.Count())
	require.Len(t, client.Requests, 3)
	var pending []models.CanvasNodeRequest
	require.NoError(t, database.DB(t.Context()).Where("workflow_id = ? AND state = ?", canvas.ID, models.NodeExecutionRequestStatePending).Find(&pending).Error)
	require.Len(t, pending, 2)
	for _, request := range pending {
		require.True(t, request.RunAt.After(reset))
	}
	action := pending[0].Spec.Data().InvokeAction
	require.NotNil(t, action)
	hook := core.TriggerHookContext{
		Name: action.ActionName, Parameters: action.Parameters, Integration: ctx.Integration,
		HTTP:          &contexts.HTTPContext{Responses: []*http.Response{inlineMention(), limited(permissionPath)}},
		Configuration: ctx.Configuration, Events: events, Logger: ctx.Logger, Webhook: ctx.Webhook,
	}
	_, err := trigger.HandleHook(hook)
	var delay *core.RetryTriggerHook
	require.ErrorAs(t, err, &delay)
	require.True(t, delay.RunAt.After(reset))
	require.Zero(t, events.Count())

	for _, tc := range []struct {
		permission string
		want       int
	}{
		{`{"permission":"read","role_name":"read"}`, 0},
		{`{"permission":"write","role_name":"write"}`, 1},
	} {
		httpCtx := &contexts.HTTPContext{Responses: []*http.Response{
			inlineMention(),
			mocks.GitHubResponse(http.StatusOK, tc.permission),
		}}
		hook.HTTP = httpCtx
		_, err = trigger.HandleHook(hook)
		require.NoError(t, err)
		require.Equal(t, tc.want, events.Count())
		require.Len(t, httpCtx.Requests, 2)
		require.Equal(t, permissionPath, httpCtx.Requests[1].URL.Path)
	}
}
