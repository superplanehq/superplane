package factories

import (
	"testing"

	"github.com/google/uuid"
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

func TestRetryFactoryStageRunChecksRootEventEligibility(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "RETRY")
	require.NoError(t, err)
	for _, test := range []struct {
		name         string
		taskActivity bool
		discussion   bool
		legacyOnTask bool
		removedRoute bool
	}{
		{name: "pull request activity requires a task action", taskActivity: true},
		{name: "registered discussion with no activity cannot replay", discussion: true},
		{name: "historical On Task input requires a task action", legacyOnTask: true},
		{name: "another channel does not replace a removed route", removedRoute: true},
		{name: "task output permits replay"},
	} {
		t.Run(test.name, func(t *testing.T) {
			trigger := "github.onPRComment"
			payload := map[string]any{"type": "github.prComment", "data": map[string]any{"comment": map[string]any{"id": 42}}}
			if test.legacyOnTask {
				task, err := workspace.CreateWorkOrder(db, "Existing task", "", &r.User, nil, nil)
				require.NoError(t, err)
				trigger = "onWorkOrder"
				payload = map[string]any{"type": "workOrder.created", "data": map[string]any{"workOrder": map[string]any{"id": task.ID.String()}}}
			}
			canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
				NodeID: "trigger",
				Type:   models.NodeTypeTrigger,
				Ref:    datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: trigger}}),
			}, {NodeID: "step", Type: models.NodeTypeComponent}}, []models.Edge{{SourceID: "trigger", TargetID: "step", Channel: "default"}})
			require.NoError(t, db.Model(canvas).Update("factory_id", workspace.ID).Error)
			if test.discussion {
				_, err := workspace.CreatePRFeedbackHandler(db, canvas.ID, models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest, models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion)
				require.NoError(t, err)
			}
			event := support.EmitCanvasEventForNodeWithData(t, canvas.ID, "trigger", "default", nil, payload)
			run, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
			require.NoError(t, err)
			if test.legacyOnTask || test.removedRoute {
				version, err := models.FindCanvasVersionInTransaction(db, canvas.ID, run.VersionID)
				require.NoError(t, err)
				version.ID = uuid.New()
				if test.removedRoute {
					version.Edges[0].Channel = "other"
				} else {
					version.Nodes[0].Ref.Trigger = &models.TriggerRef{Name: "github.onPRComment"}
					require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, "trigger").
						Update("ref", datatypes.NewJSONType(version.Nodes[0].Ref)).Error)
				}
				require.NoError(t, db.Create(version).Error)
				require.NoError(t, db.Model(canvas).Update("live_version_id", version.ID).Error)
			}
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
			} else if !test.discussion && !test.legacyOnTask && !test.removedRoute {
				_, err := workspace.CreateWorkOrder(db, "Created task", "", &r.User, nil, &run.ID)
				require.NoError(t, err)
			}
			updates := map[string]any{"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultFailed}
			if test.legacyOnTask {
				updates["factory_context"] = nil
			}
			require.NoError(t, db.Model(run).Updates(updates).Error)

			receipt, err := RetryFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.RetryFactoryStageRunRequest{
				FactoryId: workspace.ID.String(), RunId: run.ID.String(),
			}, func(bool, string) error { return nil })
			if test.taskActivity || test.legacyOnTask {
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
			if test.removedRoute {
				require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
				require.ErrorContains(t, err, "no connection for this event channel")
				require.Nil(t, receipt)
				support.VerifyCanvasEventsCount(t, canvas.ID, 1)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, receipt.GetRunId())
			require.NotEqual(t, run.ID.String(), receipt.GetRunId())
			var replayed models.CanvasEvent
			require.NoError(t, db.Where("run_id = ? AND execution_id IS NULL", receipt.GetRunId()).Take(&replayed).Error)
			require.Equal(t, event.Channel, replayed.Channel)
			sourcePayload, err := event.Data.MarshalJSON()
			require.NoError(t, err)
			replayedPayload, err := replayed.Data.MarshalJSON()
			require.NoError(t, err)
			require.JSONEq(t, string(sourcePayload), string(replayedPayload))
		})
	}
}
