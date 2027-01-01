package models

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrFactoryTaskMoveInvalid = errors.New("invalid task stage movement")
var ErrFactoryTaskMoveStale = errors.New("calling run no longer owns the current stage")
var ErrFactoryTaskNotWaiting = errors.New("task is not waiting in this stage")

type FactoryTaskMoveResult struct {
	FromStage     string
	Stage         string
	Changed       bool
	Started       []*FactoryLineStepResult
	Cancellations []*RunCancellationResult
	EnteredStages []string
}

// FactoryTaskMoveTo is the destination of a move: a stage key or name, or the
// next or previous stage in the recorded line order.
type FactoryTaskMoveTo struct {
	Stage    string
	Next     bool
	Previous bool
}

// MoveFromRun replaces open stage work on the calling run's traversal. The
// caller owns the transaction and publishes its outcomes after commit.
func (o *FactoryWorkOrder) MoveFromRun(tx *gorm.DB, runID uuid.UUID, to FactoryTaskMoveTo) (*FactoryTaskMoveResult, error) {
	execution, err := FindWorkOrderExecutionForRun(tx, runID)
	if err != nil {
		return nil, err
	}
	if execution.WorkOrderID != o.ID {
		return nil, ErrFactoryTaskMoveStale
	}

	// Finalizers lock runs before admission. Do not wait on a run whose
	// finalizer could be waiting for our traversal or task lock.
	runs, err := o.ListRuns(tx)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	var lockedRuns []CanvasRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id IN ?", ids).Order("id").Find(&lockedRuns).Error; err != nil {
		return nil, err
	}
	if _, err := lockFactoryLineForStepAdmission(tx, execution.LineID); err != nil {
		return nil, err
	}
	dispatch, err := LockWorkOrderLineDispatch(tx, execution.LineDispatchID)
	if err != nil {
		return nil, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", o.ID).First(o).Error; err != nil {
		return nil, err
	}
	execution, err = FindWorkOrderExecutionForRun(tx, runID)
	if err != nil {
		return nil, err
	}
	if !o.IsOpen() || !dispatch.IsActive() || execution.Status == FactoryWorkOrderExecutionStatusFinished || dispatch.CurrentStageKey != dispatch.StepStageKey(execution.StepIndex) {
		return nil, ErrFactoryTaskMoveStale
	}
	caller, err := FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return nil, err
	}
	if caller.State == CanvasRunStateFinished || caller.State == CanvasRunStateCancelling {
		return nil, ErrFactoryTaskMoveStale
	}
	stage, found := dispatch.moveDestination(to)
	if !found {
		return nil, fmt.Errorf("%w: destination stage not found", ErrFactoryTaskMoveInvalid)
	}
	result := &FactoryTaskMoveResult{FromStage: dispatch.CurrentStageKey, Stage: stage.Key}
	if stage.Key == dispatch.CurrentStageKey {
		return result, nil
	}
	if stage.Kind != FactoryLineStageBacklog && stage.Kind != FactoryLineStageDone {
		if err := o.RequireExecutionOwner(tx, true); err != nil {
			return nil, err
		}
	}

	// Settle executions even for the calling run. It may finish its response,
	// but it permanently loses authority to advance or move this traversal.
	var openExecutions []FactoryWorkOrderExecution
	if err := tx.Where("line_dispatch_id = ? AND status IN ?", dispatch.ID, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).Find(&openExecutions).Error; err != nil {
		return nil, err
	}
	for _, superseded := range openExecutions {
		if superseded.RunID == nil || (execution.RunID != nil && *superseded.RunID == *execution.RunID) {
			continue
		}
		run, err := FindUnscopedCanvasRun(tx, *superseded.RunID)
		if err != nil {
			return nil, err
		}
		cancelled, err := run.RequestCancellation(tx, nil)
		if err != nil {
			return nil, err
		}
		result.Cancellations = append(result.Cancellations, cancelled)
	}
	released, err := dispatch.releaseOpenWorkFrom(tx, 0)
	if err != nil {
		return nil, err
	}
	result.Started = released
	if err := o.enterMoveDestination(tx, dispatch, stage, runID, nil, result); err != nil {
		return nil, err
	}
	return result, nil
}

// MoveWaitingFromRun moves a task that waits in stageKey after its stage
// work passed. Runs with no task, such as webhook runs, use it. They can
// move only tasks that wait in their own stage.
func (o *FactoryWorkOrder) MoveWaitingFromRun(tx *gorm.DB, runID uuid.UUID, stageKey string, to FactoryTaskMoveTo) (*FactoryTaskMoveResult, error) {
	if err := lockRunningCaller(tx, runID); err != nil {
		return nil, err
	}
	dispatch, err := o.lockWaitingLineDispatch(tx, stageKey)
	if err != nil {
		return nil, err
	}
	stage, found := dispatch.moveDestination(to)
	if !found {
		return nil, fmt.Errorf("%w: destination stage not found", ErrFactoryTaskMoveInvalid)
	}
	result := &FactoryTaskMoveResult{FromStage: dispatch.CurrentStageKey, Stage: stage.Key}
	if stage.Key == dispatch.CurrentStageKey {
		return result, nil
	}
	if stage.Kind != FactoryLineStageBacklog && stage.Kind != FactoryLineStageDone {
		if err := o.RequireExecutionOwner(tx, true); err != nil {
			return nil, err
		}
	}
	if err := dispatch.Reactivate(tx); err != nil {
		return nil, err
	}
	if err := o.enterMoveDestination(tx, dispatch, stage, runID, nil, result); err != nil {
		return nil, err
	}
	return result, nil
}

// LatestLineDispatch returns the newest line traversal of the task. Its
// current stage is the stage that shows the task on an open task.
func (o *FactoryWorkOrder) LatestLineDispatch(tx *gorm.DB) (*FactoryWorkOrderLineDispatch, error) {
	var latest FactoryWorkOrderLineDispatch
	if err := tx.Where("work_order_id = ?", o.ID).Order("created_at DESC").Order("id DESC").First(&latest).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderLineDispatchNotFound
		}
		return nil, err
	}
	return &latest, nil
}

func (d *FactoryWorkOrderLineDispatch) moveDestination(to FactoryTaskMoveTo) (FactoryLineStage, bool) {
	switch {
	case to.Next:
		return d.NextStageAfter(d.CurrentStageKey)
	case to.Previous:
		return d.PreviousStageBefore(d.CurrentStageKey)
	default:
		return d.StageByKeyOrName(to.Stage)
	}
}

// lockRunningCaller locks the calling run before the line and the task, as
// finalizers do. A run that finished or is being cancelled loses authority.
func lockRunningCaller(tx *gorm.DB, runID uuid.UUID) error {
	var caller CanvasRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", runID).First(&caller).Error; err != nil {
		return err
	}
	if caller.State == CanvasRunStateFinished || caller.State == CanvasRunStateCancelling {
		return ErrFactoryTaskMoveStale
	}
	return nil
}

// lockWaitingLineDispatch locks the task and its latest line traversal. It
// returns ErrFactoryTaskNotWaiting unless the task waits in stageKey with no
// open stage work.
func (o *FactoryWorkOrder) lockWaitingLineDispatch(tx *gorm.DB, stageKey string) (*FactoryWorkOrderLineDispatch, error) {
	latest, err := o.LatestLineDispatch(tx)
	if errors.Is(err, ErrFactoryWorkOrderLineDispatchNotFound) {
		return nil, ErrFactoryTaskNotWaiting
	}
	if err != nil {
		return nil, err
	}
	if _, err := lockFactoryLineForStepAdmission(tx, latest.LineID); err != nil {
		return nil, err
	}
	dispatch, err := LockWorkOrderLineDispatch(tx, latest.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", o.ID).First(o).Error; err != nil {
		return nil, err
	}
	if !o.IsOpen() || dispatch.State != FactoryWorkOrderLineDispatchStateFinished || dispatch.Result != CanvasRunResultPassed || dispatch.CurrentStageKey != stageKey {
		return nil, ErrFactoryTaskNotWaiting
	}
	// A restart can add a newer traversal before the locks above.
	current, err := o.LatestLineDispatch(tx)
	if err != nil {
		return nil, err
	}
	if current.ID != dispatch.ID {
		return nil, ErrFactoryTaskNotWaiting
	}
	open, err := dispatch.HasOpenWork(tx)
	if err != nil {
		return nil, err
	}
	if open {
		return nil, ErrFactoryTaskNotWaiting
	}
	return dispatch, nil
}

// enterMoveDestination enters stage and follows empty stages and auto
// advance, like the finalizer does after a stage passes.
func (o *FactoryWorkOrder) enterMoveDestination(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, stage FactoryLineStage, runID uuid.UUID, actor *uuid.UUID, result *FactoryTaskMoveResult) error {
	for {
		if err := dispatch.EnterStage(tx, stage.Key); err != nil {
			return err
		}
		result.EnteredStages = append(result.EnteredStages, stage.Key)
		if stage.Kind == FactoryLineStageBacklog || stage.Kind == FactoryLineStageDone {
			state, outcome := FactoryWorkOrderStateDraft, CanvasRunResultCancelled
			if stage.Kind == FactoryLineStageDone {
				state, outcome = FactoryWorkOrderStateClosed, CanvasRunResultPassed
			}
			if err := dispatch.Finish(tx, outcome); err != nil {
				return err
			}
			update := FactoryWorkOrderStatusUpdate{ToState: state, Result: FactoryWorkOrderResultCompleted, Actor: actor, OnRunsCancelled: func(stops []*RunCancellationResult) { result.Cancellations = append(result.Cancellations, stops...) }}
			if runID != uuid.Nil {
				update.Run = &factory.RunRef{ID: runID}
			}
			_, err := o.UpdateStatus(tx, update)
			if err != nil {
				return err
			}
			break
		}
		if index, ok := dispatch.FirstStepIndexForStage(stage.Key); ok {
			var subscriptions lineDispatchSubscriptions
			for _, step := range dispatch.Steps {
				if step.StageKey != stage.Key {
					continue
				}
				if err := subscriptions.validateStep(tx, o, step, dispatch); err != nil {
					return err
				}
			}
			started, err := dispatch.startStage(tx, o, index, &subscriptions)
			if err != nil {
				return err
			}
			result.Started = append(result.Started, started...)
			break
		}
		if !stage.AutoAdvanceEnabled() {
			if err := dispatch.Finish(tx, CanvasRunResultPassed); err != nil {
				return err
			}
			break
		}
		successor, ok := dispatch.NextStageAfter(stage.Key)
		if !ok {
			if err := dispatch.Finish(tx, CanvasRunResultPassed); err != nil {
				return err
			}
			break
		}
		stage = successor
	}
	result.Stage = dispatch.CurrentStageKey
	result.Changed = true
	return nil
}

// MoveToStage moves the task to stageKey and starts that stage's work.
// The lock order matches MoveFromRun. The caller is the task chat, not a run.
func (o *FactoryWorkOrder) MoveToStage(tx *gorm.DB, stageKey string, actor *uuid.UUID) (*FactoryTaskMoveResult, error) {
	if err := o.TaskChatActionsAllowed(tx); err != nil {
		return nil, err
	}
	line, dispatch, err := o.placementLine(tx)
	if err != nil {
		return nil, err
	}
	if line == nil {
		return nil, fmt.Errorf("%w: destination stage not found", ErrFactoryTaskMoveInvalid)
	}
	_, stages, err := placementPlan(tx, line, dispatch)
	if err != nil {
		return nil, err
	}
	stage, found := stageByKey(stages, stageKey)
	if !found {
		return nil, fmt.Errorf("%w: destination stage not found", ErrFactoryTaskMoveInvalid)
	}
	if dispatch == nil {
		steps, planStages, err := placementPlan(tx, line, nil)
		if err != nil {
			return nil, err
		}
		from := placementCurrentStage(o, nil, planStages)
		created, err := createPlacementDispatch(tx, line, o, steps, planStages, stage.Key)
		if err != nil {
			return nil, err
		}
		result := &FactoryTaskMoveResult{FromStage: from, Stage: stage.Key}
		if err := o.promoteDraftForWorkingStage(tx, stage, actor); err != nil {
			return nil, err
		}
		if err := o.enterMoveDestination(tx, created, stage, uuid.Nil, actor, result); err != nil {
			return nil, err
		}
		return result, nil
	}
	return o.moveExistingDispatch(tx, dispatch, stage, actor)
}

func (o *FactoryWorkOrder) promoteDraftForWorkingStage(tx *gorm.DB, stage FactoryLineStage, actor *uuid.UUID) error {
	if stage.Kind == FactoryLineStageBacklog || stage.Kind == FactoryLineStageDone {
		return nil
	}
	return o.TransitionOnDispatch(tx, actor)
}

func (o *FactoryWorkOrder) moveExistingDispatch(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, stage FactoryLineStage, actor *uuid.UUID) (*FactoryTaskMoveResult, error) {
	runs, err := o.ListRuns(tx)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	if len(ids) > 0 {
		var locked []CanvasRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id IN ?", ids).Order("id").Find(&locked).Error; err != nil {
			return nil, err
		}
	}
	if _, err := lockFactoryLineForStepAdmission(tx, dispatch.LineID); err != nil {
		return nil, err
	}
	dispatch, err = LockWorkOrderLineDispatch(tx, dispatch.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", o.ID).First(o).Error; err != nil {
		return nil, err
	}
	result := &FactoryTaskMoveResult{FromStage: dispatch.CurrentStageKey, Stage: stage.Key}
	if stage.Key == dispatch.CurrentStageKey {
		return result, nil
	}
	if stage.Kind != FactoryLineStageBacklog && stage.Kind != FactoryLineStageDone {
		if err := o.RequireExecutionOwner(tx, true); err != nil {
			return nil, err
		}
	}
	var openExecutions []FactoryWorkOrderExecution
	if err := tx.Where("line_dispatch_id = ? AND status IN ?", dispatch.ID, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).Find(&openExecutions).Error; err != nil {
		return nil, err
	}
	for _, superseded := range openExecutions {
		if superseded.RunID == nil {
			continue
		}
		run, err := FindUnscopedCanvasRun(tx, *superseded.RunID)
		if err != nil {
			return nil, err
		}
		cancelled, err := run.RequestCancellation(tx, actor)
		if err != nil {
			return nil, err
		}
		result.Cancellations = append(result.Cancellations, cancelled)
	}
	appRuns, err := o.cancelStageAppRuns(tx, dispatch, actor)
	if err != nil {
		return nil, err
	}
	result.Cancellations = append(result.Cancellations, appRuns...)
	released, err := dispatch.releaseOpenWorkFrom(tx, 0)
	if err != nil {
		return nil, err
	}
	result.Started = released
	if err := o.promoteDraftForWorkingStage(tx, stage, actor); err != nil {
		return nil, err
	}
	if err := dispatch.Reactivate(tx); err != nil {
		return nil, err
	}
	if err := o.enterMoveDestination(tx, dispatch, stage, uuid.Nil, actor, result); err != nil {
		return nil, err
	}
	return result, nil
}
