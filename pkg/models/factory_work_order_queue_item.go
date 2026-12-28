package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FactoryWorkOrderQueueItem is a line dispatch waiting for admission into
// a step that is at its maxParallelism. No run or execution exists for it
// yet; both are created when the step admits the dispatch, and the queue
// item is deleted. A dispatch waits at one stage at a time, with at most
// one item per step: a custom stage can queue several of its automations
// (line_dispatch_id and step_index are unique together).
type FactoryWorkOrderQueueItem struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	WorkOrderID    uuid.UUID
	LineID         uuid.UUID
	LineDispatchID uuid.UUID
	AppID          uuid.UUID
	StageKey       string
	StepIndex      int
	StepName       string
	CreatedAt      time.Time
}

func (i *FactoryWorkOrderQueueItem) Delete(tx *gorm.DB) error {
	return tx.Delete(i).Error
}

func FindFactoryWorkOrderQueueItem(tx *gorm.DB, factoryID, id uuid.UUID) (*FactoryWorkOrderQueueItem, error) {
	var item FactoryWorkOrderQueueItem
	err := tx.Where("factory_id = ? AND id = ?", factoryID, id).First(&item).Error
	return &item, err
}

// Keep an attempt without a run when a queued Cursor step is canceled. A retry
// can reuse this dispatch, so its final status cannot represent the old attempt.
func (l *FactoryWorkOrderLineDispatch) cancelQueuedSteps(tx *gorm.DB, start, end int, notified map[uuid.UUID]bool) error {
	items, err := deleteQueuedItems(l.queuedSteps(tx, start, end))
	if err != nil {
		return err
	}
	if err := cancelTaskChatCardsNotified(tx, items, notified); err != nil {
		return err
	}
	return recordCancelledQueueAttempts(tx, l.cancelledQueueAttempts(items))
}

func (l *FactoryWorkOrderLineDispatch) queuedSteps(tx *gorm.DB, start, end int) *gorm.DB {
	return tx.Model(&FactoryWorkOrderQueueItem{}).Where("line_dispatch_id = ? AND step_index >= ? AND step_index < ?", l.ID, start, end)
}

func deleteQueuedItems(query *gorm.DB) ([]FactoryWorkOrderQueueItem, error) {
	var items []FactoryWorkOrderQueueItem
	err := query.Clauses(clause.Returning{}).Delete(&items).Error
	return items, err
}

func (l *FactoryWorkOrderLineDispatch) cancelledQueueAttempts(items []FactoryWorkOrderQueueItem) []FactoryWorkOrderExecution {
	var attempts []FactoryWorkOrderExecution
	now := time.Now()
	for _, item := range items {
		if item.StepIndex < 0 || item.StepIndex >= len(l.Steps) || len(l.Steps[item.StepIndex].CursorChoices) == 0 {
			continue
		}
		attempts = append(attempts, FactoryWorkOrderExecution{
			ID: uuid.New(), OrganizationID: item.OrganizationID, FactoryID: item.FactoryID,
			WorkOrderID: item.WorkOrderID, LineID: item.LineID, LineDispatchID: l.ID,
			StepIndex: item.StepIndex, StepName: item.StepName,
			Status: FactoryWorkOrderExecutionStatusFinished, Result: CanvasRunResultCancelled,
			CreatedAt: item.CreatedAt, UpdatedAt: now, FinishedAt: &now,
		})
	}
	return attempts
}

func recordCancelledQueueAttempts(tx *gorm.DB, attempts []FactoryWorkOrderExecution) error {
	if len(attempts) == 0 {
		return nil
	}
	return tx.CreateInBatches(&attempts, 500).Error
}

// CancelQueuedFactoryDispatches removes waiting work before canvas deletion.
// The caller must hold the admission locks for all factory lines.
func (c *Canvas) CancelQueuedFactoryDispatches(tx *gorm.DB) error {
	var dispatchIDs []uuid.UUID
	if err := tx.Model(&FactoryWorkOrderQueueItem{}).
		Where("organization_id = ? AND app_id = ?", c.OrganizationID, c.ID).
		Distinct().Order("line_dispatch_id").Pluck("line_dispatch_id", &dispatchIDs).Error; err != nil {
		return err
	}
	var attempts []FactoryWorkOrderExecution
	for _, id := range dispatchIDs {
		dispatch, err := LockWorkOrderLineDispatch(tx, id)
		if err != nil {
			return err
		}
		items, err := deleteQueuedItems(tx.Where("line_dispatch_id = ?", id))
		if err != nil {
			return err
		}
		if err := CancelTaskChatCardsForQueueItems(tx, items); err != nil {
			return err
		}
		attempts = append(attempts, dispatch.cancelledQueueAttempts(items)...)
		if err := dispatch.Finish(tx, CanvasRunResultCancelled); err != nil {
			return err
		}
	}
	return recordCancelledQueueAttempts(tx, attempts)
}

// FactoryWorkOrderQueueItemRecord is a queue item joined with its 1-based
// position inside the automation's queue, for API serialization.
type FactoryWorkOrderQueueItemRecord struct {
	FactoryWorkOrderQueueItem
	Position int
}

// ListFactoryWorkOrderQueueItemsByLineDispatchIDs bulk-loads queue items
// for the given line dispatches, keyed by line_dispatch_id. Position is
// the item's 1-based place in its step's FIFO queue across all work
// orders of the line, so the UI can render "3rd in queue". When a custom
// stage queues several automations, the item with the lowest step index
// represents the dispatch.
func ListFactoryWorkOrderQueueItemsByLineDispatchIDs(
	tx *gorm.DB,
	lineDispatchIDs []uuid.UUID,
) (map[uuid.UUID]FactoryWorkOrderQueueItemRecord, error) {
	result := make(map[uuid.UUID]FactoryWorkOrderQueueItemRecord, len(lineDispatchIDs))
	if len(lineDispatchIDs) == 0 {
		return result, nil
	}

	var records []FactoryWorkOrderQueueItemRecord
	err := tx.
		Table("factory_work_order_queue_items AS q").
		Select(`
			q.*,
			(
				SELECT COUNT(*)
				FROM factory_work_order_queue_items ahead
				WHERE ahead.line_id = q.line_id
				  AND ahead.app_id = q.app_id
				  AND (ahead.stage_key = q.stage_key OR ahead.stage_key = '' OR q.stage_key = '')
				  AND (ahead.created_at, ahead.id) < (q.created_at, q.id)
			) + 1 AS position
		`).
		Where("q.line_dispatch_id IN ?", lineDispatchIDs).
		Order("q.step_index ASC").
		Scan(&records).
		Error
	if err != nil {
		return nil, err
	}

	for _, record := range records {
		if _, exists := result[record.LineDispatchID]; !exists {
			result[record.LineDispatchID] = record
		}
	}

	return result, nil
}

// lockFactoryLineForStepAdmission serializes step admission decisions for
// one line: every path that counts a step's active executions and then
// starts or queues work must hold this lock, or two concurrent decisions
// could both see a free slot and exceed the step's maxParallelism.
func lockFactoryLineForStepAdmission(tx *gorm.DB, lineID uuid.UUID) (*FactoryLine, error) {
	var line FactoryLine
	err := tx.
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", lineID).
		First(&line).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryLineNotFound
		}
		return nil, err
	}

	return &line, nil
}

// countQueuedFactoryStepItems counts the dispatches waiting in the step's
// queue across all work orders of the line.
func countQueuedFactoryStepItems(tx *gorm.DB, lineID, appID uuid.UUID, stageKey string) (int64, error) {
	var count int64
	query := tx.
		Model(&FactoryWorkOrderQueueItem{}).
		Where("line_id = ?", lineID).
		Where("app_id = ?", appID)
	query = includeLegacyStageKey(query, "stage_key", stageKey)
	err := query.
		Count(&count).
		Error
	if err != nil {
		return 0, err
	}

	return count, nil
}

// countActiveFactoryStepExecutions counts the step's in-flight runs across
// all work orders and dispatches of the line — the number a step's
// maxParallelism caps.
func countActiveFactoryStepExecutions(tx *gorm.DB, lineID, appID uuid.UUID, stageKey string) (int64, error) {
	var count int64
	query := tx.
		Model(&FactoryWorkOrderExecution{}).
		Joins("JOIN workflow_runs ON workflow_runs.id = factory_work_order_executions.run_id").
		Joins("JOIN factory_work_order_line_dispatches ON factory_work_order_line_dispatches.id = factory_work_order_executions.line_dispatch_id").
		Where("factory_work_order_executions.line_id = ?", lineID).
		Where("workflow_runs.workflow_id = ?", appID)
	query = includeLegacyStageKey(
		query,
		"COALESCE(factory_work_order_line_dispatches.steps -> factory_work_order_executions.step_index ->> 'stage_key', '')",
		stageKey,
	)
	err := query.
		Where("factory_work_order_executions.status IN ?", []string{
			FactoryWorkOrderExecutionStatusPending,
			FactoryWorkOrderExecutionStatusRunning,
		}).
		Count(&count).
		Error
	if err != nil {
		return 0, err
	}

	return count, nil
}

// includeLegacyStageKey keeps work created before stage snapshots in the
// matching app's capacity pool until that work drains. Legacy records have an
// empty stage key. Counting them conservatively can briefly share capacity
// between repeated uses of one app, but it never lets a stage exceed its cap.
func includeLegacyStageKey(query *gorm.DB, expression, stageKey string) *gorm.DB {
	if stageKey == "" {
		return query.Where(expression + " = ''")
	}
	return query.Where(expression+" IN ?", []string{"", stageKey})
}

// admissionStep resolves which step definition governs admission — what
// the dispatch is snapshotted to run stays fixed, but the capacity cap is
// a live line resource. The live line wins when it still has a step at
// this index, so editing a step's maxParallelism takes effect for
// in-flight traversals immediately; the dispatch snapshot is the fallback
// when the live line got shorter.
func admissionStep(liveLine *FactoryLine, dispatch *FactoryWorkOrderLineDispatch, stepIndex int) *FactoryLineStep {
	snapshotSteps := []FactoryLineStep(dispatch.Steps)
	snapshot := &snapshotSteps[stepIndex]
	liveSteps := []FactoryLineStep(liveLine.Steps)
	if snapshot.StageKey != "" {
		for _, stage := range liveLine.StagesValue() {
			if stage.Key == snapshot.StageKey {
				if stage.StepIndex != nil && *stage.StepIndex >= 0 && *stage.StepIndex < len(liveSteps) {
					return &liveSteps[*stage.StepIndex]
				}
				return snapshot
			}
		}
		return snapshot
	}
	if stepIndex < len(liveSteps) && liveSteps[stepIndex].AppID == snapshot.AppID {
		return &liveSteps[stepIndex]
	}
	for index := range liveSteps {
		if liveSteps[index].AppID == snapshot.AppID {
			return &liveSteps[index]
		}
	}
	return snapshot
}

func findOldestFactoryWorkOrderQueueItem(tx *gorm.DB, lineID, appID uuid.UUID, stageKey string) (*FactoryWorkOrderQueueItem, error) {
	var item FactoryWorkOrderQueueItem
	query := tx.Where("line_id = ? AND app_id = ?", lineID, appID)
	query = includeLegacyStageKey(query, "stage_key", stageKey)
	err := query.
		Order("created_at ASC").
		Order("id ASC").
		First(&item).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	return &item, nil
}

// dropQueuedLineWork abandons a traversal that is waiting in a step's
// queue: the queue item is deleted and its dispatch finishes as
// cancelled. Called when the work order closes — a queued dispatch has no
// in-flight run, so nothing would ever finish it otherwise, and a zombie
// active dispatch would block re-dispatch after a reopen. Dispatches with
// a running step are not touched here: the run finalizer cancels them
// when their run ends.
//
// It holds the admission lock of every involved line while it works, so a
// concurrent admission cannot consume a queue item this close is about to
// drop — without the lock, the close could finish a dispatch whose step
// run had just started.
func (o *FactoryWorkOrder) dropQueuedLineWork(tx *gorm.DB) error {
	var lineIDs []uuid.UUID
	err := tx.
		Model(&FactoryWorkOrderQueueItem{}).
		Distinct().
		Where("work_order_id = ?", o.ID).
		Order("line_id").
		Pluck("line_id", &lineIDs).
		Error
	if err != nil {
		return err
	}
	if len(lineIDs) == 0 {
		return nil
	}

	// Sorted lock order, so two closes over the same lines cannot deadlock.
	for _, lineID := range lineIDs {
		if _, err := lockFactoryLineForStepAdmission(tx, lineID); err != nil {
			return err
		}
	}

	// Only record cancellations for items still queued under the locks.
	items, err := deleteQueuedItems(tx.Where("work_order_id = ?", o.ID))
	if err != nil {
		return err
	}

	if err := CancelTaskChatCardsForQueueItems(tx, items); err != nil {
		return err
	}
	itemsByDispatch := make(map[uuid.UUID][]FactoryWorkOrderQueueItem)
	for _, item := range items {
		itemsByDispatch[item.LineDispatchID] = append(itemsByDispatch[item.LineDispatchID], item)
	}
	var attempts []FactoryWorkOrderExecution
	for id, items := range itemsByDispatch {
		dispatch, err := FindWorkOrderLineDispatch(tx, id)
		if err != nil {
			return err
		}

		attempts = append(attempts, dispatch.cancelledQueueAttempts(items)...)
		if err := dispatch.Finish(tx, CanvasRunResultCancelled); err != nil {
			return err
		}
	}

	return recordCancelledQueueAttempts(tx, attempts)
}

// AdmitQueuedForStep admits queued dispatches of (lineID, appID) in
// FIFO order, oldest first, while the step has free slots — normally one
// per finished run, more when the step's maxParallelism was raised
// mid-flight and a finished run reveals the extra capacity. Queue items
// whose work order is no longer open are dropped (their dispatch finishes
// as cancelled) without using a slot. Returns one result per admitted
// dispatch, oldest first; empty when nothing was admitted.
//
// A run without a stage key predates stage snapshots. It counts against
// every stage of its app, so when it ends, each of those stages can have
// a free slot.
func AdmitQueuedForStep(tx *gorm.DB, lineID, appID uuid.UUID, stageKey string) ([]*FactoryLineStepResult, error) {
	line, err := lockFactoryLineForStepAdmission(tx, lineID)
	if err != nil {
		return nil, err
	}

	stageKeys := []string{stageKey}
	if stageKey == "" {
		stageKeys, err = queuedFactoryStageKeys(tx, lineID, appID)
		if err != nil {
			return nil, err
		}
	}

	var admitted []*FactoryLineStepResult
	for _, key := range stageKeys {
		results, err := admitQueuedForStage(tx, line, appID, key)
		if err != nil {
			return nil, err
		}
		admitted = append(admitted, results...)
	}
	return admitted, nil
}

func queuedFactoryStageKeys(tx *gorm.DB, lineID, appID uuid.UUID) ([]string, error) {
	var keys []string
	err := tx.
		Model(&FactoryWorkOrderQueueItem{}).
		Distinct().
		Where("line_id = ? AND app_id = ?", lineID, appID).
		Order("stage_key").
		Pluck("stage_key", &keys).
		Error
	return keys, err
}

func admitQueuedForStage(tx *gorm.DB, line *FactoryLine, appID uuid.UUID, stageKey string) ([]*FactoryLineStepResult, error) {
	lineID := line.ID
	var admitted []*FactoryLineStepResult
	for {
		item, err := findOldestFactoryWorkOrderQueueItem(tx, lineID, appID, stageKey)
		if err != nil {
			return nil, err
		}
		if item == nil {
			return admitted, nil
		}

		dispatch, err := FindWorkOrderLineDispatch(tx, item.LineDispatchID)
		if err != nil {
			return nil, err
		}

		step := admissionStep(line, dispatch, item.StepIndex)
		active, err := countActiveFactoryStepExecutions(tx, lineID, appID, stageKey)
		if err != nil {
			return nil, err
		}
		if active >= int64(step.EffectiveMaxParallelism()) {
			return admitted, nil
		}

		if err := item.Delete(tx); err != nil {
			return nil, err
		}

		f, err := FindFactory(tx, item.OrganizationID, item.FactoryID)
		if err != nil {
			return nil, err
		}

		order, err := f.FindWorkOrder(tx, item.WorkOrderID)
		if err != nil {
			return nil, err
		}

		// Safety net: the close path drops queued work, but an order that
		// slipped through must not start a run. Abandon its traversal and
		// try the next item in the queue.
		if !order.IsOpen() {
			if err := CancelTaskChatCardsForQueueItems(tx, []FactoryWorkOrderQueueItem{*item}); err != nil {
				return nil, err
			}
			if err := dispatch.Finish(tx, CanvasRunResultCancelled); err != nil {
				return nil, err
			}
			continue
		}

		// Keep the receipt ID stable after admission deletes the queue item.
		result, err := dispatch.startStep(tx, order, item.StepIndex, &lineDispatchSubscriptions{}, item.ID)
		if err != nil {
			return nil, err
		}
		if result != nil && result.Run == nil {
			if err := CancelTaskChatCardsForQueueItems(tx, []FactoryWorkOrderQueueItem{*item}); err != nil {
				return nil, err
			}
		}
		if result != nil && result.Run != nil {
			if err := BindAdmittedTaskChatRequest(tx, order.ID, result.Run.WorkflowID, result.Run.ID, item.ID); err != nil {
				return nil, err
			}
		}
		admitted = append(admitted, result)
	}
}
