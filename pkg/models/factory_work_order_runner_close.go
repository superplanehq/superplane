package models

import (
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrFactoryTaskCloseInactive = errors.New("calling task execution is inactive")

// CloseFromExecution rechecks the signed caller before changing the task.
// The caller owns the transaction and publishes only after commit.
func (o *FactoryWorkOrder) CloseFromExecution(tx *gorm.DB, caller CanvasNodeExecution, result string) (bool, error) {
	// Bound downstream cleanup locks if concurrent admission changes the set.
	if err := tx.Exec("SET LOCAL lock_timeout = '1s'").Error; err != nil {
		return false, err
	}
	// Finalizers own runs before admission and task locks. Fail fast rather
	// than wait on another run while holding locks needed by its finalizer.
	if err := o.lockRunnerCloseRuns(tx, caller.RunID); err != nil {
		return false, err
	}
	var run CanvasRun
	if err := tx.Where("id = ?", caller.RunID).First(&run).Error; err != nil {
		return false, err
	}
	var execution CanvasNodeExecution
	lock := clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}
	if err := tx.Clauses(lock).Where("id = ?", caller.ID).First(&execution).Error; err != nil {
		return false, err
	}
	if run.WorkflowID != caller.WorkflowID || run.State != CanvasRunStateStarted ||
		execution.WorkflowID != caller.WorkflowID || execution.RunID != caller.RunID ||
		execution.NodeID != caller.NodeID || execution.State != CanvasNodeExecutionStateStarted {
		return false, ErrFactoryTaskCloseInactive
	}
	var canvas Canvas
	if err := tx.Where("id = ? AND organization_id = ? AND factory_id = ?", caller.WorkflowID, o.OrganizationID, o.FactoryID).First(&canvas).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, ErrFactoryTaskCloseInactive
		}
		return false, err
	}
	// Queue cleanup takes admission locks. Take them before the task, too.
	var lineIDs []uuid.UUID
	if err := tx.Model(&FactoryWorkOrderQueueItem{}).Where("work_order_id = ?", o.ID).Distinct().Order("line_id").Pluck("line_id", &lineIDs).Error; err != nil {
		return false, err
	}
	var lines []FactoryLine
	if len(lineIDs) > 0 {
		if err := tx.Clauses(lock).Where("id IN ?", lineIDs).Order("id").Find(&lines).Error; err != nil {
			return false, err
		}
	}
	if err := tx.Clauses(lock).Where("id = ? AND organization_id = ? AND factory_id = ?", o.ID, o.OrganizationID, o.FactoryID).First(o).Error; err != nil {
		return false, err
	}
	if o.State == FactoryWorkOrderStateClosed {
		return false, ErrFactoryWorkOrderInvalidState
	}
	// Admission may have added runs before the task lock. Lock the refreshed
	// set without waiting before UpdateStatus can cancel any replacement.
	if err := o.lockRunnerCloseRuns(tx, caller.RunID); err != nil {
		return false, err
	}
	return o.UpdateStatus(tx, FactoryWorkOrderStatusUpdate{
		ToState: FactoryWorkOrderStateClosed, Result: result,
		Run: &factory.RunRef{ID: caller.RunID}, App: &factory.AppRef{ID: caller.WorkflowID}, SkipSame: true,
	})
}

func (o *FactoryWorkOrder) lockRunnerCloseRuns(tx *gorm.DB, callerID uuid.UUID) error {
	runs, err := o.ListRuns(tx)
	if err != nil {
		return err
	}
	associated := slices.ContainsFunc(runs, func(run CanvasRun) bool { return run.ID == callerID })
	// Shared creator runs are excluded from cancellation, not authorization.
	if !associated && (o.SourceRunID == nil || *o.SourceRunID != callerID) {
		return ErrFactoryTaskCloseInactive
	}
	ids := make([]uuid.UUID, 0, len(runs)+1)
	if !associated {
		ids = append(ids, callerID)
	}
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	var locked []CanvasRun
	return tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id IN ?", ids).Order("id").Find(&locked).Error
}
