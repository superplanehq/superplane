package public

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func TestPublishRunnerMergeConfidence(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider: models.ProviderGitHub, ExternalID: "7", Repository: "acme/api", Number: 7,
		URL: "https://github.com/acme/api/pull/7", State: models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)
	const head = "0123456789abcdef0123456789abcdef01234567"
	server := &Server{BaseURL: "https://superplane.test"}
	task := &taskOwnerTarget{factory: factory, order: order, canvasID: uuid.MustParse(ctx.WorkflowID), canvasRunID: ctx.RunID, nodeID: ctx.NodeID}
	target := func(pr *models.FactoryPullRequest, response string) *factoryactions.AutomationPullRequest {
		t.Helper()
		client, err := common.NewClient(mocks.IntegrationContextForNewSetupFlow(), &testcontexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
			fmt.Sprintf("/repos/%s/pulls/%d", pr.Repository, pr.Number): {mocks.GitHubResponse(200, response)},
		}})
		require.NoError(t, err)
		return &factoryactions.AutomationPullRequest{Client: client, PullRequest: pr}
	}
	const open = `{"state":"open","head":{"sha":"` + head + `"}}`
	request := runnerPublishMergeConfidenceRequest{ReviewedCommit: head, Checks: []runnerPublishedMergeConfidenceCheck{
		{ID: "security", Score: 5, Level: "positive", Summary: "No issues."},
		{ID: "correctness", Label: "Correctness", Score: 2, MaxScore: 5, Level: "critical", Summary: "Nil dereference."},
	}}
	messages := func() []models.AppMessage {
		var found []models.AppMessage
		require.NoError(t, db.Where("canvas_id = ?", task.canvasID).Find(&found).Error)
		return found
	}

	t.Run("rejects a report for a stale head", func(t *testing.T) {
		_, err := server.publishRunnerMergeConfidence(t.Context(), task, target(pullRequest, `{"state":"open","head":{"sha":"ffffffffffffffffffffffffffffffffffffffff"}}`), request)
		var conflict *factoryactions.AutomationPullRequestConflict
		require.ErrorAs(t, err, &conflict)
		assert.Empty(t, messages())
	})

	t.Run("rejects an invalid score before it reads GitHub", func(t *testing.T) {
		invalid := request
		invalid.Checks = []runnerPublishedMergeConfidenceCheck{{ID: "security", Score: 6, Level: "positive", Summary: "Fine."}}
		_, err := server.publishRunnerMergeConfidence(t.Context(), task, &factoryactions.AutomationPullRequest{PullRequest: pullRequest}, invalid)
		var input runnerPullRequestInputError
		require.True(t, errors.As(err, &input))
		assert.Empty(t, messages())
	})

	t.Run("broadcasts the completion event for the resolved pull request", func(t *testing.T) {
		result, err := server.publishRunnerMergeConfidence(t.Context(), task, target(pullRequest, open), request)
		require.NoError(t, err)
		assert.Equal(t, "critical", result.(map[string]any)["overall_level"])
		saved := messages()
		require.Len(t, saved, 1)
		assert.Equal(t, ctx.NodeID, saved[0].NodeID)
		require.NotNil(t, saved[0].SourceRunID)
		assert.Equal(t, ctx.RunID, *saved[0].SourceRunID)
		var payload struct {
			Type, ReportID, PullRequestID, Repository, ReviewedCommit string
			PullNumber                                                int64
			MergeConfidence                                           struct {
				Complete     bool
				OverallScore float64
				OverallLevel string
				TaskURL      string
				Checks       []struct{ ID, Label string }
			}
		}
		require.NoError(t, json.Unmarshal(saved[0].Payload, &payload))
		assert.Equal(t, "merge-confidence.completed", payload.Type)
		assert.Equal(t, ctx.RunID.String(), payload.ReportID)
		assert.Equal(t, pullRequest.ID.String(), payload.PullRequestID)
		assert.Equal(t, "acme/api", payload.Repository)
		assert.Equal(t, int64(7), payload.PullNumber)
		assert.Equal(t, head, payload.ReviewedCommit)
		assert.True(t, payload.MergeConfidence.Complete)
		assert.Equal(t, 2.0, payload.MergeConfidence.OverallScore)
		assert.Equal(t, "critical", payload.MergeConfidence.OverallLevel)
		assert.Contains(t, payload.MergeConfidence.TaskURL, "https://superplane.test/")
		require.Len(t, payload.MergeConfidence.Checks, 2)
		assert.Equal(t, "Security", payload.MergeConfidence.Checks[0].Label, "a missing label uses the check name")
	})

	t.Run("retries return the first result after delivery", func(t *testing.T) {
		saved := messages()
		require.Len(t, saved, 1)
		require.NoError(t, saved[0].Delete(db))
		retry := request
		retry.Checks = request.Checks[:1]
		result, err := server.publishRunnerMergeConfidence(t.Context(), task, target(pullRequest, `{"state":"closed"}`), retry)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"status": "published", "report_id": task.canvasRunID.String(), "overall_score": 2.0, "overall_level": "critical"}, result)
		assert.Empty(t, messages())
	})

	t.Run("a second commit from the same run conflicts", func(t *testing.T) {
		const moved = "ffffffffffffffffffffffffffffffffffffffff"
		second := request
		second.ReviewedCommit = moved
		_, err := server.publishRunnerMergeConfidence(t.Context(), task, target(pullRequest, `{"state":"open","head":{"sha":"`+moved+`"}}`), second)
		var conflict *factoryactions.AutomationPullRequestConflict
		require.ErrorAs(t, err, &conflict)
		assert.Empty(t, messages())
	})

	t.Run("concurrent calls for a second pull request queue one report", func(t *testing.T) {
		second, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
			Provider: models.ProviderGitHub, ExternalID: "8", Repository: "acme/api", Number: 8,
			URL: "https://github.com/acme/api/pull/8", State: models.FactoryPullRequestStateOpen,
		})
		require.NoError(t, err)
		var calls sync.WaitGroup
		start := make(chan struct{})
		for range 2 {
			pr := target(second, open)
			calls.Go(func() {
				<-start
				result, err := server.publishRunnerMergeConfidence(t.Context(), task, pr, request)
				if assert.NoError(t, err) {
					assert.Equal(t, "critical", result.(map[string]any)["overall_level"])
				}
			})
		}
		close(start)
		calls.Wait()
		require.Len(t, messages(), 1)
	})
}
