package factories

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestStageRuns_PreservesOriginAndAllCreatedTasks(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "STAG")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": "backlog"}).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	first, err := factory.CreateWorkOrder(db, "First task", "", &r.User, nil, &event.RunID)
	require.NoError(t, err)
	rootRun, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
	require.NoError(t, err)
	child := models.CanvasRun{ID: uuid.New(), WorkflowID: canvas.ID, NodeID: "trigger", VersionID: rootRun.VersionID, ParentRunID: &event.RunID, State: models.CanvasRunStateStarted}
	require.NoError(t, db.Create(&child).Error)
	second, err := factory.CreateWorkOrder(db, "Second task", "", &r.User, nil, &child.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"column_key": "verify", "name": "Moved automation"}).Error)

	response, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), StageKey: "backlog"})
	require.NoError(t, err)
	require.Len(t, response.Runs, 1)
	require.Equal(t, event.RunID.String(), response.Runs[0].Run.Id)
	require.Equal(t, "backlog", response.Runs[0].StageKey)
	require.Len(t, response.Runs[0].CreatedTasks, 2)
	require.ElementsMatch(t, []string{first.ID.String(), second.ID.String()}, []string{response.Runs[0].CreatedTasks[0].Id, response.Runs[0].CreatedTasks[1].Id})

	otherFactory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "OTHR")
	require.NoError(t, err)
	_, err = DescribeFactoryStageRun(context.Background(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{FactoryId: otherFactory.ID.String(), RunId: event.RunID.String()})
	require.Error(t, err)
}

func TestStageRuns_PaginatesEqualTimestampsAndCountsActiveRuns(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "PAGE")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": "verify"}).Error)
	now := time.Now().UTC().Truncate(time.Second)
	ids := make([]uuid.UUID, 5)
	for i := range ids {
		event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
		ids[i] = event.RunID
	}
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id IN ?", ids).Update("created_at", now).Error)
	request := &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), StageKey: "verify", Limit: 2}
	seen := map[string]bool{}
	for {
		page, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), request)
		require.NoError(t, err)
		require.EqualValues(t, 5, page.TotalCount)
		for _, run := range page.Runs {
			require.False(t, seen[run.Run.Id])
			seen[run.Run.Id] = true
		}
		if page.NextCursor == "" {
			break
		}
		request.Cursor = page.NextCursor
	}
	require.Len(t, seen, 5)
	summary, err := ListFactoryStageRunSummaries(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunSummariesRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	require.Len(t, summary.Stages, 1)
	require.EqualValues(t, 5, summary.Stages[0].ActiveCount)
	require.Len(t, summary.Stages[0].Runs, 3)
}
