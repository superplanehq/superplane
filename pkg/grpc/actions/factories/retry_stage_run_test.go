package factories

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestRetryFactoryStageRunDistinguishesPullRequestActivityFromTaskOutput(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "RETRY")
	require.NoError(t, err)
	for _, test := range []struct {
		name         string
		taskActivity bool
		discussion   bool
	}{
		{name: "pull request activity requires a task action", taskActivity: true},
		{name: "registered discussion with no activity cannot replay", discussion: true},
		{name: "task output permits replay"},
	} {
		t.Run(test.name, func(t *testing.T) {
			canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
				NodeID: "trigger",
				Type:   models.NodeTypeTrigger,
				Ref:    datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onPRComment"}}),
			}}, nil)
			require.NoError(t, db.Model(canvas).Update("factory_id", workspace.ID).Error)
			if test.discussion {
				_, err := workspace.CreatePRFeedbackHandler(db, canvas.ID, models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest, models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion)
				require.NoError(t, err)
			}
			event := support.EmitCanvasEventForNodeWithData(t, canvas.ID, "trigger", "default", nil, map[string]any{
				"type": "github.prComment", "data": map[string]any{"comment": map[string]any{"id": 42}},
			})
			run, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
			require.NoError(t, err)
			if test.taskActivity {
				task, err := workspace.CreateWorkOrder(db, "Existing task", "", &r.User, nil, nil)
				require.NoError(t, err)
				pr, err := task.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/42"})
				require.NoError(t, err)
				activity, err := pr.CreateActivity(db, models.FactoryPullRequestActivityParams{RunID: run.ID, Title: "PR Discussion"})
				require.NoError(t, err)
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return activity.Activity.Finalize(tx, run)
				}))
			} else if !test.discussion {
				_, err := workspace.CreateWorkOrder(db, "Created task", "", &r.User, nil, &run.ID)
				require.NoError(t, err)
			}
			require.NoError(t, db.Model(run).Updates(map[string]any{"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultFailed}).Error)

			receipt, err := RetryFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.RetryFactoryStageRunRequest{
				FactoryId: workspace.ID.String(), RunId: run.ID.String(),
			}, func(bool, string) error { return nil })
			if test.taskActivity {
				require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
				require.ErrorContains(t, err, "Use the task action")
				require.Nil(t, receipt)
				return
			}
			if test.discussion {
				require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
				require.ErrorContains(t, err, "PR Discussion")
				require.Nil(t, receipt)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, receipt.GetRunId())
			require.NotEqual(t, run.ID.String(), receipt.GetRunId())
		})
	}
}
