package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	FactoryWorkOrderExecutionStatusPending  = "pending"
	FactoryWorkOrderExecutionStatusRunning  = "running"
	FactoryWorkOrderExecutionStatusFinished = "finished"
)

// Failure reasons stored on a factory step. The UI maps each code to copy
// and a billing action.
const (
	WorkOrderExecutionFailureReasonNoHostedCredit             = "no_hosted_credit"
	WorkOrderExecutionFailureReasonHostedSubscriptionRequired = "hosted_subscription_required"
	WorkOrderExecutionFailureReasonPaymentPastDue             = "payment_past_due"
	WorkOrderExecutionFailureReasonSubscriptionPaused         = "subscription_paused"
	WorkOrderExecutionFailureReasonWorkspaceBudgetEmpty       = "workspace_budget_empty"
)

var (
	ErrFactoryWorkOrderExecutionNotFound = errors.New("factory work order execution not found")
	ErrFactoryWorkOrderNotDispatchable   = errors.New("work order cannot be dispatched in its current state")
)

type FactoryWorkOrderExecution struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	WorkOrderID    uuid.UUID
	LineID         uuid.UUID
	// LineDispatchID is the parent traversal this step run belongs to. Its
	// steps snapshot is authoritative for what StepIndex refers to —
	// see FactoryWorkOrderLineDispatch. StepName is the automation
	// (canvas) name captured when the step started.
	LineDispatchID uuid.UUID
	StepIndex      int
	StepName       string
	RunID          *uuid.UUID
	Status         string
	Result         string
	// Aggregate usage populated by runners. All default to zero; the API
	// only surfaces non-zero values to the UI.
	TotalTokens     int64
	DurationSeconds int64
	CostCents       int64
	// FailureReason explains why the step failed before it could run.
	// Only SuperPlane hosted credit failures set it; see
	// WorkOrderExecutionFailureReasonFor.
	FailureReason *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	FinishedAt    *time.Time
}

// WorkOrderExecutionFailureReasonFor maps a SuperPlane hosted credit error
// to a stored failure reason. Other errors return an empty string.
func WorkOrderExecutionFailureReasonFor(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, billing.ErrHostedPaymentPastDue):
		return WorkOrderExecutionFailureReasonPaymentPastDue
	case errors.Is(err, billing.ErrHostedSubscriptionPaused):
		return WorkOrderExecutionFailureReasonSubscriptionPaused
	case errors.Is(err, billing.ErrHostedSubscriptionRequired):
		return WorkOrderExecutionFailureReasonHostedSubscriptionRequired
	case errors.Is(err, billing.ErrHostedCreditEmpty), errors.Is(err, ErrSuperPlaneRunnerNoCredit):
		return WorkOrderExecutionFailureReasonNoHostedCredit
	case errors.Is(err, billing.ErrFactoryHostedBudgetEmpty), errors.Is(err, ErrSuperPlaneRunnerNoFactoryBudget):
		return WorkOrderExecutionFailureReasonWorkspaceBudgetEmpty
	default:
		return ""
	}
}

// RecordWorkOrderExecutionFailureReason stores the failure reason on the
// factory step for the run. Runs outside a factory line have no step, so
// they are ignored.
func RecordWorkOrderExecutionFailureReason(tx *gorm.DB, runID uuid.UUID, reason string) error {
	execution, err := FindWorkOrderExecutionForRun(tx, runID)
	if err != nil {
		if errors.Is(err, ErrFactoryWorkOrderExecutionNotFound) {
			return nil
		}
		return err
	}

	execution.FailureReason = &reason
	return tx.Model(execution).Update("failure_reason", reason).Error
}

func FindWorkOrderExecutionByRunID(tx *gorm.DB, runID uuid.UUID) (*FactoryWorkOrderExecution, error) {
	var execution FactoryWorkOrderExecution
	err := tx.Where("run_id = ?", runID).First(&execution).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderExecutionNotFound
		}
		return nil, err
	}

	return &execution, nil
}

// FindRejectedStepAdmission reads a terminal step receipt that never became a run.
func FindRejectedStepAdmission(tx *gorm.DB, organizationID, id uuid.UUID) (*FactoryWorkOrderExecution, error) {
	var execution FactoryWorkOrderExecution
	err := tx.Where("organization_id = ? AND id = ? AND run_id IS NULL AND status = ? AND result = ?",
		organizationID, id, FactoryWorkOrderExecutionStatusFinished, CanvasRunResultFailed).Take(&execution).Error
	return &execution, err
}

const maxFactoryExecutionRunAncestors = 32

// FindWorkOrderExecutionForRun returns the factory step for this run or an
// ancestor. Child runs created by ctx.Runs.Create keep a different run ID
// than the factory line step, so a direct lookup would drop their spend.
func FindWorkOrderExecutionForRun(tx *gorm.DB, runID uuid.UUID) (*FactoryWorkOrderExecution, error) {
	seen := make(map[uuid.UUID]struct{}, 8)
	current := runID
	for range maxFactoryExecutionRunAncestors {
		if _, visited := seen[current]; visited {
			return nil, ErrFactoryWorkOrderExecutionNotFound
		}
		seen[current] = struct{}{}

		execution, err := FindWorkOrderExecutionByRunID(tx, current)
		if err == nil {
			return execution, nil
		}
		if !errors.Is(err, ErrFactoryWorkOrderExecutionNotFound) {
			return nil, err
		}

		run, err := FindUnscopedCanvasRun(tx, current)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrFactoryWorkOrderExecutionNotFound
			}
			return nil, err
		}
		if run.ParentRunID == nil || *run.ParentRunID == uuid.Nil {
			return nil, ErrFactoryWorkOrderExecutionNotFound
		}
		current = *run.ParentRunID
	}

	return nil, ErrFactoryWorkOrderExecutionNotFound
}

func (e *FactoryWorkOrderExecution) MarkRunning(tx *gorm.DB) error {
	if e.Status != FactoryWorkOrderExecutionStatusPending {
		return nil
	}

	now := time.Now()
	e.Status = FactoryWorkOrderExecutionStatusRunning
	e.UpdatedAt = now

	return tx.Model(e).Updates(map[string]any{
		"status":     FactoryWorkOrderExecutionStatusRunning,
		"updated_at": now,
	}).Error
}

func (e *FactoryWorkOrderExecution) MarkFinished(tx *gorm.DB, result string) error {
	if e.Status == FactoryWorkOrderExecutionStatusFinished {
		return nil
	}

	if err := e.setFinished(tx, result); err != nil {
		return err
	}

	return e.RecordFinished(tx, result)
}

func (e *FactoryWorkOrderExecution) setFinished(tx *gorm.DB, result string) error {
	if e.Status == FactoryWorkOrderExecutionStatusFinished {
		return nil
	}

	now := time.Now()
	e.Status = FactoryWorkOrderExecutionStatusFinished
	e.Result = result
	e.UpdatedAt = now
	e.FinishedAt = &now

	return tx.Model(e).Updates(map[string]any{
		"status":      FactoryWorkOrderExecutionStatusFinished,
		"result":      result,
		"updated_at":  now,
		"finished_at": &now,
	}).Error
}

// abortInFlightFactoryStepForDeletedRun finishes a pending or running
// factory step as cancelled before its canvas run is removed. Finished
// history rows stay as they are. In-flight rows would otherwise keep a
// parallelism slot with a null run_id after ON DELETE SET NULL.
func abortInFlightFactoryStepForDeletedRun(tx *gorm.DB, runID uuid.UUID) error {
	execution, err := FindWorkOrderExecutionByRunID(tx, runID)
	if err != nil {
		if errors.Is(err, ErrFactoryWorkOrderExecutionNotFound) {
			return nil
		}
		return err
	}

	return execution.abortForDeletedRun(tx)
}

func (e *FactoryWorkOrderExecution) abortForDeletedRun(tx *gorm.DB) error {
	if e.Status == FactoryWorkOrderExecutionStatusFinished {
		return nil
	}

	if err := e.setFinished(tx, CanvasRunResultCancelled); err != nil {
		return err
	}

	dispatch, err := FindWorkOrderLineDispatch(tx, e.LineDispatchID)
	if err != nil {
		return err
	}

	return dispatch.Finish(tx, CanvasRunResultCancelled)
}

func (e *FactoryWorkOrderExecution) RecordFinished(tx *gorm.DB, result string) error {
	f, err := FindFactory(tx, e.OrganizationID, e.FactoryID)
	if err != nil {
		return err
	}

	order, err := f.FindWorkOrder(tx, e.WorkOrderID)
	if err != nil {
		return err
	}

	// The line ref comes from the dispatch's snapshot, not the live line —
	// this event is a historical fact about the traversal, so a line
	// rename/edit after dispatch shouldn't change what it says.
	dispatch, err := FindWorkOrderLineDispatch(tx, e.LineDispatchID)
	if err != nil {
		return err
	}

	if e.RunID == nil {
		return fmt.Errorf("work order execution %s has no run", e.ID)
	}

	run, err := LockCanvasRunInTransaction(tx, *e.RunID)
	if err != nil {
		return err
	}

	data := factory.LineStepExecutionFinished{
		StepName: e.StepName,
		Order:    order.Ref(),
		Line:     dispatch.Ref(),
		App:      &factory.AppRef{ID: run.WorkflowID, Name: e.StepName},
		Run:      &factory.RunRef{ID: run.ID, State: run.State, Result: &run.Result},
		User:     cancelledByUserRef(run.CancelledBy),
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}

	event := &FactoryWorkOrderEvent{
		ID:          uuid.New(),
		WorkOrderID: e.WorkOrderID,
		Type:        factory.EventTypeLineStepExecutionFinished,
		Data:        datatypes.JSON(jsonData),
		CreatedAt:   time.Now(),
	}

	return tx.Create(event).Error
}

// FactoryWorkOrderExecutionRecord is a step execution enriched with the
// canvas run details the API/UI need to render it. Its line/steps
// information now lives on the parent FactoryWorkOrderLineDispatch instead
// of being joined/serialized per execution.
type FactoryWorkOrderExecutionRecord struct {
	CursorChoices  map[string]CursorChoice `gorm:"serializer:json"`
	ExecutedModels []string                `gorm:"-"`
	UsageMeasured  bool                    `gorm:"-"`
	UsagePartial   bool                    `gorm:"-"`
	FactoryWorkOrderExecution
	CanvasID   *uuid.UUID
	CanvasName string
	RunState   string
	RunResult  string
}

// ListFactoryWorkOrderExecutionsByLineDispatchIDs bulk-loads step executions
// for the given line dispatches, keyed by line_dispatch_id.
func ListFactoryWorkOrderExecutionsByLineDispatchIDs(
	tx *gorm.DB,
	lineDispatchIDs []uuid.UUID,
) (map[uuid.UUID][]FactoryWorkOrderExecutionRecord, error) {
	result := make(map[uuid.UUID][]FactoryWorkOrderExecutionRecord, len(lineDispatchIDs))
	if len(lineDispatchIDs) == 0 {
		return result, nil
	}

	var records []FactoryWorkOrderExecutionRecord
	err := tx.
		Table("factory_work_order_executions AS e").
		Select(`
			e.*,
			c.id AS canvas_id,
			COALESCE(c.name, '') AS canvas_name,
			COALESCE(r.state, '') AS run_state,
			COALESCE(r.result, '') AS run_result,
			r.factory_context->'cursorChoices' AS cursor_choices
		`).
		Joins("LEFT JOIN workflow_runs r ON r.id = e.run_id").
		Joins("LEFT JOIN workflows c ON c.id = r.workflow_id").
		Where("e.line_dispatch_id IN ?", lineDispatchIDs).
		Order("e.created_at ASC").
		Order("e.id ASC").
		Scan(&records).
		Error
	if err != nil {
		return nil, err
	}

	if err := loadCursorExecutionResults(tx, records); err != nil {
		return nil, err
	}
	for _, record := range records {
		result[record.LineDispatchID] = append(result[record.LineDispatchID], record)
	}

	return result, nil
}

const CursorResultKey = "cursorResult"

type CursorExecutionResult struct {
	Model         string `json:"model,omitempty"`
	UsageMeasured bool   `json:"usageMeasured"`
	UsagePartial  bool   `json:"usagePartial,omitempty"`
	TotalTokens   int64  `json:"totalTokens"`
	FailureReason string `json:"failureReason,omitempty"`
}

func loadCursorExecutionResults(tx *gorm.DB, records []FactoryWorkOrderExecutionRecord) error {
	runs := map[uuid.UUID]*FactoryWorkOrderExecutionRecord{}
	for i := range records {
		if records[i].RunID != nil {
			runs[*records[i].RunID] = &records[i]
		}
	}
	if len(runs) == 0 {
		return nil
	}
	var rows []struct {
		RunID uuid.UUID
		Facts datatypes.JSONType[CursorExecutionResult]
	}
	err := tx.Table("workflow_node_executions").Select("run_id, metadata->? AS facts", CursorResultKey).
		Where("run_id IN ? AND metadata->? IS NOT NULL AND metadata->? IS NOT NULL", slices.Collect(maps.Keys(runs)), CursorFundingOwnerKey, CursorResultKey).
		Order("created_at,id").Scan(&rows).Error
	if err != nil {
		return err
	}
	totals := map[uuid.UUID]int64{}
	for _, row := range rows {
		facts := row.Facts.Data()
		record := runs[row.RunID]
		if facts.Model != "" && !slices.Contains(record.ExecutedModels, facts.Model) {
			record.ExecutedModels = append(record.ExecutedModels, facts.Model)
		}
		record.UsageMeasured = record.UsageMeasured || facts.UsageMeasured
		record.UsagePartial = record.UsagePartial || facts.UsagePartial || !facts.UsageMeasured
		totals[row.RunID] += facts.TotalTokens
		if facts.FailureReason != "" {
			record.FailureReason = &facts.FailureReason
		}
	}
	for id, total := range totals {
		record := runs[id]
		record.UsagePartial = record.UsagePartial && record.UsageMeasured
		if record.TotalTokens == 0 {
			record.TotalTokens = total
		}
	}
	return nil
}

func factoryWorkOrderRunInput(tx *gorm.DB, order *FactoryWorkOrder) (map[string]any, error) {
	// Dispatch can reload the task under a lock without its associations.
	if order.Labels == nil {
		if err := loadTaskLabels(tx, order); err != nil {
			return nil, err
		}
	}
	workOrder := map[string]any{
		"id":          order.ID.String(),
		"title":       order.Title,
		"description": order.Description,
		"factory_id":  order.FactoryID.String(),
	}

	order.AddLabelsToPayload(workOrder)
	if order.SourceRunID != nil {
		rootEvent, err := FindRootEventForRun(tx, *order.SourceRunID)
		if err != nil {
			return nil, err
		}

		if rootEvent != nil {
			if source := RootEventSourcePayload(rootEvent.Data.Data()); source != nil {
				workOrder["source"] = source
			}
		}
	}

	return map[string]any{
		"work_order": workOrder,
	}, nil
}

// RootEventSourcePayload peels a root event envelope down to its `.data`
// payload — used as work-order `source` for both run input and order().
func RootEventSourcePayload(eventData any) any {
	payload, ok := eventData.(map[string]any)
	if !ok {
		return eventData
	}

	source, ok := payload["data"]
	if !ok {
		return eventData
	}

	sourceMap, ok := source.(map[string]any)
	if !ok {
		return source
	}
	if _, exists := sourceMap["superplaneReceiptId"]; !exists {
		return source
	}

	cleaned := maps.Clone(sourceMap)
	delete(cleaned, "superplaneReceiptId")
	return cleaned
}

func cancelledByUserRef(cancelledBy *uuid.UUID) *factory.UserRef {
	if cancelledBy == nil {
		return nil
	}
	return &factory.UserRef{ID: *cancelledBy}
}
