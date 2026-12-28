package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__WorkOrderVisibility_ArchivesStayHiddenAndRejectionsStayVisible(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, "Task visibility", "", "TV")
	require.NoError(t, err)

	for _, result := range []pb.WorkOrder_Result{pb.WorkOrder_RESULT_ARCHIVED, pb.WorkOrder_RESULT_REJECTED} {
		order, err := factory.CreateWorkOrder(db, result.String(), "", &r.User, nil, nil)
		require.NoError(t, err)
		closed, err := CloseWorkOrder(ctx, r.Organization.ID.String(), &pb.CloseWorkOrderRequest{
			FactoryId: factory.ID.String(), OrderId: order.ID.String(), Result: result,
		})
		require.NoError(t, err)
		assert.Equal(t, result, closed.Order.Result)
		_, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
			FactoryId: factory.ID.String(), OrderId: order.ID.String(),
		})
		if result == pb.WorkOrder_RESULT_ARCHIVED {
			assert.Equal(t, codes.NotFound, grpcerrors.Code(err))
		} else {
			require.NoError(t, err)
		}
	}

	legacy, err := factory.CreateWorkOrder(db, "Legacy archive", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = legacy.Close(db, models.FactoryWorkOrderResultRejected, &r.User)
	require.NoError(t, err)
	_, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: factory.ID.String(), OrderId: legacy.ID.String(),
	})
	assert.Equal(t, codes.NotFound, grpcerrors.Code(err))
	line, err := factory.CreateLine(db, "legacy", nil)
	require.NoError(t, err)
	support.CreateFactoryLineDispatch(t, r.Organization.ID, factory.ID, legacy.ID, line.ID, line.Name, nil)
	_, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: factory.ID.String(), OrderId: legacy.ID.String(),
	})
	assert.Equal(t, codes.NotFound, grpcerrors.Code(err))

	prClosed, err := factory.CreateWorkOrder(db, "Closed PR", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = prClosed.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	_, err = prClosed.Close(db, models.FactoryWorkOrderResultPRClosed, nil)
	require.NoError(t, err)

	for _, results := range [][]pb.WorkOrder_Result{nil, {pb.WorkOrder_RESULT_REJECTED, pb.WorkOrder_RESULT_PR_CLOSED}} {
		page, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
			FactoryId: factory.ID.String(), Results: results,
		})
		require.NoError(t, err)
		assert.Equal(t, uint32(2), page.TotalCount)
		require.Len(t, page.Orders, 2)
		assert.ElementsMatch(t, []pb.WorkOrder_Result{pb.WorkOrder_RESULT_REJECTED, pb.WorkOrder_RESULT_PR_CLOSED},
			[]pb.WorkOrder_Result{page.Orders[0].Result, page.Orders[1].Result})
		for _, order := range page.Orders {
			assert.Equal(t, "Done", order.GetCurrentStage())
		}
	}

	history, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factory.ID.String(), IncludeArchived: true,
	})
	require.NoError(t, err)
	assert.Equal(t, uint32(4), history.TotalCount)
	require.Len(t, history.Orders, 4)
	for _, order := range history.Orders {
		assert.NotEmpty(t, order.Key)
		assert.NotEmpty(t, order.Title)
		if order.Id == legacy.ID.String() || order.Result == pb.WorkOrder_RESULT_ARCHIVED {
			assert.Empty(t, order.GetCurrentStage())
		}
	}
}

func TestWorkOrderAPIsReportTheCurrentDispatchStage(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, "Stage labels", "", "SL")
	require.NoError(t, err)
	draft, err := workspace.CreateWorkOrder(db, "Draft", "", &r.User, nil, nil)
	require.NoError(t, err)
	open, err := workspace.CreateWorkOrder(db, "Open", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = open.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	closed, err := workspace.CreateWorkOrder(db, "Closed", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = closed.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	_, err = closed.Close(db, models.FactoryWorkOrderResultCompleted, &r.User)
	require.NoError(t, err)
	line, err := workspace.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	review := models.FactoryLineStage{ID: uuid.New(), Key: "custom-review", Name: "Final review", Kind: models.FactoryLineStagePhase}
	liveStages := append([]models.FactoryLineStage{line.StagesValue()[0], review}, line.StagesValue()[1:]...)
	liveStages[0].Name = "Incoming"
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, liveStages))
	older := support.CreateFactoryLineDispatch(t, r.Organization.ID, workspace.ID, open.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(older).Updates(map[string]any{
		"state": models.FactoryWorkOrderLineDispatchStateFinished, "current_stage_key": models.CanvasColumnKeyImplement,
	}).Error)
	newer := support.CreateFactoryLineDispatch(t, r.Organization.ID, workspace.ID, open.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(newer).Updates(map[string]any{
		"current_stage_key": review.Key, "stages": datatypes.NewJSONSlice(liveStages),
	}).Error)

	page, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{FactoryId: workspace.ID.String()})
	require.NoError(t, err)
	stages := make(map[string]string, len(page.Orders))
	for _, row := range page.Orders {
		stages[row.Id] = row.GetCurrentStage()
	}
	assert.Equal(t, map[string]string{draft.ID.String(): "Incoming", open.ID.String(): "Final review", closed.ID.String(): "Done"}, stages)
	detail, err := DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: draft.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Incoming", detail.Order.GetCurrentStage())

	completed := support.CreateFactoryLineDispatch(t, r.Organization.ID, workspace.ID, closed.ID, line.ID, line.Name, nil)
	otherLine, err := workspace.CreateLine(db, "other", nil)
	require.NoError(t, err)
	otherStages := otherLine.StagesValue()
	otherStages[len(otherStages)-1].Name = "Delivered"
	require.NoError(t, otherLine.UpdateConfiguration(db, nil, nil, nil, otherStages))
	abandoned := support.CreateFactoryLineDispatch(t, r.Organization.ID, workspace.ID, closed.ID, otherLine.ID, otherLine.Name, nil)
	require.NoError(t, abandoned.Finish(db, models.CanvasRunResultCancelled))
	liveStages[len(liveStages)-1].Name = "Released"
	require.NoError(t, db.Model(completed).Update("stages", datatypes.NewJSONSlice(liveStages)).Error)
	require.NoError(t, completed.EnterStage(db, models.CanvasColumnKeyDone))
	require.NoError(t, completed.Finish(db, models.CanvasRunResultPassed))
	liveStages[len(liveStages)-1].Name = "Shipped"
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: open.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Final review", detail.Order.GetCurrentStage())
	liveStages[1].Name = "Renamed review"
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, liveStages))
	page, err = ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{FactoryId: workspace.ID.String()})
	require.NoError(t, err)
	for _, row := range page.Orders {
		stages[row.Id] = row.GetCurrentStage()
	}
	assert.Equal(t, "Renamed review", stages[open.ID.String()])
	assert.Equal(t, "Shipped", stages[closed.ID.String()])
	assert.Equal(t, "Backlog", stages[draft.ID.String()])
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: open.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Renamed review", detail.Order.GetCurrentStage())
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, []models.FactoryLineStage{}))
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: open.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Final review", detail.Order.GetCurrentStage())
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: closed.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Released", detail.Order.GetCurrentStage())

	// A retry can reactivate an older traversal whose stage comes from its step.
	require.NoError(t, newer.EnterStage(db, models.CanvasColumnKeyVerify))
	require.NoError(t, newer.Finish(db, models.CanvasRunResultPassed))
	inVerify, err := open.IsWaitingAfterPassedStage(db)
	require.NoError(t, err)
	require.True(t, inVerify)
	steps := datatypes.NewJSONSlice([]models.FactoryLineStep{{StageKey: "implement"}, {StageKey: "test"}})
	require.NoError(t, db.Model(older).Updates(map[string]any{
		"state": models.FactoryWorkOrderLineDispatchStateActive, "current_stage_key": "", "steps": steps,
		"stages": datatypes.NewJSONSlice([]models.FactoryLineStage{{Key: "test", Name: "Run tests"}}),
	}).Error)
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: workspace.ID, WorkOrderID: open.ID,
		LineID: line.ID, LineDispatchID: older.ID, StepIndex: 1, StepName: "Tests", Status: models.FactoryWorkOrderExecutionStatusRunning,
	}).Error)
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: open.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Run tests", detail.Order.GetCurrentStage())
	inVerify, err = open.IsWaitingAfterPassedStage(db)
	require.NoError(t, err)
	assert.False(t, inVerify)

	app := createOnWorkOrderCanvas(t, r, workspace.ID)
	queued := &models.FactoryWorkOrderQueueItem{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: workspace.ID, WorkOrderID: open.ID,
		LineID: line.ID, LineDispatchID: older.ID, StepIndex: 2, StepName: "Review", AppID: app.ID, StageKey: "review",
	}
	require.NoError(t, db.Create(queued).Error)
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("line_dispatch_id = ?", older.ID).
		Update("status", models.FactoryWorkOrderExecutionStatusFinished).Error)
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: open.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "review", detail.Order.GetCurrentStage())

	// The older traversal reached a manual gate after the newer one stopped.
	require.NoError(t, db.Delete(queued).Error)
	require.NoError(t, older.EnterStage(db, "test"))
	require.NoError(t, older.Finish(db, models.CanvasRunResultPassed))
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: open.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, "Run tests", detail.Order.GetCurrentStage())
	require.Len(t, detail.Order.LineDispatches, 2)
	first, second := detail.Order.LineDispatches[0], detail.Order.LineDispatches[1]
	assert.Equal(t, older.ID.String(), first.Id)
	assert.Equal(t, newer.ID.String(), second.Id)
	assert.True(t, first.GetUpdatedAt().AsTime().After(second.GetUpdatedAt().AsTime()))
	inVerify, err = open.IsWaitingAfterPassedStage(db)
	require.NoError(t, err)
	assert.False(t, inVerify)
}

func TestWorkOrderStageKeepsSavedNameWhenPhaseKeyIsReused(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, "Reused stage keys", "", "RS")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Run QA", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	qa, qaStart := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Quality assurance", "start")
	steps := []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: qa.ID, Entrypoint: qaStart}}
	line, err := workspace.CreateLine(db, "ship", steps)
	require.NoError(t, err)
	stage := line.Stages[1]
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, workspace.ID, order.ID, line.ID, line.Name, steps)
	require.NoError(t, db.Model(dispatch).Updates(map[string]any{"stages": line.Stages, "current_stage_key": stage.Key}).Error)

	require.NoError(t, line.Update(db, nil, []models.FactoryLineStep{}, nil))
	deploy, deployStart := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Deploy", "start")
	require.NoError(t, line.Update(db, nil, []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: deploy.ID, Entrypoint: deployStart}}, nil))
	require.Equal(t, stage.Key, line.Stages[1].Key)
	require.NotEqual(t, stage.ID, line.Stages[1].ID)

	detail, err := DescribeWorkOrder(ctx, r.Organization.ID.String(), &pb.DescribeWorkOrderRequest{
		FactoryId: workspace.ID.String(), OrderId: order.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, stage.Name, detail.Order.GetCurrentStage())
}

func TestWorkOrderStageUsesLegacyDispatchStep(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, "Legacy stages", "", "LS")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Run QA", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	build, start := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Build", "start")
	qa, qaStart := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Quality assurance", "start")
	steps := []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: build.ID, Entrypoint: start},
		{Type: models.FactoryLineStepTypeRunApp, AppID: qa.ID, Entrypoint: qaStart},
	}
	line, err := workspace.CreateLine(db, "ship", steps)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, workspace.ID, order.ID, line.ID, line.Name, steps)
	request := &pb.DescribeWorkOrderRequest{FactoryId: workspace.ID.String(), OrderId: order.ID.String()}
	queue := &models.FactoryWorkOrderQueueItem{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: workspace.ID, WorkOrderID: order.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, AppID: qa.ID, StepIndex: 1, StepName: "QA",
	}
	require.NoError(t, db.Create(queue).Error)
	detail, err := DescribeWorkOrder(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	assert.Equal(t, qa.Name, detail.Order.GetCurrentStage())

	require.NoError(t, queue.Delete(db))
	later := &models.FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: workspace.ID, WorkOrderID: order.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, StepIndex: 1, StepName: "QA",
		Status: models.FactoryWorkOrderExecutionStatusFinished, Result: models.CanvasRunResultPassed,
		CreatedAt: time.Now().Add(-time.Minute),
	}
	require.NoError(t, db.Create(later).Error)
	require.NoError(t, dispatch.Finish(db, models.CanvasRunResultPassed))
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	assert.Equal(t, "Verify", detail.Order.GetCurrentStage())

	require.NoError(t, dispatch.Reactivate(db))
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: workspace.ID, WorkOrderID: order.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, StepIndex: 0, StepName: "Build attempt",
		Status: models.FactoryWorkOrderExecutionStatusFinished, Result: models.CanvasRunResultFailed,
	}).Error)
	require.NoError(t, dispatch.Finish(db, models.CanvasRunResultFailed))
	page, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{FactoryId: workspace.ID.String()})
	require.NoError(t, err)
	require.Len(t, page.Orders, 1)
	assert.Equal(t, build.Name, page.Orders[0].GetCurrentStage())

	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, []models.FactoryLineStage{}))
	detail, err = DescribeWorkOrder(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	assert.Equal(t, "Build attempt", detail.Order.GetCurrentStage())
}

func Test__ListWorkOrders_PagesByUpdatedAt(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, "Paged Orders", "", "PG")
	require.NoError(t, err)

	first, err := factoryModel.CreateWorkOrder(db, "Oldest", "", &r.User, nil, nil)
	require.NoError(t, err)
	second, err := factoryModel.CreateWorkOrder(db, "Middle", "", &r.User, nil, nil)
	require.NoError(t, err)
	third, err := factoryModel.CreateWorkOrder(db, "Newest", "", &r.User, nil, nil)
	require.NoError(t, err)

	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Millisecond)
	require.NoError(t, db.Model(&models.FactoryWorkOrder{}).Where("id = ?", first.ID).UpdateColumn("updated_at", base).Error)
	require.NoError(t, db.Model(&models.FactoryWorkOrder{}).Where("id = ?", second.ID).UpdateColumn("updated_at", base.Add(time.Hour)).Error)
	require.NoError(t, db.Model(&models.FactoryWorkOrder{}).Where("id = ?", third.ID).UpdateColumn("updated_at", base.Add(2*time.Hour)).Error)

	page, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factoryModel.ID.String(),
		Limit:     2,
	})
	require.NoError(t, err)
	require.Len(t, page.Orders, 2)
	assert.True(t, page.HasNextPage)
	assert.Equal(t, uint32(3), page.TotalCount)
	assert.Equal(t, third.ID.String(), page.Orders[0].GetId())
	assert.Equal(t, second.ID.String(), page.Orders[1].GetId())

	next, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factoryModel.ID.String(),
		Limit:     2,
		BeforeId:  second.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, next.Orders, 1)
	assert.False(t, next.HasNextPage)
	assert.Equal(t, uint32(3), next.TotalCount)
	assert.Equal(t, first.ID.String(), next.Orders[0].GetId())
}

func Test__ListWorkOrders_KeepsStatesWhenUserIDIsSet(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, "User State Filter", "", "US")
	require.NoError(t, err)

	draft, err := factoryModel.CreateWorkOrder(db, "Draft for me", "", &r.User, nil, nil)
	require.NoError(t, err)
	open, err := factoryModel.CreateWorkOrder(db, "Open for me", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = open.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	userID := r.User.String()
	resp, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factoryModel.ID.String(),
		UserId:    &userID,
		States:    []pb.WorkOrder_State{pb.WorkOrder_STATE_DRAFT},
	})
	require.NoError(t, err)
	require.Len(t, resp.Orders, 1)
	assert.Equal(t, draft.ID.String(), resp.Orders[0].GetId())
}

func Test__ListWorkOrders_UsesCountSnapshotForAssignees(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, "Snapshot", "", "SN")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Assign during list", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = factory.CreateWorkOrder(db, "Another task", "", &r.User, nil, nil)
	require.NoError(t, err)

	// Commit an assignment after the count has read its snapshot.
	const callback = "test:assign_after_list_count"
	assigned := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Context != ctx || tx.Statement.Table != "factory_work_orders" || tx.Statement.SQL.String() == "" {
			return
		}
		if _, ok := tx.Statement.Dest.(*int64); !ok || assigned {
			return
		}
		assigned = true
		_ = tx.AddError(order.ReplaceAssignees(db, []uuid.UUID{r.User}))
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	unassigned := true
	req := &pb.ListWorkOrdersRequest{FactoryId: factory.ID.String(), Unassigned: &unassigned, Limit: 1}
	// The older task is the sole result on this cursor page, so the API must count separately.
	first, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	require.Len(t, first.Orders, 2)
	require.Equal(t, order.ID.String(), first.Orders[1].GetId())
	req.BeforeId = first.Orders[0].GetId()
	page, err := ListWorkOrders(ctx, r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.True(t, assigned)
	assert.Equal(t, uint32(2), page.TotalCount)
	require.Len(t, page.Orders, 1)
	assert.Empty(t, page.Orders[0].GetAssignees())
}

func Test__ListWorkOrders_KeepsStatesWhenUserIDAndUnassignedAreSet(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, "User Unassigned State Filter", "", "UU")
	require.NoError(t, err)

	otherUser := support.CreateUser(t, r, r.Organization.ID)

	draftMine, err := factoryModel.CreateWorkOrder(db, "Draft for me", "", &r.User, nil, nil)
	require.NoError(t, err)
	draftUnassigned, err := factoryModel.CreateWorkOrder(db, "Draft unassigned", "", &otherUser.ID, nil, nil)
	require.NoError(t, err)

	openMine, err := factoryModel.CreateWorkOrder(db, "Open for me", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = openMine.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	openUnassigned, err := factoryModel.CreateWorkOrder(db, "Open unassigned", "", &otherUser.ID, nil, nil)
	require.NoError(t, err)
	_, err = openUnassigned.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	userID := r.User.String()
	unassigned := true
	resp, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId:  factoryModel.ID.String(),
		UserId:     &userID,
		Unassigned: &unassigned,
		States:     []pb.WorkOrder_State{pb.WorkOrder_STATE_DRAFT},
	})
	require.NoError(t, err)
	require.Len(t, resp.Orders, 2)
	assert.ElementsMatch(t, []string{draftMine.ID.String(), draftUnassigned.ID.String()}, []string{
		resp.Orders[0].GetId(),
		resp.Orders[1].GetId(),
	})
}

func Test__ListWorkOrders_UsesDefaultLimit(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, "Default Limit", "", "DL")
	require.NoError(t, err)
	_, err = factoryModel.CreateWorkOrder(db, "One", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = factoryModel.CreateWorkOrder(db, "Two", "", &r.User, nil, nil)
	require.NoError(t, err)

	resp, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factoryModel.ID.String(),
	})
	require.NoError(t, err)
	assert.Len(t, resp.Orders, 2)
	assert.False(t, resp.HasNextPage)
}

func Test__ListWorkOrders_FiltersByLine(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, "Line Filter", "", "LF")
	require.NoError(t, err)
	lineA, err := factoryModel.CreateLine(db, "alpha", nil)
	require.NoError(t, err)
	lineB, err := factoryModel.CreateLine(db, "beta", nil)
	require.NoError(t, err)

	onA, err := factoryModel.CreateWorkOrder(db, "On alpha", "", &r.User, nil, nil)
	require.NoError(t, err)
	onB, err := factoryModel.CreateWorkOrder(db, "On beta", "", &r.User, nil, nil)
	require.NoError(t, err)
	unassigned, err := factoryModel.CreateWorkOrder(db, "No line", "", &r.User, nil, nil)
	require.NoError(t, err)

	support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, onA.ID, lineA.ID, lineA.Name, nil)
	support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, onB.ID, lineB.ID, lineB.Name, nil)

	resp, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factoryModel.ID.String(),
		LineId:    lineA.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, resp.Orders, 2)
	ids := []string{resp.Orders[0].GetId(), resp.Orders[1].GetId()}
	assert.ElementsMatch(t, []string{onA.ID.String(), unassigned.ID.String()}, ids)
}

func Test__ListWorkOrders_LineFilterKeepsFactoryAndState(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, "Line Scope", "", "LS")
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "alpha", nil)
	require.NoError(t, err)

	closedOnLine, err := factoryModel.CreateWorkOrder(db, "Closed on line", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = closedOnLine.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	_, err = closedOnLine.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateClosed,
		Result:  models.FactoryWorkOrderResultFailed,
	})
	require.NoError(t, err)
	support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, closedOnLine.ID, line.ID, line.Name, nil)

	draftHere, err := factoryModel.CreateWorkOrder(db, "Draft here", "", &r.User, nil, nil)
	require.NoError(t, err)

	otherFactory, err := models.CreateFactory(db, r.Organization.ID, "Other Line Scope", "", "OL")
	require.NoError(t, err)
	otherDraft, err := otherFactory.CreateWorkOrder(db, "Other factory draft", "", &r.User, nil, nil)
	require.NoError(t, err)

	resp, err := ListWorkOrders(ctx, r.Organization.ID.String(), &pb.ListWorkOrdersRequest{
		FactoryId: factoryModel.ID.String(),
		LineId:    line.ID.String(),
		States:    []pb.WorkOrder_State{pb.WorkOrder_STATE_CLOSED},
	})
	require.NoError(t, err)
	require.Len(t, resp.Orders, 1)
	assert.Equal(t, closedOnLine.ID.String(), resp.Orders[0].GetId())
	assert.NotEqual(t, draftHere.ID.String(), resp.Orders[0].GetId())
	assert.NotEqual(t, otherDraft.ID.String(), resp.Orders[0].GetId())
}
