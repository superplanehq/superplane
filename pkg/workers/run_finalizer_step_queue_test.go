package workers

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type stepQueueFixture struct {
	factory *models.Factory
	line    *models.FactoryLine
}

func stepMaxParallelism(limit int) *int {
	return &limit
}

// setupStepQueueLine creates a factory line whose steps use the given
// maxParallelism values, one app per step.
func setupStepQueueLine(t *testing.T, r *support.ResourceRegistry, stepMaxParallelisms []*int) *stepQueueFixture {
	t.Helper()

	f, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	line, err := f.CreateLine(database.Conn(), support.RandomName("line"), nil)
	require.NoError(t, err)

	steps := make([]models.FactoryLineStep, len(stepMaxParallelisms))
	for i, limit := range stepMaxParallelisms {
		name := support.RandomName("step")
		app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, f.ID, name, "start-"+name)
		steps[i] = models.FactoryLineStep{
			Type:           models.FactoryLineStepTypeRunApp,
			AppID:          app.ID,
			Entrypoint:     entrypoint,
			MaxParallelism: limit,
		}
	}
	require.NoError(t, line.Update(database.Conn(), nil, steps, nil))

	return &stepQueueFixture{factory: f, line: line}
}

func (f *stepQueueFixture) createOpenWorkOrder(t *testing.T, r *support.ResourceRegistry, title string, assignees ...uuid.UUID) *models.FactoryWorkOrder {
	t.Helper()

	order, err := f.factory.CreateWorkOrder(database.Conn(), title, "", &r.User, assignees, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)
	return order
}

// dispatchLine runs the dispatch flow (create the traversal, then start or
// queue step 0) in one transaction, like the DispatchWorkOrder API does.
func (f *stepQueueFixture) dispatchLine(
	t *testing.T,
	order *models.FactoryWorkOrder,
) (*models.FactoryWorkOrderLineDispatch, *models.FactoryLineStepResult) {
	t.Helper()

	var dispatch *models.FactoryWorkOrderLineDispatch
	var result *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var err error
		dispatch, result, err = f.line.Dispatch(tx, order)
		return err
	}))
	return dispatch, result
}

func finishRun(t *testing.T, run *models.CanvasRun, result string) {
	t.Helper()

	now := time.Now()
	require.NoError(t, database.Conn().Model(run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      result,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)
}

func advanceFactoryLine(t *testing.T, r *support.ResourceRegistry, runID uuid.UUID) []factoryLinePendingRun {
	t.Helper()

	pending, _ := advanceFactoryLineWithUpdates(t, r, runID)
	return pending
}

func advanceFactoryLineWithUpdates(
	t *testing.T,
	r *support.ResourceRegistry,
	runID uuid.UUID,
) ([]factoryLinePendingRun, []factoryWorkOrderUpdate) {
	t.Helper()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)

	var pending []factoryLinePendingRun
	var updates []factoryWorkOrderUpdate
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var err error
		pending, updates, err = finalizer.executeNextFactoryLineStep(tx, runID)
		return err
	}))
	return pending, updates
}

func queueItemForDispatch(t *testing.T, dispatchID uuid.UUID) *models.FactoryWorkOrderQueueItemRecord {
	t.Helper()

	byDispatch, err := models.ListFactoryWorkOrderQueueItemsByLineDispatchIDs(database.Conn(), []uuid.UUID{dispatchID})
	require.NoError(t, err)
	if record, ok := byDispatch[dispatchID]; ok {
		return &record
	}
	return nil
}

func executionsForOrder(t *testing.T, orderID uuid.UUID) []models.FactoryWorkOrderExecution {
	t.Helper()

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, database.Conn().
		Where("work_order_id = ?", orderID).
		Order("created_at ASC").
		Find(&executions).Error)
	return executions
}

func reloadDispatch(t *testing.T, dispatchID uuid.UUID) *models.FactoryWorkOrderLineDispatch {
	t.Helper()

	dispatch, err := models.FindWorkOrderLineDispatch(database.Conn(), dispatchID)
	require.NoError(t, err)
	return dispatch
}

func assertExecutionRunID(t *testing.T, expected uuid.UUID, execution models.FactoryWorkOrderExecution) {
	t.Helper()
	require.NotNil(t, execution.RunID)
	assert.Equal(t, expected, *execution.RunID)
}

func retryStageRun(t *testing.T, r *support.ResourceRegistry, f *stepQueueFixture, id uuid.UUID) (*pb.RetryFactoryStageRunResponse, error) {
	t.Helper()
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	return factoryactions.RetryFactoryStageRun(ctx, r.Organization.ID.String(), &pb.RetryFactoryStageRunRequest{
		FactoryId: f.factory.ID.String(), RunId: id.String(),
	}, func(bool, string) error { return nil })
}

func TestRetryStageRunKeepsTraversalAndAdvancesAfterPass(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1), nil, nil})
	order := f.createOpenWorkOrder(t, r, "Retry a step")
	dispatch, first := f.dispatchLine(t, order)
	retry := func(id uuid.UUID) (*pb.RetryFactoryStageRunResponse, error) {
		return retryStageRun(t, r, f, id)
	}
	_, err := retry(first.Run.ID)
	require.ErrorContains(t, err, "run is active")

	finishRun(t, first.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, first.Run.ID))
	blocker := f.createOpenWorkOrder(t, r, "Occupy the first step")
	_, blocking := f.dispatchLine(t, blocker)
	receipt, err := retry(first.Run.ID)
	require.NoError(t, err)
	require.Empty(t, receipt.RunId)
	require.NotEmpty(t, receipt.QueueItemId)
	require.Equal(t, first.Run.ID.String(), receipt.RetriedRunId)
	_, err = retry(first.Run.ID)
	require.ErrorContains(t, err, "queued as "+receipt.QueueItemId)

	finishRun(t, blocking.Run, models.CanvasRunResultFailed)
	admitted := advanceFactoryLine(t, r, blocking.Run.ID)
	require.Len(t, admitted, 1)
	require.Equal(t, receipt.QueueItemId, admitted[0].runID.String())
	firstRetry, err := models.FindCanvasRunInTransaction(db, admitted[0].workflowID, admitted[0].runID)
	require.NoError(t, err)
	_, err = retry(first.Run.ID)
	require.ErrorContains(t, err, firstRetry.ID.String())
	finishRun(t, firstRetry, models.CanvasRunResultPassed)
	next := advanceFactoryLine(t, r, firstRetry.ID)
	require.Len(t, next, 1)
	middle, err := models.FindCanvasRunInTransaction(db, next[0].workflowID, next[0].runID)
	require.NoError(t, err)
	_, err = retry(firstRetry.ID)
	require.ErrorContains(t, err, "Only failed task steps")
	middleAttempt, err := models.FindWorkOrderExecutionByRunID(db, middle.ID)
	require.NoError(t, err)
	require.Equal(t, models.FactoryWorkOrderExecutionStatusPending, middleAttempt.Status)
	require.Len(t, executionsForOrder(t, order.ID), 3)
	finishRun(t, middle, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, middle.ID))
	// Older traversals stored named steps before they stored the current stage.
	require.NotEmpty(t, dispatch.Steps[1].StageKey)
	require.NoError(t, db.Model(dispatch).UpdateColumn("current_stage_key", "").Error)

	receipt, err = retry(middle.ID)
	require.NoError(t, err)
	newID := uuid.MustParse(receipt.GetRunId())
	require.NotEqual(t, middle.ID, newID)
	middleRetry, err := models.FindCanvasRunInTransaction(db, middle.WorkflowID, newID)
	require.NoError(t, err)
	finishRun(t, middleRetry, models.CanvasRunResultPassed)
	next = advanceFactoryLine(t, r, middleRetry.ID)
	require.Len(t, next, 1)
	history := executionsForOrder(t, order.ID)
	require.Len(t, history, 5)
	for _, attempt := range history {
		require.Equal(t, dispatch.ID, attempt.LineDispatchID)
	}
	require.Equal(t, models.CanvasRunResultPassed, history[1].Result)
	assertExecutionRunID(t, firstRetry.ID, history[1])
	require.Equal(t, 2, history[4].StepIndex)
	assertExecutionRunID(t, next[0].runID, history[4])
}

func TestRetryStageRunLeavesBacklogTaskDraft(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{nil})
	order := f.createOpenWorkOrder(t, r, "Return a failed task to Backlog")
	_, first := f.dispatchLine(t, order)
	finishRun(t, first.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, first.Run.ID))
	_, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateDraft, Actor: &r.User})
	require.NoError(t, err)

	_, err = retryStageRun(t, r, f, first.Run.ID)
	require.ErrorContains(t, err, "task is not open")
	reloaded, err := f.factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.Equal(t, models.FactoryWorkOrderStateDraft, reloaded.State)
	require.Len(t, executionsForOrder(t, order.ID), 1)
}

func TestRetryStageRunFindsNewerAttemptInEditedLine(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{nil, nil})
	order := f.createOpenWorkOrder(t, r, "Retry a step after a line edit")
	_, first := f.dispatchLine(t, order)
	finishRun(t, first.Run, models.CanvasRunResultPassed)
	next := advanceFactoryLine(t, r, first.Run.ID)
	require.Len(t, next, 1)
	oldStep, err := models.FindCanvasRunInTransaction(db, next[0].workflowID, next[0].runID)
	require.NoError(t, err)
	finishRun(t, oldStep, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, oldStep.ID))

	// Remove the first phase so the same step moves from index 1 to index 0.
	stages := f.line.StagesValue()
	stages = append(stages[:1:1], stages[2:]...)
	steps, err := f.line.RemoveDeletedAutomationBindings(db, stages, nil)
	require.NoError(t, err)
	require.NoError(t, f.line.UpdateConfiguration(db, nil, steps, nil, stages))
	newDispatch, latest := f.dispatchLine(t, order)
	require.Equal(t, 0, latest.Execution.StepIndex)
	require.Equal(t, oldStep.WorkflowID, latest.Run.WorkflowID)
	_, err = retryStageRun(t, r, f, oldStep.ID)
	require.ErrorContains(t, err, latest.Run.ID.String())
	require.True(t, reloadDispatch(t, newDispatch.ID).IsActive())
	require.Len(t, executionsForOrder(t, order.ID), 3)
}

func TestRetryStageRunRejectsSupersededTraversal(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{nil, nil})
	order := f.createOpenWorkOrder(t, r, "Retry an old traversal")
	oldDispatch, first := f.dispatchLine(t, order)
	finishRun(t, first.Run, models.CanvasRunResultPassed)
	next := advanceFactoryLine(t, r, first.Run.ID)
	require.Len(t, next, 1)
	oldStep, err := models.FindCanvasRunInTransaction(db, next[0].workflowID, next[0].runID)
	require.NoError(t, err)
	finishRun(t, oldStep, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, oldStep.ID))

	newDispatch, latest := f.dispatchLine(t, order)
	finishRun(t, latest.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, latest.Run.ID))

	_, err = retryStageRun(t, r, f, oldStep.ID)
	require.ErrorContains(t, err, "newer traversal")
	require.False(t, reloadDispatch(t, oldDispatch.ID).IsActive())
	current, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	require.Equal(t, newDispatch.ID, current.ID)
	require.Len(t, executionsForOrder(t, order.ID), 3)
}

func TestRetryStageRunRejectsAnotherStageOfTraversal(t *testing.T) {
	for _, tc := range []struct {
		name           string
		legacy         bool
		noCurrentStage bool
		queued         bool
		finished       bool
	}{
		{name: "named stage"},
		{name: "named stage after later step passes", finished: true},
		{name: "named stages without a current key after a later step passes", noCurrentStage: true, finished: true},
		{name: "legacy step with a run", legacy: true},
		{name: "legacy step in the queue", legacy: true, queued: true},
		{name: "legacy step after later step passes", legacy: true, finished: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			var limit *int
			if tc.queued {
				limit = stepMaxParallelism(1)
			}
			f := setupStepQueueLine(t, r, []*int{nil, limit})
			useLegacySnapshot := func(dispatch *models.FactoryWorkOrderLineDispatch) {
				for i := range dispatch.Steps {
					dispatch.Steps[i].StageKey = ""
				}
				require.NoError(t, db.Model(dispatch).UpdateColumns(map[string]any{
					"steps": dispatch.Steps, "stages": "[]", "current_stage_key": "",
				}).Error)
			}
			order := f.createOpenWorkOrder(t, r, "Start a later stage after failure")
			dispatch, first := f.dispatchLine(t, order)
			if tc.legacy {
				useLegacySnapshot(dispatch)
			}
			finishRun(t, first.Run, models.CanvasRunResultFailed)
			require.Empty(t, advanceFactoryLine(t, r, first.Run.ID))

			if tc.queued {
				blocker := f.createOpenWorkOrder(t, r, "Occupy the later step slot")
				// Use the same legacy snapshot so the slot has the same stage key.
				blockingDispatch, blocking := f.dispatchLine(t, blocker)
				useLegacySnapshot(blockingDispatch)
				finishRun(t, blocking.Run, models.CanvasRunResultPassed)
				require.Len(t, advanceFactoryLine(t, r, blocking.Run.ID), 1)
			}
			_, _, err := factoryactions.DispatchWorkOrderOnLine(db, f.factory, order.ID, f.line, &r.User, 1, true, models.FactoryLineStartOptions{})
			require.NoError(t, err)
			if tc.finished {
				history := executionsForOrder(t, order.ID)
				require.Len(t, history, 2)
				require.Equal(t, 1, history[1].StepIndex)
				require.NotNil(t, history[1].RunID)
				laterRun, err := models.FindUnscopedCanvasRun(db, *history[1].RunID)
				require.NoError(t, err)
				finishRun(t, laterRun, models.CanvasRunResultPassed)
				require.Empty(t, advanceFactoryLine(t, r, laterRun.ID))
				if tc.noCurrentStage {
					require.NoError(t, db.Model(dispatch).UpdateColumn("current_stage_key", "").Error)
				}
				waiting := reloadDispatch(t, dispatch.ID)
				require.False(t, waiting.IsActive())
				history = executionsForOrder(t, order.ID)
				_, err = retryStageRun(t, r, f, first.Run.ID)
				require.ErrorContains(t, err, "no longer in this stage")
				require.Equal(t, history, executionsForOrder(t, order.ID))
				require.Equal(t, waiting, reloadDispatch(t, dispatch.ID))
				return
			}
			active := reloadDispatch(t, dispatch.ID)
			require.True(t, active.IsActive())
			history := executionsForOrder(t, order.ID)
			queued := queueItemForDispatch(t, dispatch.ID)
			if tc.queued {
				require.NotNil(t, queued)
				require.Equal(t, 1, queued.StepIndex)
			} else {
				require.Len(t, history, 2)
				require.Equal(t, 1, history[1].StepIndex)
				require.Equal(t, models.FactoryWorkOrderExecutionStatusPending, history[1].Status)
			}

			_, err = retryStageRun(t, r, f, first.Run.ID)
			require.ErrorContains(t, err, "another stage is active")
			require.Equal(t, history, executionsForOrder(t, order.ID))
			require.Equal(t, queued, queueItemForDispatch(t, dispatch.ID))
			require.Equal(t, active.CurrentStageKey, reloadDispatch(t, dispatch.ID).CurrentStageKey)
		})
	}
}

func TestRetryStageRunCanRecoverFromCancelledQueueItem(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})
	order := f.createOpenWorkOrder(t, r, "Reopen a task with a cancelled retry")
	dispatch, first := f.dispatchLine(t, order)
	// A captured Cursor choice makes the task retain cancelled queue items in its history.
	dispatch.Steps[0].CursorChoices = map[string]models.CursorChoice{"agent": {Model: "test-model"}}
	require.NoError(t, db.Model(dispatch).UpdateColumn("steps", dispatch.Steps).Error)
	finishRun(t, first.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, first.Run.ID))
	blocker := f.createOpenWorkOrder(t, r, "Occupy the retry slot")
	_, blocking := f.dispatchLine(t, blocker)
	receipt, err := retryStageRun(t, r, f, first.Run.ID)
	require.NoError(t, err)
	require.NotEmpty(t, receipt.GetQueueItemId())

	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateClosed,
		Result:  models.FactoryWorkOrderResultCompleted,
		Actor:   &r.User,
	})
	require.NoError(t, err)
	require.Nil(t, queueItemForDispatch(t, dispatch.ID))
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen, Actor: &r.User})
	require.NoError(t, err)
	finishRun(t, blocking.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, blocking.Run.ID))

	receipt, err = retryStageRun(t, r, f, first.Run.ID)
	require.NoError(t, err)
	require.NotEmpty(t, receipt.GetRunId())
	history := executionsForOrder(t, order.ID)
	require.Len(t, history, 3)
	require.Equal(t, models.CanvasRunResultCancelled, history[1].Result)
	require.Nil(t, history[1].RunID)
	assertExecutionRunID(t, uuid.MustParse(receipt.GetRunId()), history[2])
}

func TestRetryStageRunIgnoresLaterAttemptOnOlderTraversal(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{nil, nil})
	order := f.createOpenWorkOrder(t, r, "Retry the latest traversal")
	older, first := f.dispatchLine(t, order)
	finishRun(t, first.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, first.Run.ID))

	var latest *models.FactoryWorkOrderLineDispatch
	var second *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		latest, second, err = f.line.DispatchFrom(tx, order, 1)
		return err
	}))
	require.Equal(t, 1, second.Execution.StepIndex)
	finishRun(t, second.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, second.Run.ID))

	_, _, err := factoryactions.DispatchWorkOrderOnLine(db, f.factory, order.ID, f.line, &r.User, 1, true, models.FactoryLineStartOptions{})
	require.NoError(t, err)
	history := executionsForOrder(t, order.ID)
	require.Len(t, history, 3)
	require.Equal(t, older.ID, history[2].LineDispatchID)
	require.NotNil(t, history[2].RunID)
	_, err = retryStageRun(t, r, f, second.Run.ID)
	require.ErrorContains(t, err, "already has an active")

	olderRun, err := models.FindCanvasRunInTransaction(db, second.Run.WorkflowID, *history[2].RunID)
	require.NoError(t, err)
	finishRun(t, olderRun, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, olderRun.ID))

	receipt, err := retryStageRun(t, r, f, second.Run.ID)
	require.NoError(t, err)
	retried, err := models.FindWorkOrderExecutionByRunID(db, uuid.MustParse(receipt.GetRunId()))
	require.NoError(t, err)
	require.Equal(t, latest.ID, retried.LineDispatchID)
}

func TestRetryStageRunCanRecoverFromRejectedAdmission(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	f := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})
	connection := readyStepQueueOwner(t, f, r.User)
	blockerOwner := support.CreateUser(t, r, r.Organization.ID)
	readyStepQueueOwner(t, f, blockerOwner.ID)
	subscription := true
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	order := f.createOpenWorkOrder(t, r, "Retry after a rejected admission", r.User)
	dispatch, first := f.dispatchLine(t, order)
	finishRun(t, first.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, first.Run.ID))
	blocker := f.createOpenWorkOrder(t, r, "Occupy the retry slot", blockerOwner.ID)
	_, blocking := f.dispatchLine(t, blocker)
	receipt, err := retryStageRun(t, r, f, first.Run.ID)
	require.NoError(t, err)
	require.NotEmpty(t, receipt.QueueItemId)

	require.NoError(t, db.Model(connection).Update("status", models.CodexConnectionStatusDisconnected).Error)
	finishRun(t, blocking.Run, models.CanvasRunResultFailed)
	require.Empty(t, advanceFactoryLine(t, r, blocking.Run.ID))
	require.Nil(t, queueItemForDispatch(t, dispatch.ID))
	history := executionsForOrder(t, order.ID)
	require.Len(t, history, 2)
	require.Nil(t, history[1].RunID)
	require.Equal(t, models.CanvasRunResultFailed, history[1].Result)
	queuedID := receipt.GetQueueItemId()

	require.NoError(t, db.Model(connection).Update("status", models.CodexConnectionStatusReady).Error)
	receipt, err = retryStageRun(t, r, f, first.Run.ID)
	require.NoError(t, err)
	require.NotEmpty(t, receipt.RunId)
	history = executionsForOrder(t, order.ID)
	require.Len(t, history, 3)
	require.Nil(t, history[1].RunID)
	require.Equal(t, dispatch.ID, history[2].LineDispatchID)
	assertExecutionRunID(t, uuid.MustParse(receipt.RunId), history[2])

	// The rejected receipt stays failed after another retry starts on the same traversal.
	failed, err := factoryactions.DescribeFactoryStageRun(t.Context(), r.Organization.ID.String(), &pb.DescribeFactoryStageRunRequest{
		FactoryId: f.factory.ID.String(), RunId: queuedID, IncludeQueued: true, ExactRun: true,
	}, factoryactions.StageRunReadAccess{})
	require.NoError(t, err)
	require.Equal(t, first.Run.WorkflowID.String(), failed.GetQueuedAutomationId())
	require.Equal(t, "failed", failed.GetRun().GetStatus())
	require.Nil(t, failed.GetRun().GetRun())
}

func Test__StepQueue_DispatchQueuesWhenStepAtCapacity(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})

	first := fixture.createOpenWorkOrder(t, r, "First")
	second := fixture.createOpenWorkOrder(t, r, "Second")

	_, firstResult := fixture.dispatchLine(t, first)
	require.NotNil(t, firstResult.Run)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, firstResult.Execution.Status)

	secondDispatch, secondResult := fixture.dispatchLine(t, second)
	assert.Nil(t, secondResult.Run)
	assert.Nil(t, secondResult.Execution)
	require.NotNil(t, secondResult.QueueItem)
	assert.Equal(t, second.ID, secondResult.QueueItem.WorkOrderID)

	// A queued traversal stays active, holds a queue item, and has no
	// execution yet.
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, secondDispatch.State)
	item := queueItemForDispatch(t, secondDispatch.ID)
	require.NotNil(t, item)
	assert.Equal(t, 1, item.Position)
	assert.Empty(t, executionsForOrder(t, second.ID))

	// The queued decision is recorded as a work order event.
	var queuedEvents int64
	require.NoError(t, database.Conn().
		Model(&models.FactoryWorkOrderEvent{}).
		Where("work_order_id = ? AND type = ?", second.ID, factory.EventTypeLineStepExecutionQueued).
		Count(&queuedEvents).Error)
	assert.Equal(t, int64(1), queuedEvents)
}

func Test__StepQueue_TerminalRunAdmitsOldestQueuedWorkOrder(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})

	first := fixture.createOpenWorkOrder(t, r, "First")
	second := fixture.createOpenWorkOrder(t, r, "Second")
	third := fixture.createOpenWorkOrder(t, r, "Third")

	firstDispatch, firstResult := fixture.dispatchLine(t, first)
	require.NotNil(t, firstResult.Run)

	secondDispatch, secondResult := fixture.dispatchLine(t, second)
	require.NotNil(t, secondResult.QueueItem)

	thirdDispatch, thirdResult := fixture.dispatchLine(t, third)
	require.NotNil(t, thirdResult.QueueItem)

	// Queue positions follow enqueue order.
	secondItem := queueItemForDispatch(t, secondDispatch.ID)
	require.NotNil(t, secondItem)
	assert.Equal(t, 1, secondItem.Position)
	thirdItem := queueItemForDispatch(t, thirdDispatch.ID)
	require.NotNil(t, thirdItem)
	assert.Equal(t, 2, thirdItem.Position)

	// A failed run frees its slot the same way a passed run does.
	finishRun(t, firstResult.Run, models.CanvasRunResultFailed)
	pending := advanceFactoryLine(t, r, firstResult.Run.ID)
	require.Len(t, pending, 1)

	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloadDispatch(t, firstDispatch.ID).State)

	// Second was admitted: its queue item is gone, its own traversal now
	// has an execution.
	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))
	admitted := executionsForOrder(t, second.ID)
	require.Len(t, admitted, 1)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, admitted[0].Status)
	assert.Equal(t, secondDispatch.ID, admitted[0].LineDispatchID)
	assertExecutionRunID(t, pending[0].runID, admitted[0])

	// Third is still queued, now first in line: only one slot was freed.
	thirdItem = queueItemForDispatch(t, thirdDispatch.ID)
	require.NotNil(t, thirdItem)
	assert.Equal(t, 1, thirdItem.Position)
	assert.Empty(t, executionsForOrder(t, third.ID))
}

// Closing a work order that waits in a step's queue must abandon the
// traversal right away: no run exists that could ever finish it later, and
// a zombie active dispatch would block re-dispatch after a reopen.
func Test__StepQueue_CloseDropsQueuedWorkAndCancelsDispatch(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})

	first := fixture.createOpenWorkOrder(t, r, "First")
	second := fixture.createOpenWorkOrder(t, r, "Second")

	firstDispatch, firstResult := fixture.dispatchLine(t, first)
	require.NotNil(t, firstResult.Run)

	secondDispatch, secondResult := fixture.dispatchLine(t, second)
	require.NotNil(t, secondResult.QueueItem)

	_, err := second.Close(database.Conn(), models.FactoryWorkOrderResultRejected, &r.User)
	require.NoError(t, err)

	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))
	reloaded := reloadDispatch(t, secondDispatch.ID)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State)
	assert.Equal(t, models.CanvasRunResultCancelled, reloaded.Result)

	// The freed queue entry does not resurrect: when the first order's run
	// finishes, there is nothing left to admit.
	finishRun(t, firstResult.Run, models.CanvasRunResultPassed)
	pending := advanceFactoryLine(t, r, firstResult.Run.ID)
	assert.Empty(t, pending)
	assert.Empty(t, executionsForOrder(t, second.ID))
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloadDispatch(t, firstDispatch.ID).State)
}

// Safety net: a queue item whose order closed without going through the
// close path (which drops queued work) is skipped at admission — its
// traversal finishes as cancelled and the next open order is admitted.
func Test__StepQueue_ClosedWorkOrderIsSkippedAtAdmission(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})

	first := fixture.createOpenWorkOrder(t, r, "First")
	second := fixture.createOpenWorkOrder(t, r, "Second")
	third := fixture.createOpenWorkOrder(t, r, "Third")

	_, firstResult := fixture.dispatchLine(t, first)
	require.NotNil(t, firstResult.Run)

	secondDispatch, secondResult := fixture.dispatchLine(t, second)
	require.NotNil(t, secondResult.QueueItem)

	thirdDispatch, thirdResult := fixture.dispatchLine(t, third)
	require.NotNil(t, thirdResult.QueueItem)

	// Close the second order behind the FSM's back, so its queue item
	// survives until admission looks at it.
	require.NoError(t, database.Conn().
		Model(&models.FactoryWorkOrder{}).
		Where("id = ?", second.ID).
		Updates(map[string]any{"state": models.FactoryWorkOrderStateClosed, "result": models.FactoryWorkOrderResultRejected}).
		Error)

	finishRun(t, firstResult.Run, models.CanvasRunResultPassed)
	pending := advanceFactoryLine(t, r, firstResult.Run.ID)
	require.Len(t, pending, 1)

	// The closed order's queue item is dropped without an execution and
	// its traversal is abandoned...
	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))
	assert.Empty(t, executionsForOrder(t, second.ID))
	reloaded := reloadDispatch(t, secondDispatch.ID)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State)
	assert.Equal(t, models.CanvasRunResultCancelled, reloaded.Result)

	// ...and the next open order is admitted instead.
	assert.Nil(t, queueItemForDispatch(t, thirdDispatch.ID))
	admitted := executionsForOrder(t, third.ID)
	require.Len(t, admitted, 1)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, admitted[0].Status)
	assertExecutionRunID(t, pending[0].runID, admitted[0])
}

// A raised maxParallelism can leave free slots while dispatches wait in
// the step's queue. Newcomers must not take those slots ahead of queued
// work (the queue is FIFO), and the next finished run at the step must
// admit as many queued dispatches as capacity allows, not just one.
func Test__StepQueue_RaisedCapacityKeepsFifoOrder(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})

	first := fixture.createOpenWorkOrder(t, r, "First")
	second := fixture.createOpenWorkOrder(t, r, "Second")
	third := fixture.createOpenWorkOrder(t, r, "Third")

	_, firstResult := fixture.dispatchLine(t, first)
	require.NotNil(t, firstResult.Run)

	secondDispatch, secondResult := fixture.dispatchLine(t, second)
	require.NotNil(t, secondResult.QueueItem)

	// Raise the step's capacity while First runs and Second waits.
	steps := []models.FactoryLineStep(fixture.line.Steps)
	steps[0].MaxParallelism = stepMaxParallelism(2)
	require.NoError(t, fixture.line.Update(database.Conn(), nil, steps, nil))

	// The free slot must not let Third jump ahead of Second.
	thirdDispatch, thirdResult := fixture.dispatchLine(t, third)
	assert.Nil(t, thirdResult.Run)
	require.NotNil(t, thirdResult.QueueItem)

	secondItem := queueItemForDispatch(t, secondDispatch.ID)
	require.NotNil(t, secondItem)
	assert.Equal(t, 1, secondItem.Position)
	thirdItem := queueItemForDispatch(t, thirdDispatch.ID)
	require.NotNil(t, thirdItem)
	assert.Equal(t, 2, thirdItem.Position)

	// First finishes: both free slots fill from the queue, oldest first.
	finishRun(t, firstResult.Run, models.CanvasRunResultPassed)
	pending, updates := advanceFactoryLineWithUpdates(t, r, firstResult.Run.ID)
	require.Len(t, pending, 2)

	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))
	assert.Nil(t, queueItemForDispatch(t, thirdDispatch.ID))

	secondExecutions := executionsForOrder(t, second.ID)
	require.Len(t, secondExecutions, 1)
	assertExecutionRunID(t, pending[0].runID, secondExecutions[0])

	thirdExecutions := executionsForOrder(t, third.ID)
	require.Len(t, thirdExecutions, 1)
	assertExecutionRunID(t, pending[1].runID, thirdExecutions[0])

	// Each admitted order is reported for a websocket update after commit.
	require.Len(t, updates, 2)
	assert.Equal(t, second.ID, updates[0].orderID)
	assert.Equal(t, third.ID, updates[1].orderID)
}

func Test__StepQueue_AdvancementQueuesWhenNextStepAtCapacity(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(2), stepMaxParallelism(1)})

	first := fixture.createOpenWorkOrder(t, r, "First")
	second := fixture.createOpenWorkOrder(t, r, "Second")

	// Both orders start step one (capacity 2).
	firstDispatch, firstStepOne := fixture.dispatchLine(t, first)
	require.NotNil(t, firstStepOne.Run)
	secondDispatch, secondStepOne := fixture.dispatchLine(t, second)
	require.NotNil(t, secondStepOne.Run)

	// First order passes step one and takes the single step-two slot.
	finishRun(t, firstStepOne.Run, models.CanvasRunResultPassed)
	firstPending := advanceFactoryLine(t, r, firstStepOne.Run.ID)
	require.Len(t, firstPending, 1)

	// Second order passes step one; step two is full, so its traversal
	// queues there and stays active.
	finishRun(t, secondStepOne.Run, models.CanvasRunResultPassed)
	secondPending := advanceFactoryLine(t, r, secondStepOne.Run.ID)
	assert.Empty(t, secondPending)

	queued := queueItemForDispatch(t, secondDispatch.ID)
	require.NotNil(t, queued)
	assert.Equal(t, 1, queued.StepIndex)
	assert.Equal(t, 1, queued.Position)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, reloadDispatch(t, secondDispatch.ID).State)

	// When the first order's step-two run finishes, the second is admitted
	// into its own traversal at the queued step.
	var firstStepTwoRun models.CanvasRun
	require.NoError(t, database.Conn().Where("id = ?", firstPending[0].runID).First(&firstStepTwoRun).Error)
	finishRun(t, &firstStepTwoRun, models.CanvasRunResultPassed)
	thirdPending := advanceFactoryLine(t, r, firstStepTwoRun.ID)
	require.Len(t, thirdPending, 1)

	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloadDispatch(t, firstDispatch.ID).State)
	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))

	var admitted models.FactoryWorkOrderExecution
	require.NoError(t, database.Conn().
		Where("work_order_id = ? AND step_index = 1", second.ID).
		First(&admitted).Error)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, admitted.Status)
	assert.Equal(t, secondDispatch.ID, admitted.LineDispatchID)
	assertExecutionRunID(t, thirdPending[0].runID, admitted)
}

func readyStepQueueOwner(t *testing.T, fixture *stepQueueFixture, ownerID uuid.UUID) *models.FactoryCodexConnection {
	t.Helper()
	db := database.DB(t.Context())
	connection, err := models.CreateCodexConnection(db, fixture.factory.OrganizationID, ownerID, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle"),
	}).Error)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "stage-model"}}, time.Now()))
	return connection
}

func Test__StepQueue_InvalidOwnerFailsAttemptAndAdmitsNextTask(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})
	readyStepQueueOwner(t, fixture, r.User)
	rejectedOwner := support.CreateUser(t, r, r.Organization.ID)
	rejectedConnection := readyStepQueueOwner(t, fixture, rejectedOwner.ID)
	subscription := true
	require.NoError(t, fixture.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))

	first := fixture.createOpenWorkOrder(t, r, "Completing task", r.User)
	second := fixture.createOpenWorkOrder(t, r, "Rejected task", rejectedOwner.ID)
	third := fixture.createOpenWorkOrder(t, r, "Eligible task", r.User)
	firstDispatch, firstResult := fixture.dispatchLine(t, first)
	secondDispatch, _ := fixture.dispatchLine(t, second)
	thirdDispatch, _ := fixture.dispatchLine(t, third)
	require.NoError(t, db.Model(rejectedConnection).Update("status", models.CodexConnectionStatusDisconnected).Error)

	finishRun(t, firstResult.Run, models.CanvasRunResultPassed)
	pending, updates := advanceFactoryLineWithUpdates(t, r, firstResult.Run.ID)
	require.Len(t, pending, 1)
	assert.Equal(t, models.CanvasRunResultPassed, reloadDispatch(t, firstDispatch.ID).Result)
	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))
	rejected := executionsForOrder(t, second.ID)
	require.Len(t, rejected, 1)
	assert.Nil(t, rejected[0].RunID)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusFinished, rejected[0].Status)
	assert.Equal(t, models.CanvasRunResultFailed, rejected[0].Result)
	assert.NotNil(t, rejected[0].FinishedAt)
	assert.Equal(t, models.CanvasRunResultFailed, reloadDispatch(t, secondDispatch.ID).Result)
	stored, err := fixture.factory.FindWorkOrder(db, second.ID)
	require.NoError(t, err)
	assert.True(t, stored.IsOpen())
	notes, err := stored.StatusNotes()
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, models.ErrSubscriptionOwnerInvalid.Error(), notes[0].Body)
	assert.Nil(t, queueItemForDispatch(t, thirdDispatch.ID))
	admitted := executionsForOrder(t, third.ID)
	require.Len(t, admitted, 1)
	assertExecutionRunID(t, pending[0].runID, admitted[0])
	require.Len(t, updates, 2)
	assert.Equal(t, second.ID, updates[0].orderID)
	assert.Equal(t, third.ID, updates[1].orderID)
}

func Test__StepQueue_InvalidNextStagePreservesCompletionAndAllowsCorrection(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1), stepMaxParallelism(1)})
	connection := readyStepQueueOwner(t, fixture, r.User)
	subscription := true
	require.NoError(t, fixture.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	order := fixture.createOpenWorkOrder(t, r, "Stage model changed", r.User)
	version, err := models.FindLiveCanvasVersionInTransaction(db, fixture.line.Steps[1].AppID)
	require.NoError(t, err)
	version.Nodes = append(version.Nodes, models.Node{
		ID: "agent", Type: models.NodeTypeComponent, Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerCodex"}},
		Configuration: map[string]any{"credentials": map[string]any{"source": "subscription"}, "model": "stage-model"},
	})
	require.NoError(t, db.Save(version).Error)
	dispatch, first := fixture.dispatchLine(t, order)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "other-model"}}, time.Now()))

	finishRun(t, first.Run, models.CanvasRunResultPassed)
	pending, updates := advanceFactoryLineWithUpdates(t, r, first.Run.ID)
	assert.Empty(t, pending)
	require.Len(t, updates, 1)
	assert.Equal(t, order.ID, updates[0].orderID)
	executions := executionsForOrder(t, order.ID)
	require.Len(t, executions, 2)
	assert.Equal(t, models.CanvasRunResultPassed, executions[0].Result)
	assert.Equal(t, models.CanvasRunResultFailed, executions[1].Result)
	assert.Nil(t, executions[1].RunID)
	assert.Equal(t, models.CanvasRunResultFailed, reloadDispatch(t, dispatch.ID).Result)
	stored, err := fixture.factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	notes, err := stored.StatusNotes()
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, models.SubscriptionModelUnavailableError("stage-model").Error(), notes[0].Body)

	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "stage-model"}}, time.Now()))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		result, _, err := stored.RetryLineStep(tx, fixture.line, 1)
		if err != nil {
			return err
		}
		require.NotNil(t, result.Run)
		return nil
	}))
	stored, err = fixture.factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	notes, err = stored.StatusNotes()
	require.NoError(t, err)
	assert.Empty(t, notes)
}

func Test__StepQueue_TemporaryOwnerLockRollsBackThenRetries(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	fixture := setupStepQueueLine(t, r, []*int{stepMaxParallelism(1)})
	readyStepQueueOwner(t, fixture, r.User)
	subscription := true
	require.NoError(t, fixture.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	first := fixture.createOpenWorkOrder(t, r, "Completing task", r.User)
	second := fixture.createOpenWorkOrder(t, r, "Locked task", r.User)
	_, firstResult := fixture.dispatchLine(t, first)
	secondDispatch, _ := fixture.dispatchLine(t, second)
	finishRun(t, firstResult.Run, models.CanvasRunResultPassed)
	locked := db.Begin()
	require.NoError(t, locked.Error)
	t.Cleanup(func() { locked.Rollback() })
	var lockedOrder models.FactoryWorkOrder
	require.NoError(t, locked.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedOrder, "id = ?", second.ID).Error)
	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	err := db.Transaction(func(tx *gorm.DB) error {
		_, _, err := finalizer.executeNextFactoryLineStep(tx, firstResult.Run.ID)
		return err
	})
	var busy *models.CodexConnectionBusyError
	require.ErrorAs(t, err, &busy)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, executionsForOrder(t, first.ID)[0].Status)
	assert.NotNil(t, queueItemForDispatch(t, secondDispatch.ID))
	assert.Empty(t, executionsForOrder(t, second.ID))
	require.NoError(t, locked.Rollback().Error)
	pending := advanceFactoryLine(t, r, firstResult.Run.ID)
	require.Len(t, pending, 1)
	assert.Nil(t, queueItemForDispatch(t, secondDispatch.ID))
	assert.Equal(t, models.CanvasRunResultPassed, executionsForOrder(t, first.ID)[0].Result)
}
