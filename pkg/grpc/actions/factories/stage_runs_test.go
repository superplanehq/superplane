package factories

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	factorymodel "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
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
	request := &pb.DescribeFactoryStageRunRequest{FactoryId: factory.ID.String(), RunId: child.ID.String()}
	parent, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), request, StageRunReadAccess{})
	require.NoError(t, err)
	require.Equal(t, rootRun.ID.String(), parent.GetRun().GetRun().GetId())
	request.ExactRun = true
	exact, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), request, StageRunReadAccess{})
	require.NoError(t, err)
	require.Equal(t, child.ID.String(), exact.GetRun().GetRun().GetId())
	require.Nil(t, exact.GetTrace())

	request.RunId = rootRun.ID.String()
	request.IncludeTrace = true
	trace, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), request, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{first.ID.String(), second.ID.String()}, trace.GetTrace().GetTaskIds())

	sibling := child
	sibling.ID = uuid.New()
	require.NoError(t, db.Create(&sibling).Error)
	historyRequest := &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: second.ID.String(), TaskHistory: true}
	history, err := ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), historyRequest)
	require.NoError(t, err)
	require.Len(t, history.GetRuns(), 2)
	runsByID := map[string]*pb.FactoryStageRun{}
	for _, run := range history.GetRuns() {
		runsByID[run.GetRun().GetId()] = run
	}
	require.Contains(t, runsByID, child.ID.String())
	unfilteredParent := runsByID[rootRun.ID.String()]
	require.Equal(t, response.Runs[0].GetCreatedTasks(), unfilteredParent.GetCreatedTasks())
	require.Equal(t, "created", unfilteredParent.GetTaskOutcome())
	historyRequest.StageKey = "backlog"
	history, err = ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), historyRequest)
	require.NoError(t, err)
	require.Len(t, history.GetRuns(), 1)
	require.Equal(t, rootRun.ID.String(), history.Runs[0].GetRun().GetId())

	otherFactory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "OTHR")
	require.NoError(t, err)
	_, err = DescribeFactoryStageRun(context.Background(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{FactoryId: otherFactory.ID.String(), RunId: event.RunID.String(), IncludeTrace: true}, StageRunReadAccess{Tasks: true})
	require.Error(t, err)
}

func TestStageRuns_SharedCreatorDoesNotLinkUnrelatedDescendants(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "LINK")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	canvas.FactoryID = &workspace.ID
	require.NoError(t, db.Model(canvas).Update("factory_id", workspace.ID).Error)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryTaskLabels))
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "trigger", event.ID, event.ID)
	firstTask, created, err := contexts.NewFactoryContext(db, canvas, execution).CreateWorkOrder(core.WorkOrderParams{
		Title: "First task", Labels: []string{"review"},
	})
	require.NoError(t, err)
	require.True(t, created)
	first, err := workspace.FindWorkOrder(db, uuid.MustParse(firstTask.ID))
	require.NoError(t, err)
	second, err := workspace.CreateWorkOrder(db, "Second task", "", &r.User, nil, &event.RunID)
	require.NoError(t, err)
	creator, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
	require.NoError(t, err)
	unlinked := models.CanvasRun{WorkflowID: canvas.ID, NodeID: creator.NodeID, VersionID: creator.VersionID, ParentRunID: &creator.ID, State: models.CanvasRunStateStarted}
	linked := unlinked
	require.NoError(t, db.Create(&unlinked).Error)
	require.NoError(t, db.Create(&linked).Error)
	require.NoError(t, db.Create(&models.FactoryWorkOrderAttachedRun{WorkOrderID: first.ID, RunID: linked.ID, StageKey: "backlog", CreatedAt: time.Now()}).Error)

	t.Run("exact detail uses verified links while tasks are drafts", func(t *testing.T) {
		request := &pb.DescribeFactoryStageRunRequest{FactoryId: workspace.ID.String(), RunId: unlinked.ID.String(), ExactRun: true}
		response, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), request, StageRunReadAccess{Tasks: true})
		require.NoError(t, err)
		require.Nil(t, response.GetRun().GetRun().GetTask())

		request.RunId = linked.ID.String()
		response, err = DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), request, StageRunReadAccess{Tasks: true})
		require.NoError(t, err)
		task := response.GetRun().GetRun().GetTask()
		require.Equal(t, first.ID.String(), task.GetId())
		require.Equal(t, workspace.WorkOrderKey(first.Number), task.GetKey())
		require.Equal(t, first.Title, task.GetTitle())

		response, err = DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), request, StageRunReadAccess{})
		require.NoError(t, err)
		require.Nil(t, response.GetRun().GetRun().GetTask())
	})

	changed, err := first.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen, Actor: &r.User})
	require.NoError(t, err)
	require.True(t, changed)

	for taskID, want := range map[uuid.UUID][]string{
		first.ID:  {creator.ID.String(), linked.ID.String()},
		second.ID: {creator.ID.String()},
	} {
		page, err := ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{
			FactoryId: workspace.ID.String(), WorkOrderId: taskID.String(), TaskHistory: true,
		})
		require.NoError(t, err)
		var ids []string
		for _, run := range page.GetRuns() {
			ids = append(ids, run.GetRun().GetId())
		}
		require.ElementsMatch(t, want, ids)
	}
	for runID, want := range map[uuid.UUID][]string{
		creator.ID:  {first.ID.String(), second.ID.String()},
		unlinked.ID: nil,
		linked.ID:   {first.ID.String()},
	} {
		response, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{
			FactoryId: workspace.ID.String(), RunId: runID.String(), IncludeTrace: true,
		}, StageRunReadAccess{Tasks: true})
		require.NoError(t, err)
		require.ElementsMatch(t, want, response.GetTrace().GetTaskIds())
	}

	// The same run ID can also be explicitly attributed to a promotion.
	changed, err = second.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateOpen, Run: &factorymodel.RunRef{ID: creator.ID},
	})
	require.NoError(t, err)
	require.True(t, changed)
	response, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{
		FactoryId: workspace.ID.String(), RunId: unlinked.ID.String(), IncludeTrace: true,
	}, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.Equal(t, []string{second.ID.String()}, response.GetTrace().GetTaskIds())

	// A standalone label change from the creator really does link descendants.
	_, err = first.UpdateLabels(db, []string{"triage"}, nil, models.TaskLabelActor{RunID: creator.ID, CanvasID: canvas.ID})
	require.NoError(t, err)
	response, err = DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{
		FactoryId: workspace.ID.String(), RunId: unlinked.ID.String(), IncludeTrace: true,
	}, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{first.ID.String(), second.ID.String()}, response.GetTrace().GetTaskIds())
}

func TestStageRuns_TaskHistoryIncludesRecordedDecisionsAndTimelineEvents(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "LINK")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "trigger", Type: models.NodeTypeTrigger},
		{NodeID: "on-task", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "onWorkOrder"}})},
		{NodeID: "legacy-on-task", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "onWorkOrder"}, Trigger: &models.TriggerRef{Name: "other"}})},
		{NodeID: "not-on-task", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "other"}, Trigger: &models.TriggerRef{Name: "onWorkOrder"}})},
		{NodeID: "create", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "createWorkOrder"}})},
	}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", workspace.ID).Error)
	order, err := workspace.CreateWorkOrder(db, "Existing task", "", &r.User, nil, nil)
	require.NoError(t, err)
	other, err := workspace.CreateWorkOrder(db, "Other existing task", "", &r.User, nil, nil)
	require.NoError(t, err)
	emit := func() *models.CanvasEvent {
		return support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	}
	duplicate, retried, commented, statusUpdated, malformed := emit(), emit(), emit(), emit(), emit()
	emitTaskEvent := func(nodeID, taskID string) *models.CanvasEvent {
		event := support.EmitCanvasEventForNodeWithData(t, canvas.ID, nodeID, "default", nil, map[string]any{
			"type": "workOrder.created",
			"data": map[string]any{"workOrder": map[string]any{"id": taskID}},
		})
		require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", event.RunID).Update("factory_context", nil).Error)
		return event
	}
	legacy := emitTaskEvent("on-task", "{"+strings.ToUpper(strings.ReplaceAll(order.ID.String(), "-", ""))+"}")
	legacyComponent := emitTaskEvent("legacy-on-task", order.ID.String())
	conflictingRef := emitTaskEvent("not-on-task", order.ID.String())
	unrelated := emitTaskEvent("trigger", order.ID.String())
	malformedEvent := emitTaskEvent("on-task", order.ID.String()+"-")
	otherWorkspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "OTHR")
	require.NoError(t, err)
	foreignTask, err := otherWorkspace.CreateWorkOrder(db, "Other workspace task", "", &r.User, nil, nil)
	require.NoError(t, err)
	foreignEvent := emitTaskEvent("on-task", foreignTask.ID.String())
	recordDecision := func(rootEvent, incomingEvent *models.CanvasEvent, taskID string) {
		execution := support.CreateCanvasNodeExecution(t, canvas.ID, "create", rootEvent.ID, incomingEvent.ID)
		require.NoError(t, db.Model(execution).Updates(map[string]any{
			"state": models.CanvasNodeExecutionStateFinished, "result": models.CanvasNodeExecutionResultPassed,
			"metadata": datatypes.NewJSONType(map[string]any{models.CanvasNodeExecutionExistingTaskIDKey: taskID}),
		}).Error)
	}
	independentInput := &models.CanvasEvent{WorkflowID: canvas.ID, NodeID: "trigger", Channel: "default", RunID: duplicate.RunID, State: models.CanvasEventStatePending}
	require.NoError(t, db.Create(independentInput).Error)
	recordDecision(duplicate, duplicate, strings.ToUpper(order.ID.String()))
	recordDecision(duplicate, independentInput, other.ID.String())
	recordDecision(retried, retried, order.ID.String())
	recordDecision(malformed, malformed, order.ID.String()+"-")
	later := support.CreateCanvasNodeExecution(t, canvas.ID, "create", retried.ID, retried.ID)
	require.NoError(t, db.Model(later).Update("created_at", time.Now().Add(time.Minute)).Error)
	_, err = order.RecordCommentAdded(db, models.FactoryWorkOrderCommentParams{
		Body: "Automation comment", Author: factorymodel.WorkOrderCommentAuthor{Kind: factorymodel.CommentAuthorKindAutomation},
		Run: &factorymodel.RunRef{ID: commented.RunID},
	})
	require.NoError(t, err)
	changed, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateOpen,
		Run:     &factorymodel.RunRef{ID: statusUpdated.RunID},
	})
	require.NoError(t, err)
	require.True(t, changed)
	parent, err := models.FindCanvasRunInTransaction(db, canvas.ID, duplicate.RunID)
	require.NoError(t, err)
	child := models.CanvasRun{WorkflowID: canvas.ID, NodeID: "trigger", VersionID: parent.VersionID, ParentRunID: &parent.ID, State: models.CanvasRunStateStarted}
	require.NoError(t, db.Create(&child).Error)

	for _, history := range []struct {
		taskID uuid.UUID
		runIDs []string
	}{
		{order.ID, []string{duplicate.RunID.String(), commented.RunID.String(), statusUpdated.RunID.String(), child.ID.String(), legacy.RunID.String(), legacyComponent.RunID.String()}},
		{other.ID, []string{duplicate.RunID.String(), child.ID.String()}},
	} {
		page, err := ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{
			FactoryId: workspace.ID.String(), WorkOrderId: history.taskID.String(), TaskHistory: true,
		})
		require.NoError(t, err)
		var ids []string
		for _, run := range page.GetRuns() {
			ids = append(ids, run.GetRun().GetId())
		}
		require.ElementsMatch(t, history.runIDs, ids)
	}
	for _, trace := range []struct {
		runID   uuid.UUID
		taskIDs []string
	}{
		{child.ID, []string{order.ID.String(), other.ID.String()}},
		{commented.RunID, []string{order.ID.String()}},
		{statusUpdated.RunID, []string{order.ID.String()}},
		{legacy.RunID, []string{order.ID.String()}},
		{legacyComponent.RunID, []string{order.ID.String()}},
		{conflictingRef.RunID, nil},
		{unrelated.RunID, nil},
		{foreignEvent.RunID, nil},
		{malformed.RunID, nil},
		{malformedEvent.RunID, nil},
	} {
		response, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{
			FactoryId: workspace.ID.String(), RunId: trace.runID.String(), IncludeTrace: true,
		}, StageRunReadAccess{Tasks: true})
		require.NoError(t, err)
		require.ElementsMatch(t, trace.taskIDs, response.GetTrace().GetTaskIds())
	}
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

func TestStageRuns_ActiveSummaryShowsOnlyTasklessRuns(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "TASK")
	require.NoError(t, err)
	createCanvas := func(stage, templateID string) *models.Canvas {
		node := models.CanvasNode{NodeID: "trigger", Type: models.NodeTypeTrigger}
		if templateID != "" {
			node.Metadata = datatypes.NewJSONType(models.FactoryAppTemplateMetadata(templateID, 1))
		}
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{node}, nil)
		require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "display_column_key": stage}).Error)
		return canvas
	}
	canvas := createCanvas("verify", "")
	task, err := factory.CreateWorkOrder(db, "Existing task", "", &r.User, nil, nil)
	require.NoError(t, err)
	emit := func(data map[string]any) uuid.UUID {
		return support.EmitCanvasEventForNodeWithData(t, canvas.ID, "trigger", "default", nil, data).RunID
	}

	// Admit feedback before taskless runs so it would take preview slots if counted.
	var feedbackIDs []uuid.UUID
	for _, source := range []string{models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion, models.FactoryPRFeedbackHandlerSourcePullRequestChecks} {
		feedback := createCanvas("verify", "")
		_, err := factory.CreatePRFeedbackHandler(db, feedback.ID, models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest, source)
		require.NoError(t, err)
		event := support.EmitCanvasEventForNode(t, feedback.ID, "trigger", "default", nil)
		feedbackIDs = append(feedbackIDs, event.RunID)
	}

	pullRequest, err := task.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider:   models.FactoryPullRequestProviderGitHub,
		Repository: "acme/app",
		Number:     42,
		URL:        "https://github.com/acme/app/pull/42",
		State:      models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)
	linked := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	support.CreateCanvasNodeExecution(t, canvas.ID, "trigger", linked.ID, linked.ID)
	require.NoError(t, pullRequest.LinkRun(db, linked.RunID, "Address feedback"))
	feedbackIDs = append(feedbackIDs, linked.RunID)
	refinementRun := emit(map[string]any{"type": "manual.run"})
	require.NoError(t, task.RecordRefinementRun(db, refinementRun))

	// A template alone does not tie a run to a task.
	standalone := createCanvas("verify", prFeedbackDiscussionTemplateID)
	standaloneRun := support.EmitCanvasEventForNode(t, standalone.ID, "trigger", "default", nil).RunID
	manual := emit(map[string]any{"type": "manual.run"})
	foreignTask := emit(map[string]any{"data": map[string]any{"workOrder": map[string]any{"id": uuid.NewString()}}})
	emit(map[string]any{"type": "manual.run"})
	taskRun := emit(map[string]any{"data": map[string]any{"workOrder": map[string]any{"id": task.ID.String()}}})
	snakeTaskRun := emit(map[string]any{"data": map[string]any{"work_order": map[string]any{"id": task.ID.String()}}})
	planningRun := emit(map[string]any{"type": "manual.run"})
	require.NoError(t, db.Exec(
		"INSERT INTO factory_planning_sessions (organization_id, factory_id, created_by_user_id, repository, state, kind, canvas_id, canvas_run_id) VALUES (?, ?, ?, '', 'running', 'task_creation', ?, ?)",
		r.Organization.ID, factory.ID, r.User, canvas.ID, planningRun,
	).Error)

	for _, id := range []uuid.UUID{taskRun, snakeTaskRun} {
		run, err := models.FindCanvasRunInTransaction(db, canvas.ID, id)
		require.NoError(t, err)
		require.Equal(t, task.ID.String(), run.FactoryContext.Data().WorkOrderID)
	}
	summary, err := ListFactoryStageRunSummaries(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunSummariesRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	require.Len(t, summary.Stages, 1)
	require.Equal(t, "verify", summary.Stages[0].StageKey)
	require.EqualValues(t, 4, summary.Stages[0].ActiveCount)
	ids := []string{}
	for _, run := range summary.Stages[0].Runs {
		ids = append(ids, run.Run.Id)
	}
	require.Equal(t, []string{standaloneRun.String(), manual.String(), foreignTask.String()}, ids)

	history, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	require.EqualValues(t, 11, history.TotalCount)
	historyIDs := make([]string, 0, len(history.Runs))
	for _, run := range history.Runs {
		historyIDs = append(historyIDs, run.Run.Id)
	}
	for _, id := range feedbackIDs {
		require.Contains(t, historyIDs, id.String())
	}
	detail, err := DescribeFactoryStageRun(context.Background(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{FactoryId: factory.ID.String(), RunId: linked.RunID.String()}, StageRunReadAccess{Tasks: true})
	require.NoError(t, err)
	require.Equal(t, linked.RunID.String(), detail.Run.Run.Id)
}

func TestStageRuns_TaskFilterListsAutomationRunsForOneTask(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "TRUN")
	require.NoError(t, err)
	ref := datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "github.createIssueComment"}})
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "trigger", Type: models.NodeTypeTrigger},
		{NodeID: "comment", Type: models.NodeTypeComponent, Ref: ref},
	}, nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": "backlog"}).Error)
	task, err := factory.CreateWorkOrder(db, "Task", "", &r.User, nil, nil)
	require.NoError(t, err)
	other, err := factory.CreateWorkOrder(db, "Other task", "", &r.User, nil, nil)
	require.NoError(t, err)
	emit := func(orderID uuid.UUID) *models.CanvasEvent {
		data := map[string]any{"data": map[string]any{"workOrder": map[string]any{"id": orderID.String()}}}
		return support.EmitCanvasEventForNodeWithData(t, canvas.ID, "trigger", "default", nil, data)
	}

	commented := emit(task.ID)
	attached := support.EmitCanvasEventForNodeWithData(t, canvas.ID, "trigger", "default", nil, map[string]any{"type": "webhook"})
	require.NoError(t, db.Create(&models.FactoryWorkOrderAttachedRun{WorkOrderID: task.ID, RunID: attached.RunID, StageKey: "backlog", CreatedAt: time.Now()}).Error)
	emit(other.ID)
	lineStep := emit(task.ID)
	planning := emit(task.ID)

	line, err := factory.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step", "start")
	require.NoError(t, line.Update(db, nil, []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}}, nil))
	var result *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, result, err = line.Dispatch(tx, other)
		return err
	}))
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("id = ?", result.Execution.ID).Update("run_id", lineStep.RunID).Error)
	require.NoError(t, db.Exec(
		"INSERT INTO factory_planning_sessions (organization_id, factory_id, created_by_user_id, repository, state, kind, canvas_id, canvas_run_id) VALUES (?, ?, ?, '', 'running', 'task_creation', ?, ?)",
		r.Organization.ID, factory.ID, r.User, canvas.ID, planning.RunID,
	).Error)

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "comment", commented.ID, commented.ID)
	require.NoError(t, db.Model(execution).Updates(map[string]any{"run_id": commented.RunID, "state": models.CanvasNodeExecutionStateFinished, "result": models.CanvasNodeExecutionResultPassed}).Error)
	commentURL := "https://github.com/acme/payments/issues/12#issuecomment-1"
	support.EmitCanvasEventForNodeWithData(t, canvas.ID, "comment", "default", &execution.ID, map[string]any{"type": "github.issueComment", "data": map[string]any{"html_url": commentURL}})

	response, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: task.ID.String()})
	require.NoError(t, err)
	ids := []string{}
	byID := map[string]*pb.FactoryStageRun{}
	for _, run := range response.Runs {
		ids = append(ids, run.Run.Id)
		byID[run.Run.Id] = run
	}
	require.ElementsMatch(t, []string{commented.RunID.String(), attached.RunID.String()}, ids)
	require.Equal(t, commentURL, byID[commented.RunID.String()].GithubCommentUrl)
	require.NotNil(t, byID[commented.RunID.String()].GithubCommentAt)
	require.Empty(t, byID[attached.RunID.String()].GithubCommentUrl)
	require.Equal(t, commented.ID.String(), byID[commented.RunID.String()].Run.RootEvent.GetId())
	require.Equal(t, task.ID.String(), byID[commented.RunID.String()].WorkOrderId)
	require.Empty(t, byID[attached.RunID.String()].WorkOrderId)

	// A planning link and two separate dispatches must survive task-history paging.
	// The attachment already has a link; recording it as a refinement must not duplicate it.
	require.NoError(t, task.RecordRefinementRun(db, attached.RunID))
	var session models.FactoryPlanningSession
	require.NoError(t, db.Where("canvas_run_id = ?", planning.RunID).First(&session).Error)
	require.NoError(t, db.Create(&models.FactoryPlanningSessionWorkOrder{SessionID: session.ID, WorkOrderID: task.ID}).Error)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", planning.RunID).UpdateColumn("factory_context", gorm.Expr(`'{"planningSession": true}'::jsonb`)).Error)
	planningDetail, err := DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{FactoryId: factory.ID.String(), RunId: planning.RunID.String(), ExactRun: true}, StageRunReadAccess{})
	require.NoError(t, err)
	require.Equal(t, planning.RunID.String(), planningDetail.GetRun().GetRun().GetId())
	require.Empty(t, planningDetail.GetRun().GetStageKey())
	rootRun, err := models.FindCanvasRunInTransaction(db, canvas.ID, commented.RunID)
	require.NoError(t, err)
	child := models.CanvasRun{WorkflowID: canvas.ID, NodeID: "trigger", VersionID: rootRun.VersionID, ParentRunID: &rootRun.ID, State: models.CanvasRunStateStarted}
	require.NoError(t, db.Create(&child).Error)
	grandchild := models.CanvasRun{WorkflowID: canvas.ID, NodeID: "trigger", VersionID: rootRun.VersionID, ParentRunID: &child.ID, State: models.CanvasRunStateFinished, Result: models.CanvasRunResultFailed}
	require.NoError(t, db.Create(&grandchild).Error)
	for range 2 {
		dispatch := models.FactoryWorkOrderLineDispatch{ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: task.ID, LineID: line.ID, LineName: line.Name, State: models.FactoryWorkOrderLineDispatchStateFinished}
		require.NoError(t, db.Create(&dispatch).Error)
		run := emit(uuid.New()) // Only the dispatch ties this run to the task.
		require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: task.ID, LineID: line.ID, LineDispatchID: dispatch.ID, RunID: &run.RunID}).Error)
		ids = append(ids, run.RunID.String())
	}
	ids = append(ids, planning.RunID.String(), lineStep.RunID.String(), child.ID.String(), grandchild.ID.String())
	page, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: factory.WorkOrderKey(task.Number), TaskHistory: true})
	require.NoError(t, err)
	var historyIDs []string
	for _, row := range page.Runs {
		historyIDs = append(historyIDs, row.Run.Id)
		if row.Run.Id == planning.RunID.String() {
			require.Empty(t, row.StageKey)
		}
	}
	require.ElementsMatch(t, ids, historyIDs)
	require.EqualValues(t, len(ids), page.TotalCount)

	now := time.Now().UTC().Truncate(time.Second)
	for i, id := range ids {
		require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", id).Updates(map[string]any{"created_at": now.Add(time.Duration(i) * time.Second), "state": models.CanvasRunStateFinished, "result": models.CanvasRunResultFailed}).Error)
	}
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", planning.RunID).Update("created_at", now).Error) // No recorded stage.
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", ids[3]).Updates(map[string]any{"created_at": now, "result": models.CanvasRunResultPassed}).Error)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id IN ?", []uuid.UUID{lineStep.RunID, commented.RunID, child.ID}).Update("created_at", now.Add(-time.Second)).Error)
	descendants, err := ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: factory.WorkOrderKey(task.Number), TaskHistory: true, Status: "failed", Since: timestamppb.New(now.Add(time.Duration(len(ids)-1) * time.Second)), Limit: 1})
	require.NoError(t, err)
	require.EqualValues(t, 1, descendants.TotalCount)
	require.Len(t, descendants.Runs, 1)
	require.Equal(t, grandchild.ID.String(), descendants.Runs[0].Run.Id)
	// Give the two matching runs fixed relative times, independent of list order.
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", commented.RunID).Update("created_at", now).Error)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", attached.RunID).Update("created_at", now.Add(time.Second)).Error)
	request := &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: factory.WorkOrderKey(task.Number), TaskHistory: true, StageKey: "backlog", Status: "failed", Since: timestamppb.New(now), Before: timestamppb.New(now.Add(2 * time.Second)), Limit: 1}
	page, err = ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.EqualValues(t, 2, page.TotalCount)
	require.Len(t, page.Runs, 1)
	require.Equal(t, attached.RunID.String(), page.Runs[0].Run.Id)
	require.NotEmpty(t, page.NextCursor)
	request.Cursor = page.NextCursor
	page, err = ListFactoryStageRuns(t.Context(), r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.Len(t, page.Runs, 1)
	require.Equal(t, commented.RunID.String(), page.Runs[0].Run.Id)
	require.Empty(t, page.NextCursor)

	board, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), StageKey: "backlog"})
	require.NoError(t, err)
	for _, run := range board.Runs {
		require.Empty(t, run.GithubCommentUrl)
	}

	_, err = ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: "not-a-task"})
	require.Error(t, err)
}
