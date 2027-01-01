package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FactoryWorkOrderRefinementRun links one refinement run to its task.
// A planning session keeps only its current run. This table keeps every run,
// so earlier runs stay in the task history after a new chat message.
type FactoryWorkOrderRefinementRun struct {
	RunID       uuid.UUID `gorm:"primaryKey"`
	WorkOrderID uuid.UUID
	CreatedAt   time.Time
}

func (FactoryWorkOrderRefinementRun) TableName() string {
	return "factory_work_order_refinement_runs"
}

// RecordRefinementRun saves the durable link between a refinement run and the
// task. It is safe to call again for the same run.
func (o *FactoryWorkOrder) RecordRefinementRun(tx *gorm.DB, runID uuid.UUID) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&FactoryWorkOrderRefinementRun{
		RunID:       runID,
		WorkOrderID: o.ID,
		CreatedAt:   time.Now(),
	}).Error
}

// FindRefinementWorkOrder returns the task linked to a planning run.
func FindRefinementWorkOrder(tx *gorm.DB, runID uuid.UUID) (*FactoryWorkOrder, error) {
	var link FactoryWorkOrderRefinementRun
	err := tx.Where("run_id = ?", runID).First(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrFactoryWorkOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	var order FactoryWorkOrder
	err = tx.Where("id = ?", link.WorkOrderID).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrFactoryWorkOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	return &order, nil
}

// IsTaskPlanningRun distinguishes Planning from other linked column runs.
func IsTaskPlanningRun(tx *gorm.DB, workOrderID, runID uuid.UUID) (bool, error) {
	order, err := FindRefinementWorkOrder(tx, runID)
	if errors.Is(err, ErrFactoryWorkOrderNotFound) {
		return false, nil
	}
	if err != nil || order.ID != workOrderID {
		return false, err
	}
	run, err := FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return false, err
	}
	return isBacklogPlanningRun(tx, run)
}

func isBacklogPlanningRun(tx *gorm.DB, run *CanvasRun) (bool, error) {
	if run.NodeID != FactoryAppBacklogTriggerID {
		return false, nil
	}
	version, err := FindCanvasVersionInTransaction(tx, run.WorkflowID, run.VersionID)
	return err == nil && IsBacklogFactoryApp(version.Nodes, version.Edges), err
}

func (o *FactoryWorkOrder) unfinishedPlanningRuns(tx *gorm.DB) ([]CanvasRun, error) {
	var candidates []CanvasRun
	err := tx.Model(&CanvasRun{}).Select("workflow_runs.*").
		Joins("JOIN factory_work_order_refinement_runs ref ON ref.run_id = workflow_runs.id").
		Where("ref.work_order_id = ? AND workflow_runs.node_id = ? AND workflow_runs.state <> ?", o.ID, FactoryAppBacklogTriggerID, CanvasRunStateFinished).
		Order("workflow_runs.id").Find(&candidates).Error
	if err != nil {
		return nil, err
	}
	var runs []CanvasRun
	for _, run := range candidates {
		planning, err := isBacklogPlanningRun(tx, &run)
		if err != nil {
			return nil, err
		}
		if planning {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// LatestPlanningRun returns the newest Planning run of the task, or nil.
func (o *FactoryWorkOrder) LatestPlanningRun(tx *gorm.DB) (*CanvasRun, error) {
	var candidates []CanvasRun
	err := tx.Model(&CanvasRun{}).Select("workflow_runs.*").
		Joins("JOIN factory_work_order_refinement_runs ref ON ref.run_id = workflow_runs.id").
		Where("ref.work_order_id = ? AND workflow_runs.node_id = ?", o.ID, FactoryAppBacklogTriggerID).
		Order("workflow_runs.created_at DESC, workflow_runs.id DESC").Find(&candidates).Error
	if err != nil {
		return nil, err
	}
	for i := range candidates {
		planning, err := isBacklogPlanningRun(tx, &candidates[i])
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if planning {
			return &candidates[i], nil
		}
	}
	return nil, nil
}

// LockUnfinishedPlanningRuns waits for a finalizer that ends a Planning run.
// It reports whether a Planning run is still open.
func (o *FactoryWorkOrder) LockUnfinishedPlanningRuns(tx *gorm.DB) (bool, error) {
	runs, err := o.unfinishedPlanningRuns(tx)
	if err != nil || len(runs) == 0 {
		return false, err
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	var locked []CanvasRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id IN ?", ids).Order("id").Find(&locked).Error; err != nil {
		return false, err
	}
	runs, err = o.unfinishedPlanningRuns(tx)
	return len(runs) > 0, err
}

// ListRefinementAttempts includes earlier chats and unfinished runs. Older
// runs have no model snapshot, so keep their original history unchanged.
func (o *FactoryWorkOrder) ListRefinementAttempts(tx *gorm.DB) ([]FactoryWorkOrderExecutionRecord, error) {
	var runs []CanvasRun
	err := tx.Model(&CanvasRun{}).Select("workflow_runs.id,workflow_id,state,result,factory_context,workflow_runs.created_at,updated_at,finished_at").
		Joins("JOIN factory_work_order_refinement_runs ref ON ref.run_id=workflow_runs.id").
		Where("ref.work_order_id=? AND factory_context->'cursorChoices' IS NOT NULL", o.ID).
		Order("ref.created_at,workflow_runs.id").Find(&runs).Error
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	usage, err := SumUsageForCanvasRuns(tx, ids)
	if err != nil {
		return nil, err
	}
	records := make([]FactoryWorkOrderExecutionRecord, 0, len(runs))
	for _, run := range runs {
		snapshot := run.FactoryContext.Data()
		totals := usage[run.ID]
		records = append(records, FactoryWorkOrderExecutionRecord{
			FactoryWorkOrderExecution: FactoryWorkOrderExecution{ID: run.ID, RunID: &run.ID, WorkOrderID: o.ID,
				StepName: snapshot.AutomationName, StepIndex: -1, CreatedAt: *run.CreatedAt, UpdatedAt: *run.UpdatedAt, FinishedAt: run.FinishedAt,
				TotalTokens: totals.TotalTokens, DurationSeconds: totals.DurationSeconds, CostCents: billing.MicrosToCents(totals.CostMicros)},
			CanvasID: &run.WorkflowID, CanvasName: snapshot.AutomationName, RunState: run.State, RunResult: run.Result, CursorChoices: snapshot.CursorChoices,
		})
	}
	return records, loadCursorExecutionResults(tx, records)
}

// LatestBacklogRefinementRun also finds runs rejected before a planning session
// or durable task-run link exists.
func (o *FactoryWorkOrder) LatestBacklogRefinementRun(tx *gorm.DB, canvasIDs []uuid.UUID) (*CanvasRun, error) {
	if len(canvasIDs) == 0 {
		return nil, nil
	}
	var run CanvasRun
	result := tx.Raw(`
		SELECT r.* FROM workflow_runs r
		JOIN workflow_events e ON e.run_id = r.id
		WHERE r.workflow_id IN ? AND r.node_id = ?
		  AND e.execution_id IS NULL
		  AND e.data->>'type' = ?
		  AND e.data->'data'->'workOrder'->>'id' = ?
		ORDER BY r.created_at DESC, r.id DESC LIMIT 1
	`, canvasIDs, FactoryAppBacklogTriggerID, workOrderCreatedPayloadType, o.ID.String()).Scan(&run)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &run, nil
}
