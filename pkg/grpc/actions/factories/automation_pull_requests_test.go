package factories

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func TestCustomAutomationGitHubPullRequestMerge(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	order, err := factory.CreateWorkOrder(db, "Review", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	pr, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider: models.ProviderGitHub, Repository: "acme/app", Number: 42,
		URL: "https://github.com/acme/app/pull/42", State: models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)
	line, err := factory.CreateLine(db, "Review", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factory.ID, order.ID, line.ID, line.Name, nil)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "agent", Type: models.NodeTypeComponent}}, nil)
	newRun := func() *models.CanvasRun {
		t.Helper()
		event := support.EmitCanvasEventForNode(t, canvas.ID, "agent", "default", nil)
		run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
		require.NoError(t, err)
		return run
	}
	caller := newRun()
	owner := models.FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: order.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, RunID: &caller.ID, Status: models.FactoryWorkOrderExecutionStatusRunning,
	}
	require.NoError(t, db.Create(&owner).Error)
	sibling := newRun()
	competing := owner
	competing.ID, competing.RunID, competing.StepIndex = uuid.New(), &sibling.ID, 1
	require.NoError(t, db.Create(&models.FactoryPullRequestRun{
		PullRequestID: pr.ID, RunID: caller.ID, State: models.FactoryPullRequestActivityStateActive, Access: models.FactoryPullRequestAccessExclusive,
	}).Error)

	const (
		livePR = `{"state":"open","draft":false,"mergeable":true,"mergeable_state":"clean","head":{"sha":"checked-head"}}`
		passed = `{"state":"success","statuses":[{"state":"success"}]}`
		checks = `{"check_runs":[]}`
		method = `{"allow_squash_merge":true}`
	)
	for _, tc := range []struct {
		name, expectedHead                           string
		combined, checkRuns, repository, mergeResult string
		mergeStatus, wantMergeCalls                  int
		competing                                    bool
		mutation                                     string
		wantSHA                                      string
	}{
		{name: "stale head", expectedHead: "old"},
		{name: "failed status", combined: `{"state":"failure","statuses":[{"state":"failure"}]}`, checkRuns: checks},
		{name: "unfinished checks", combined: passed, checkRuns: `{"check_runs":[{"status":"in_progress"}]}`},
		{name: "missing check evaluation", combined: passed},
		{name: "method disabled", combined: passed, checkRuns: checks, repository: `{"allow_squash_merge":false}`},
		{name: "competing execution in the same dispatch", competing: true},
		{name: "competing pull request mutation", mutation: "other"},
		{name: "provider refused merge", combined: passed, checkRuns: checks, repository: method, mergeResult: `{"merged":false,"sha":"not-merged"}`, mergeStatus: 200, wantMergeCalls: 1},
		{name: "provider rules denied merge", combined: passed, checkRuns: checks, repository: method, mergeResult: `{"message":"repository rule failed"}`, mergeStatus: 405, wantMergeCalls: 1},
		{name: "caller does not block its own activity or dispatch", mutation: "caller", combined: passed, checkRuns: checks, repository: method, mergeResult: `{"merged":true,"sha":"merge-commit"}`, mergeStatus: 200, wantMergeCalls: 1, wantSHA: "merge-commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.competing {
				require.NoError(t, db.Create(&competing).Error)
				t.Cleanup(func() { require.NoError(t, db.Delete(&competing).Error) })
			}
			if tc.mutation != "" {
				id := sibling.ID
				if tc.mutation == "caller" {
					id = caller.ID
				}
				require.NoError(t, db.Model(pr).Update("active_mutation_run_id", id).Error)
				pr.ActiveMutationRunID = &id
				t.Cleanup(func() {
					pr.ActiveMutationRunID = nil
					require.NoError(t, db.Model(pr).Update("active_mutation_run_id", nil).Error)
				})
			}
			httpCtx := &testcontexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
				"/repos/acme/app/pulls/42":                        {mocks.GitHubResponse(200, livePR)},
				"/repos/acme/app/commits/checked-head/status":     {mocks.GitHubResponse(200, tc.combined)},
				"/repos/acme/app/commits/checked-head/check-runs": {mocks.GitHubResponse(200, tc.checkRuns)},
				"/repos/acme/app":                                 {mocks.GitHubResponse(200, tc.repository)},
				"/repos/acme/app/pulls/42/merge":                  {mocks.GitHubResponse(tc.mergeStatus, tc.mergeResult)},
			}}
			client, err := common.NewClient(mocks.IntegrationContextForNewSetupFlow(), httpCtx)
			require.NoError(t, err)
			target := &AutomationPullRequest{PullRequest: pr, Client: client, runIDs: []uuid.UUID{caller.ID}}
			head := tc.expectedHead
			if head == "" {
				head = "checked-head"
			}
			sha, err := target.Merge(t.Context(), factory, order, "squash", head)
			if tc.wantSHA == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantSHA, sha)
			var calls int
			for _, request := range httpCtx.Requests {
				if !strings.HasSuffix(request.URL.Path, "/merge") {
					continue
				}
				calls++
				assert.Equal(t, http.MethodPut, request.Method)
				var body map[string]any
				require.NoError(t, json.NewDecoder(request.Body).Decode(&body))
				assert.Equal(t, "squash", body["merge_method"])
				assert.Equal(t, "checked-head", body["sha"])
			}
			assert.Equal(t, tc.wantMergeCalls, calls)
		})
	}
}
