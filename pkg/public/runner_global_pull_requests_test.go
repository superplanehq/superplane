package public

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

const githubToolsTestSource = `apiVersion: v2
kind: Automation
name: Review API
triggers: [{uses: manual}]
steps: [{name: Inspect, bash: git status}]
`

func publishRunnerGitHubTools(t *testing.T, canvasID, factoryID, orgID uuid.UUID, grants string) *models.AutomationSource {
	t.Helper()
	db := database.DB(t.Context())
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, canvasID)
	require.NoError(t, err)
	require.NotNil(t, canvas.LiveVersionID)
	source := &models.AutomationSource{
		ID: uuid.New(), OrganizationID: orgID, FactoryID: factoryID, Name: canvas.Name, Revision: 1,
		ArtifactID: canvasID.String(), ArtifactRevision: canvas.LiveVersionID.String(),
		Source: githubToolsTestSource + "github_pull_request_tools: " + grants + "\n",
	}
	require.NoError(t, source.Save(db))
	return source
}

func TestRunnerGitHubPullRequestProviderOperations(t *testing.T) {
	const path = "/repos/acme/api"
	const current = `{"state":"open","head":{"sha":"head-sha"},"user":{"login":"author","id":1},"requested_reviewers":[{"id":2,"login":"pending"}]}`
	const collaborators = `[
		{"id":1,"login":"author","type":"User","permissions":{"push":true}},
		{"id":2,"login":"pending","type":"User","permissions":{"push":true}},
		{"id":3,"login":"approved","type":"User","permissions":{"push":true}},
		{"id":4,"login":"missing","type":"User","permissions":{"push":true}},
		{"id":5,"login":"ignore[bot]","type":"Bot","permissions":{"push":true}}
	]`
	newTarget := func(responses map[string][]*http.Response) (*factoryactions.AutomationPullRequest, *testcontexts.HTTPContext) {
		t.Helper()
		httpCtx := &testcontexts.HTTPContext{ResponsesByPath: responses}
		client, err := common.NewClient(mocks.IntegrationContextForNewSetupFlow(), httpCtx)
		require.NoError(t, err)
		return &factoryactions.AutomationPullRequest{Client: client, PullRequest: &models.FactoryPullRequest{Repository: "acme/api", Number: 7}}, httpCtx
	}
	t.Run("lists eligible candidates and only requests missing reviews", func(t *testing.T) {
		target, transport := newTarget(map[string][]*http.Response{
			path + "/pulls/7":                           {mocks.GitHubResponse(200, current), mocks.GitHubResponse(200, current), mocks.GitHubResponse(200, current)},
			path + "/collaborators":                     {mocks.GitHubResponse(200, collaborators), mocks.GitHubResponse(200, collaborators)},
			path + "/collaborators/pending/permission":  {mocks.GitHubResponse(200, `{"permission":"write"}`)},
			path + "/collaborators/approved/permission": {mocks.GitHubResponse(200, `{"permission":"maintain"}`)},
			path + "/collaborators/missing/permission":  {mocks.GitHubResponse(200, `{"permission":"admin"}`)},
			path + "/pulls/7/reviews":                   {mocks.GitHubResponse(200, `[{"id":1,"state":"APPROVED","commit_id":"head-sha","user":{"id":3,"login":"approved"}}]`)},
			path + "/pulls/7/requested_reviewers":       {mocks.GitHubResponse(201, current)},
		})
		reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "pending"}, {ID: 3, Login: "approved"}, {ID: 4, Login: "missing"}}
		candidates, err := listRunnerReviewCandidates(t.Context(), nil, target, runnerLinkedPullRequest{})
		require.NoError(t, err)
		assert.Equal(t, reviewers, candidates.(map[string]any)["candidates"])
		result, err := ensureRunnerReviewers(t.Context(), nil, target, runnerReviewersRequest{Reviewers: reviewers, ExpectedHeadSHA: "head-sha"})
		require.NoError(t, err)
		assert.Equal(t, reviewers[:2], result.(map[string]any)["already_covered"])
		var writes int
		for _, request := range transport.Requests {
			if request.Method == http.MethodPost {
				writes++
				assert.Equal(t, path+"/pulls/7/requested_reviewers", request.URL.Path)
				var body struct{ Reviewers []string }
				require.NoError(t, json.NewDecoder(request.Body).Decode(&body))
				assert.Equal(t, []string{"missing"}, body.Reviewers)
			}
		}
		assert.Equal(t, 1, writes)
	})
	t.Run("posts one conversation comment", func(t *testing.T) {
		const commentURL = "https://github.com/acme/api/pull/7#issuecomment-9"
		target, transport := newTarget(map[string][]*http.Response{
			path + "/issues/7/comments": {mocks.GitHubResponse(201, `{"id":9,"html_url":"`+commentURL+`"}`)},
		})
		result, err := addRunnerPullRequestComment(t.Context(), nil, target, runnerCommentRequest{Body: "Review complete."})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"id": int64(9), "url": commentURL}, result)
		require.Len(t, transport.Requests, 1)
		assert.Equal(t, http.MethodPost, transport.Requests[0].Method)
	})
	t.Run("closes without merging and treats a closed pull request as unchanged", func(t *testing.T) {
		const closed = `{"state":"closed","merged":false}`
		target, transport := newTarget(map[string][]*http.Response{
			path + "/pulls/7": {mocks.GitHubResponse(200, current), mocks.GitHubResponse(200, closed), mocks.GitHubResponse(200, closed)},
		})
		for _, changed := range []bool{true, false} {
			result, err := closeRunnerPullRequest(t.Context(), nil, target, runnerLinkedPullRequest{})
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"state": "closed", "changed": changed}, result)
		}
		require.Len(t, transport.Requests, 3)
		request := transport.Requests[1]
		assert.Equal(t, http.MethodPatch, request.Method)
		assert.Equal(t, path+"/pulls/7", request.URL.Path)
		var payload map[string]any
		require.NoError(t, json.NewDecoder(request.Body).Decode(&payload))
		assert.Equal(t, "closed", payload["state"])
	})
}

func TestRunnerGitHubPullRequestGrants(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	source := publishRunnerGitHubTools(t, uuid.MustParse(ctx.WorkflowID), factory.ID, r.Organization.ID, "[close_pull_request]")
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)
	repository := "acme/api"
	integrationID := uuid.NewString()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repository, VCSIntegrationID: &integrationID}))
	for i := 1; i <= 2; i++ {
		_, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
			Provider: models.ProviderGitHub, ExternalID: fmt.Sprint(i), Repository: repository, Number: int64(i),
			URL: fmt.Sprintf("https://github.com/acme/api/pull/%d", i), State: models.FactoryPullRequestStateOpen,
		})
		require.NoError(t, err)
	}
	call := func(operation, body string) *httptest.ResponseRecorder {
		return runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/pull-requests/"+operation, body)
	}
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", ctx.ID).Update("state", models.CanvasNodeExecutionStatePending).Error)
	assert.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "").Code, "pending executions cannot discover tools")
	assert.Equal(t, http.StatusForbidden, call("close", "{}").Code)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", ctx.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	assert.Contains(t, listRunnerTools(t, server, token), "close_pull_request")
	assert.Equal(t, http.StatusForbidden, call("merge", `{"method":"squash","expected_head_sha":"abc"}`).Code)
	assert.Equal(t, http.StatusBadRequest, call("close", `{"repository":"acme/other"}`).Code)
	rec := call("close", `{}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "several GitHub pull requests")
	assert.Equal(t, http.StatusBadRequest, call("close", `{"pull_request_id":"`+uuid.NewString()+`"}`).Code)
	linked, err := factoryactions.ListTaskPullRequests(db, order)
	require.NoError(t, err)
	require.Len(t, linked, 2)
	rec = call("close", `{"pull_request_id":"`+linked[0].ID.String()+`"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "GitHub integration is not connected")
	require.NoError(t, db.Create(&models.FactoryPullRequestRun{
		PullRequestID: linked[0].ID, RunID: ctx.RunID, State: models.FactoryPullRequestActivityStateActive, Access: models.FactoryPullRequestAccessConcurrent,
	}).Error)
	rec = call("close", `{}`)
	assert.Equal(t, http.StatusConflict, rec.Code, "the run's bound pull request resolves the ambiguity")
	rec = call("close", `{"pull_request_id":"`+linked[1].ID.String()+`"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "Select the pull request for this run")

	scope, err := runner.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	scope.Flow, scope.WorkOrderID = runner.RunnerFlowSchedule, uuid.Nil
	workspaceToken, err := runner.MintRunnerToken(jwt.NewSigner("test"), *scope, time.Minute)
	require.NoError(t, err)
	assert.NotContains(t, listRunnerTools(t, server, workspaceToken), "close_pull_request")
	assert.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodPost, workspaceToken, "/api/v1/runner/task/pull-requests/close", "{}").Code)

	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	assert.NotContains(t, listRunnerTools(t, server, token), "close_pull_request")
	assert.Equal(t, http.StatusForbidden, call("close", "{}").Code)
}

func TestRunnerTaskPullRequests(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	integrationID := uuid.NewString()
	repository := "acme/api"
	provider := models.ProviderGitHub
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID, AppRepository: &repository, VCSProvider: &provider,
	}))
	pr, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider: models.FactoryPullRequestProviderGitHub, ExternalID: "1", Repository: "acme/api", Number: 7,
		URL: "https://github.com/acme/api/pull/7", Title: "Change the API", State: models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)

	rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/pull-requests", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed struct {
		PullRequests []runnerPullRequestView `json:"pull_requests"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	assert.Equal(t, []runnerPullRequestView{{
		ID: pr.ID, Repository: "acme/api", Number: 7, URL: "https://github.com/acme/api/pull/7", Title: "Change the API", State: "open",
	}}, listed.PullRequests)
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/pull-requests",
		`{"repository":"acme/api","head":"feature","base":"main","title":"Change","body":"Provider output"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, "an unbound token cannot publish a pull request")
	token = bindPublicationTask(t, r, token, api.TaskPayload{})

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/pull-requests",
		`{"repository":"acme/other","head":"feature","base":"main","title":"Change other"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "The pull request repository is not in this workspace.")

	// The task credential reaches provider validation without an organization flag.
	// This fixture has no stored GitHub credentials, so the provider rejects it.
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/pull-requests",
		`{"repository":"acme/api","head":"feature","base":"main","title":"Change"}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "GitHub integration is not connected")

	readOnly := runnerTokenWithScopes(t, token, runner.ScopePullRequestsRead)
	rec = runnerRequest(t, server, http.MethodPost, readOnly, "/api/v1/runner/task/pull-requests",
		`{"repository":"acme/api","head":"feature","base":"main","title":"Change"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestRunnerReviewRedactsOnlyRequestsWithFindings(t *testing.T) {
	for _, tc := range []struct {
		name, credential, input, message string
		status                           int
	}{
		{"credential in path", "GITHUB_TOKEN", `{"phase":"complete","expected_head_sha":"head","findings":[{"severity":"high","category":"bug","path":"src/fixture-review-credential.go","body":"Finding"}]}`, "A finding path contains a credential", http.StatusBadRequest},
		{"rotating credentials with findings", runner.EnvCodexSubscriptionToken, `{"phase":"complete","expected_head_sha":"head","findings":[{"severity":"high","category":"bug","path":"src/file.go","body":"Finding"}]}`, "Cannot verify credential protection", http.StatusForbidden},
		{"rotating credentials at reservation", runner.EnvCodexSubscriptionToken, `{"phase":"begin","expected_head_sha":"head"}`, "Select a GitHub pull request linked to this task", http.StatusBadRequest},
		{"rotating credentials with no findings", runner.EnvCodexSubscriptionToken, `{"phase":"complete","expected_head_sha":"head","findings":[]}`, "Select a GitHub pull request linked to this task", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			t.Setenv("JWT_SECRET", "test")
			server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
			ctx, factory, _ := mustTaskLinkedAgentRun(t, r)
			publishRunnerGitHubTools(t, uuid.MustParse(ctx.WorkflowID), factory.ID, r.Organization.ID, "[report_pull_request_review]")
			token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
			require.Contains(t, listRunnerTools(t, server, token), "report_pull_request_review")
			token = bindPublicationTask(t, r, token, api.TaskPayload{Environment: []api.EnvironmentVariable{{Name: tc.credential, Value: "fixture-review-credential"}}})
			rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/pull-requests/review", tc.input)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), tc.message)
			require.NotContains(t, rec.Body.String(), "fixture-review-credential")
		})
	}
}

func TestRunnerPullRequestErrorReportsAGitHubTimeout(t *testing.T) {
	rec := httptest.NewRecorder()

	writeRunnerPullRequestError(rec, fmt.Errorf("%w: %w", factoryactions.ErrTaskPullRequestGitHubTimeout, context.DeadlineExceeded))

	assert.Equal(t, http.StatusGatewayTimeout, rec.Code)
}

func TestRunnerPullRequestErrorReportsBitbucketFailures(t *testing.T) {
	rec := httptest.NewRecorder()
	writeRunnerPullRequestError(rec, fmt.Errorf("%w: %w", factoryactions.ErrTaskPullRequestBitbucketTimeout, context.DeadlineExceeded))
	assert.Equal(t, http.StatusGatewayTimeout, rec.Code)

	rec = httptest.NewRecorder()
	writeRunnerPullRequestError(rec, &bitbucket.APIError{StatusCode: http.StatusBadRequest, Message: "branch not found"})
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Contains(t, rec.Body.String(), "branch not found")

	rec = httptest.NewRecorder()
	writeRunnerPullRequestError(rec, factoryactions.ErrTaskPullRequestBitbucketNotConnected)
	assert.Equal(t, http.StatusConflict, rec.Code)
}
