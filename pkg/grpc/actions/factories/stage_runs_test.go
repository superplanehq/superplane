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
	detail, err := DescribeFactoryStageRun(context.Background(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{FactoryId: factory.ID.String(), RunId: linked.RunID.String()})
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

	board, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), StageKey: "backlog"})
	require.NoError(t, err)
	for _, run := range board.Runs {
		require.Empty(t, run.GithubCommentUrl)
	}

	_, err = ListFactoryStageRuns(context.Background(), r.Organization.ID.String(), &pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), WorkOrderId: "not-a-task"})
	require.Error(t, err)
}
