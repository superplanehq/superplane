package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FactoryWorkOrderLineDispatchStateActive   = "active"
	FactoryWorkOrderLineDispatchStateFinished = "finished"
	subscriptionAdmissionStatusNoteKey        = "subscription-admission"
)

var (
	ErrFactoryWorkOrderLineDispatchNotFound = errors.New("factory work order line dispatch not found")

	// ErrFactoryWorkOrderLineDispatchActive replaces
	// ErrFactoryWorkOrderExecutionActive as the sentinel returned by the
	// dispatch guard and the open -> draft revert guard.
	ErrFactoryWorkOrderLineDispatchActive = errors.New("work order already has an active line dispatch")
)

// FactoryWorkOrderLineDispatch is one traversal of a work order through a
// factory line: "this work order's pass through Line 1". It snapshots the
// line's steps at dispatch time and carries the traversal's state/result,
// so both are read directly instead of being derived from child step
// executions every time they're needed. See issue #6737.
type FactoryWorkOrderLineDispatch struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	WorkOrderID    uuid.UUID
	LineID         uuid.UUID
	LineName       string
	Steps          datatypes.JSONSlice[FactoryLineStep]
	Stages         datatypes.JSONSlice[FactoryLineStage]
	State          string
	Result         string
	// Model is the optional Start override for this traversal. On a Grok
	// Build line, the selection applies only to Grok Build runners.
	Model string
	// ThinkingLevel is the optional Start thinking override. Empty means
	// Auto: each runner keeps the thinking level stored on the live canvas.
	ThinkingLevel   string
	CurrentStageKey string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	FinishedAt      *time.Time
}

func (l *FactoryWorkOrderLineDispatch) StagesValue() []FactoryLineStage {
	return []FactoryLineStage(l.Stages)
}

func (l *FactoryWorkOrderLineDispatch) StageByKey(key string) (FactoryLineStage, bool) {
	for _, stage := range l.StagesValue() {
		if stage.Key == key {
			return stage, true
		}
	}
	return FactoryLineStage{}, false
}

// StageByKeyOrName matches a stage key first, then a stage name in any case.
func (l *FactoryWorkOrderLineDispatch) StageByKeyOrName(value string) (FactoryLineStage, bool) {
	value = strings.TrimSpace(value)
	if stage, ok := l.StageByKey(value); ok {
		return stage, true
	}
	for _, stage := range l.StagesValue() {
		if strings.EqualFold(strings.TrimSpace(stage.Name), value) {
			return stage, true
		}
	}
	return FactoryLineStage{}, false
}

func (l *FactoryWorkOrderLineDispatch) PreviousStageBefore(key string) (FactoryLineStage, bool) {
	stages := l.StagesValue()
	for index, stage := range stages {
		if stage.Key == key && index > 0 {
			return stages[index-1], true
		}
	}
	return FactoryLineStage{}, false
}

func (l *FactoryWorkOrderLineDispatch) NextStageAfter(key string) (FactoryLineStage, bool) {
	stages := l.StagesValue()
	for index, stage := range stages {
		if stage.Key == key && index+1 < len(stages) {
			return stages[index+1], true
		}
	}
	return FactoryLineStage{}, false
}

func (l *FactoryWorkOrderLineDispatch) FirstStepIndexForStage(key string) (int, bool) {
	for index, step := range []FactoryLineStep(l.Steps) {
		if step.StageKey == key {
			return index, true
		}
	}
	return 0, false
}

// FactoryLineStartOptions records the choices made for one Start action.
type FactoryLineStartOptions struct {
	CursorVariant string
	Model         string
	ThinkingLevel string
	// ValidatePlan checks the steps and effective choices before a retry changes any dispatch.
	ValidatePlan func(steps []FactoryLineStep, startIndex int, model, thinkingLevel string, saved bool) error
}

func (FactoryWorkOrderLineDispatch) TableName() string {
	return "factory_work_order_line_dispatches"
}

func (l *FactoryWorkOrderLineDispatch) IsActive() bool {
	return l.State == FactoryWorkOrderLineDispatchStateActive
}

// NonCursorModelOverride returns the override for runners outside Grok Build.
func (l *FactoryWorkOrderLineDispatch) NonCursorModelOverride() string {
	if l.Model == "" || slices.ContainsFunc(l.Steps, func(step FactoryLineStep) bool {
		return step.SkippedCursorRunner || len(step.CursorChoices) > 0
	}) {
		return ""
	}
	return l.Model
}

func (l *FactoryWorkOrderLineDispatch) subscriptionModelOverride(provider SubscriptionProvider) string {
	if provider == SubscriptionProviderCursor {
		return l.Model
	}
	return l.NonCursorModelOverride()
}

func (l *FactoryWorkOrderLineDispatch) Ref() *factory.LineRef {
	return &factory.LineRef{ID: l.LineID, Name: l.LineName}
}

// Dispatch creates the line dispatch for order's traversal of l — snapshotting
// l's current name/steps — and starts (or queues) step 0 inside it. Both
// writes happen in the caller's transaction so a partial dispatch (parent
// created, step 0 failed) can never be observed.
func (l *FactoryLine) Dispatch(tx *gorm.DB, order *FactoryWorkOrder) (*FactoryWorkOrderLineDispatch, *FactoryLineStepResult, error) {
	return l.DispatchFrom(tx, order, 0)
}

// DispatchFrom creates a line dispatch and starts (or queues) the step at
// startIndex. Rerun from the start uses 0. Rerun this step uses the
// current step. The model stays Auto.
func (l *FactoryLine) DispatchFrom(tx *gorm.DB, order *FactoryWorkOrder, startIndex int) (*FactoryWorkOrderLineDispatch, *FactoryLineStepResult, error) {
	return l.DispatchFromWithModel(tx, order, startIndex, "", "")
}

// DispatchFromWithModel is DispatchFrom with optional Start model and
// thinking overrides. Empty model or thinking means Auto.
func (l *FactoryLine) DispatchFromWithModel(tx *gorm.DB, order *FactoryWorkOrder, startIndex int, model, thinkingLevel string) (*FactoryWorkOrderLineDispatch, *FactoryLineStepResult, error) {
	dispatch, results, err := l.DispatchStageFromWithModel(tx, order, startIndex, model, thinkingLevel)
	if err != nil {
		return nil, nil, err
	}
	if len(results) == 0 {
		return dispatch, nil, nil
	}
	return dispatch, results[0], nil
}

func (l *FactoryLine) DispatchStage(tx *gorm.DB, order *FactoryWorkOrder) (*FactoryWorkOrderLineDispatch, []*FactoryLineStepResult, error) {
	return l.DispatchStageFromWithModel(tx, order, 0, "", "")
}

func (l *FactoryLine) DispatchStageFromWithModel(
	tx *gorm.DB,
	order *FactoryWorkOrder,
	startIndex int,
	model string,
	thinkingLevel string,
) (*FactoryWorkOrderLineDispatch, []*FactoryLineStepResult, error) {
	return l.DispatchStageWithOptions(tx, order, startIndex, FactoryLineStartOptions{Model: model, ThinkingLevel: thinkingLevel})
}

func (l *FactoryLine) DispatchStageWithOptions(tx *gorm.DB, order *FactoryWorkOrder, startIndex int, options FactoryLineStartOptions) (*FactoryWorkOrderLineDispatch, []*FactoryLineStepResult, error) {
	return l.dispatchStageWithOptions(tx, order, startIndex, options, &lineDispatchSubscriptions{})
}

func (l *FactoryLine) dispatchStageWithOptions(tx *gorm.DB, order *FactoryWorkOrder, startIndex int, options FactoryLineStartOptions, subscriptions *lineDispatchSubscriptions) (*FactoryWorkOrderLineDispatch, []*FactoryLineStepResult, error) {
	model, thinkingLevel := options.Model, options.ThinkingLevel
	if err := subscriptions.requireExecutionOwner(tx, order); err != nil {
		return nil, nil, err
	}
	steps, err := l.ExecutionPlan(tx)
	if err != nil {
		return nil, nil, err
	}
	stages, err := l.executionStages(tx)
	if err != nil {
		return nil, nil, err
	}
	if startIndex < 0 || startIndex >= len(steps) {
		return nil, nil, ErrFactoryLineStepOutOfRange
	}
	first := startIndex
	for first > 0 && steps[first].StageKey != "" && steps[first-1].StageKey == steps[first].StageKey {
		first--
	}
	if err := order.snapshotCursorChoices(tx, steps, first, options, subscriptions); err != nil {
		return nil, nil, err
	}
	firstStart := false
	if startIndex == 0 {
		dispatched, err := order.HasLineDispatch(tx)
		if err != nil {
			return nil, nil, err
		}
		firstStart = !dispatched
	}

	now := time.Now()
	dispatch := &FactoryWorkOrderLineDispatch{
		ID:              uuid.New(),
		OrganizationID:  l.OrganizationID,
		FactoryID:       l.FactoryID,
		WorkOrderID:     order.ID,
		LineID:          l.ID,
		LineName:        l.Name,
		Steps:           datatypes.JSONSlice[FactoryLineStep](steps),
		Stages:          datatypes.JSONSlice[FactoryLineStage](stages),
		State:           FactoryWorkOrderLineDispatchStateActive,
		Model:           strings.TrimSpace(model),
		ThinkingLevel:   strings.TrimSpace(thinkingLevel),
		CurrentStageKey: initialStageKey(stages, steps[startIndex].StageKey, firstStart),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	for _, step := range steps[first:] {
		if len(step.CursorChoices) > 0 {
			continue
		}
		if err := subscriptions.validateCanvasModels(tx, order, step.AppID, dispatch.subscriptionModelOverride); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Clauses(clause.Returning{}).Create(dispatch).Error; err != nil {
		return nil, nil, err
	}
	results, err := dispatch.startInitialStage(tx, order, startIndex, subscriptions)
	if err != nil {
		return nil, nil, err
	}
	return dispatch, results, nil
}

func (l *FactoryWorkOrderLineDispatch) StartStage(
	tx *gorm.DB,
	order *FactoryWorkOrder,
	stepIndex int,
) ([]*FactoryLineStepResult, error) {
	return l.startStage(tx, order, stepIndex, &lineDispatchSubscriptions{})
}

func (l *FactoryWorkOrderLineDispatch) startStage(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int, subscriptions *lineDispatchSubscriptions) ([]*FactoryLineStepResult, error) {
	steps := []FactoryLineStep(l.Steps)
	if stepIndex < 0 || stepIndex >= len(steps) {
		return nil, ErrFactoryLineStepOutOfRange
	}
	stageKey := steps[stepIndex].StageKey
	if stageKey == "" {
		result, err := l.enqueueOrStartStep(tx, order, stepIndex, subscriptions)
		if err != nil {
			return nil, err
		}
		return []*FactoryLineStepResult{result}, nil
	}

	results := make([]*FactoryLineStepResult, 0, 2)
	for index := stepIndex; index < len(steps) && steps[index].StageKey == stageKey; index++ {
		if steps[index].StartMode == "manual" {
			continue
		}
		result, err := l.enqueueOrStartStep(tx, order, index, subscriptions)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

// RecordPassedStageWithoutRun records a finished line traversal whose
// step at stepIndex passed, without a canvas run. Earlier steps stay
// empty. The board treats this as waiting in Verify.
func (l *FactoryLine) RecordPassedStageWithoutRun(
	tx *gorm.DB,
	order *FactoryWorkOrder,
	stepIndex int,
	startOptions ...FactoryLineStartOptions,
) (*FactoryWorkOrderLineDispatch, *FactoryWorkOrderExecution, error) {
	if l == nil || order == nil {
		return nil, nil, ErrFactoryLineNotFound
	}
	if len(l.Steps) == 0 {
		return nil, nil, ErrFactoryLineHasNoSteps
	}
	if stepIndex < 0 || stepIndex >= len(l.Steps) {
		return nil, nil, ErrFactoryLineStepOutOfRange
	}

	step := l.Steps[stepIndex]
	canvas, err := FindCanvasInTransaction(tx, l.OrganizationID, step.AppID)
	if err != nil {
		return nil, nil, err
	}

	now := time.Now()
	dispatch := &FactoryWorkOrderLineDispatch{
		ID:              uuid.New(),
		OrganizationID:  l.OrganizationID,
		FactoryID:       l.FactoryID,
		WorkOrderID:     order.ID,
		LineID:          l.ID,
		LineName:        l.Name,
		Steps:           l.Steps,
		Stages:          l.Stages,
		State:           FactoryWorkOrderLineDispatchStateFinished,
		Result:          CanvasRunResultPassed,
		CurrentStageKey: CanvasColumnKeyVerify,
		CreatedAt:       now,
		UpdatedAt:       now,
		FinishedAt:      &now,
	}
	if len(startOptions) > 0 {
		dispatch.Model = strings.TrimSpace(startOptions[0].Model)
		dispatch.ThinkingLevel = strings.TrimSpace(startOptions[0].ThinkingLevel)
	}
	if err := tx.Clauses(clause.Returning{}).Create(dispatch).Error; err != nil {
		return nil, nil, err
	}

	execution := &FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: l.OrganizationID,
		FactoryID:      l.FactoryID,
		WorkOrderID:    order.ID,
		LineID:         l.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      stepIndex,
		StepName:       canvas.Name,
		Status:         FactoryWorkOrderExecutionStatusFinished,
		Result:         CanvasRunResultPassed,
		CreatedAt:      now,
		UpdatedAt:      now,
		FinishedAt:     &now,
	}
	if err := tx.Clauses(clause.Returning{}).Create(execution).Error; err != nil {
		return nil, nil, err
	}

	return dispatch, execution, nil
}

// EnqueueOrStartStep starts the step at stepIndex when it has a free slot,
// or queues the dispatch for admission when the step is at its
// maxParallelism. The step's queue is FIFO: when other dispatches already
// wait for the step, the newcomer joins the back of the queue even if a
// slot is free (a raised maxParallelism can leave free slots behind queued
// work). It takes the line's admission lock, so concurrent decisions for
// the same line cannot both see the last free slot.
func (l *FactoryWorkOrderLineDispatch) EnqueueOrStartStep(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int) (*FactoryLineStepResult, error) {
	return l.enqueueOrStartStep(tx, order, stepIndex, &lineDispatchSubscriptions{})
}

func (l *FactoryWorkOrderLineDispatch) enqueueOrStartStep(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int, subscriptions *lineDispatchSubscriptions) (*FactoryLineStepResult, error) {
	steps := []FactoryLineStep(l.Steps)
	if stepIndex < 0 || stepIndex >= len(steps) {
		return nil, fmt.Errorf("step index %d out of range", stepIndex)
	}

	line, err := lockFactoryLineForStepAdmission(tx, l.LineID)
	if err != nil {
		return nil, err
	}

	queued, err := countQueuedFactoryStepItems(tx, l.LineID, steps[stepIndex].AppID, steps[stepIndex].StageKey)
	if err != nil {
		return nil, err
	}
	if queued > 0 {
		return l.enqueueStep(tx, order, stepIndex)
	}

	step := admissionStep(line, l, stepIndex)
	active, err := countActiveFactoryStepExecutions(tx, l.LineID, steps[stepIndex].AppID, steps[stepIndex].StageKey)
	if err != nil {
		return nil, err
	}
	if active >= int64(step.EffectiveMaxParallelism()) {
		return l.enqueueStep(tx, order, stepIndex)
	}

	return l.startStep(tx, order, stepIndex, subscriptions, uuid.New())
}

// enqueueStep parks the dispatch in the step's queue and records the
// `step.execution.queued` timeline event. The step name is the app
// (canvas) name, captured when the dispatch queues — the same name the
// execution captures when the step starts.
func (l *FactoryWorkOrderLineDispatch) enqueueStep(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int) (*FactoryLineStepResult, error) {
	step := []FactoryLineStep(l.Steps)[stepIndex]

	canvas, err := FindCanvasInTransaction(tx, l.OrganizationID, step.AppID)
	if err != nil {
		return nil, err
	}

	item := &FactoryWorkOrderQueueItem{
		ID:             uuid.New(),
		OrganizationID: l.OrganizationID,
		FactoryID:      l.FactoryID,
		WorkOrderID:    order.ID,
		LineID:         l.LineID,
		LineDispatchID: l.ID,
		AppID:          step.AppID,
		StageKey:       step.StageKey,
		StepIndex:      stepIndex,
		StepName:       canvas.Name,
		CreatedAt:      time.Now(),
	}

	if err := tx.Clauses(clause.Returning{}).Create(item).Error; err != nil {
		return nil, err
	}

	if err := l.RecordStepExecutionQueued(tx, order, item, &step); err != nil {
		return nil, err
	}

	return &FactoryLineStepResult{QueueItem: item}, nil
}

// StartStep launches the step at stepIndex in the dispatch's steps
// snapshot — not the line's live steps — so a line edited mid-traversal
// can't change what runs next for an in-flight dispatch.
func (l *FactoryWorkOrderLineDispatch) StartStep(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int) (*FactoryLineStepResult, error) {
	return l.startStep(tx, order, stepIndex, &lineDispatchSubscriptions{}, uuid.New())
}

func (l *FactoryWorkOrderLineDispatch) startStep(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int, subscriptions *lineDispatchSubscriptions, receiptID uuid.UUID) (*FactoryLineStepResult, error) {
	steps := []FactoryLineStep(l.Steps)
	if stepIndex < 0 || stepIndex >= len(steps) {
		return nil, fmt.Errorf("step index %d out of range", stepIndex)
	}

	step := steps[stepIndex]
	if err := subscriptions.requireExecutionOwner(tx, order); err != nil {
		return l.rejectStepAdmission(tx, order, stepIndex, receiptID, err)
	}
	if len(step.CursorChoices) == 0 {
		if err := subscriptions.validateCanvasModels(tx, order, step.AppID, l.subscriptionModelOverride); err != nil {
			return l.rejectStepAdmission(tx, order, stepIndex, receiptID, err)
		}
	}

	node, err := FindCanvasNode(tx, step.AppID, step.Entrypoint)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("entrypoint %q not found", step.Entrypoint)
		}
		return nil, err
	}

	ref := node.Ref.Data()
	if ref.Trigger == nil || ref.Trigger.Name != onRunTriggerName {
		return nil, ErrFactoryLineStepNotOnRun
	}

	liveVersion, err := FindLiveCanvasVersionInTransaction(tx, step.AppID)
	if err != nil {
		return nil, err
	}
	resolvedChoices, err := subscriptions.cursorChoices(tx, order, liveVersion.Nodes, FactoryLineStartOptions{Model: l.Model, CursorVariant: step.CursorVariantOverride}, step.CursorChoices)
	if err != nil {
		return l.rejectStepAdmission(tx, order, stepIndex, receiptID, err)
	}

	canvas, err := FindCanvasInTransaction(tx, l.OrganizationID, step.AppID)
	if err != nil {
		return nil, err
	}

	runInput, err := factoryWorkOrderRunInput(tx, order)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	run := &CanvasRun{
		ID:         receiptID,
		WorkflowID: step.AppID,
		NodeID:     step.Entrypoint,
		VersionID:  liveVersion.ID,
		Callbacks: datatypes.JSONSlice[core.RunCallback]{
			{
				When: core.RunCallbackWhenPending,
				On:   core.RunCallbackOnEntry,
				Hook: "onMessage",
			},
		},
		Input:     NewJSONValue(runInput),
		State:     CanvasRunStatePending,
		CreatedAt: &now,
		UpdatedAt: &now,
	}

	stageKey, stageName := step.StageKey, step.StageName
	if stageKey == "" {
		stageKey = fmt.Sprintf("phase-%d", stepIndex)
	}
	if stage, ok := l.StageByKey(stageKey); ok {
		stageName = stage.Name
		if display, ok := l.StageByKey(stage.AgentDisplayKey); ok {
			stageKey, stageName = display.Key, display.Name
		}
	}
	if err := run.SetFactoryStage(tx, l.FactoryID, l.LineID, l.WorkOrderID, stageKey, stageName); err != nil {
		return nil, err
	}

	if steps[stepIndex].captureNewCursorChoices(resolvedChoices) {
		if err := tx.Model(l).UpdateColumn("steps", l.Steps).Error; err != nil {
			return nil, err
		}
	}
	if len(resolvedChoices) > 0 {
		snapshot := run.FactoryContext.Data()
		snapshot.CursorChoices = resolvedChoices
		run.FactoryContext = factoryRunContext(snapshot)
	}
	if err := tx.Create(run).Error; err != nil {
		return nil, err
	}

	execution := &FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: l.OrganizationID,
		FactoryID:      l.FactoryID,
		WorkOrderID:    order.ID,
		LineID:         l.LineID,
		LineDispatchID: l.ID,
		StepIndex:      stepIndex,
		StepName:       canvas.Name,
		RunID:          &run.ID,
		Status:         FactoryWorkOrderExecutionStatusPending,
		Result:         "",
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if err := tx.Clauses(clause.Returning{}).Create(execution).Error; err != nil {
		return nil, err
	}

	if err := l.RecordStepExecutionCreated(tx, order, execution, run); err != nil {
		return nil, err
	}
	notes, err := order.StatusNotes()
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(notes, func(note FactoryWorkOrderStatusNote) bool { return note.Key == subscriptionAdmissionStatusNoteKey }) {
		if err := order.ClearStatusNote(tx, subscriptionAdmissionStatusNoteKey); err != nil {
			return nil, err
		}
	}

	return &FactoryLineStepResult{
		Run:       run,
		Execution: execution,
	}, nil
}

func (l *FactoryWorkOrderLineDispatch) RecordStepExecutionQueued(
	tx *gorm.DB,
	order *FactoryWorkOrder,
	item *FactoryWorkOrderQueueItem,
	step *FactoryLineStep,
) error {
	data := factory.LineStepExecutionQueued{
		StepName: item.StepName,
		Order:    order.Ref(),
		Line:     l.Ref(),
		App:      &factory.AppRef{ID: step.AppID, Name: item.StepName},
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}

	event := &FactoryWorkOrderEvent{
		ID:          uuid.New(),
		WorkOrderID: order.ID,
		Type:        factory.EventTypeLineStepExecutionQueued,
		Data:        datatypes.JSON(jsonData),
		CreatedAt:   time.Now(),
	}

	return tx.Create(event).Error
}

func (l *FactoryWorkOrderLineDispatch) RecordStepExecutionCreated(
	tx *gorm.DB,
	order *FactoryWorkOrder,
	execution *FactoryWorkOrderExecution,
	run *CanvasRun,
) error {
	data := factory.LineStepExecutionCreated{
		StepName: execution.StepName,
		Order:    order.Ref(),
		Line:     l.Ref(),
		App:      &factory.AppRef{ID: run.WorkflowID, Name: execution.StepName},
		Run:      &factory.RunRef{ID: run.ID, State: run.State},
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}

	event := &FactoryWorkOrderEvent{
		ID:          uuid.New(),
		WorkOrderID: order.ID,
		Type:        factory.EventTypeLineStepExecutionCreated,
		Data:        datatypes.JSON(jsonData),
		CreatedAt:   time.Now(),
	}

	return tx.Create(event).Error
}

// Reactivate opens a finished traversal again so a later step can start
// on the same history. No-op if the dispatch is already active.
func (l *FactoryWorkOrderLineDispatch) Reactivate(tx *gorm.DB) error {
	if l.State != FactoryWorkOrderLineDispatchStateFinished {
		return nil
	}

	now := time.Now()
	l.State = FactoryWorkOrderLineDispatchStateActive
	l.Result = ""
	l.FinishedAt = nil
	l.UpdatedAt = now

	return tx.Model(l).Updates(map[string]any{
		"state":       l.State,
		"result":      l.Result,
		"finished_at": nil,
		"updated_at":  l.UpdatedAt,
	}).Error
}

func (l *FactoryWorkOrderLineDispatch) EnterStage(tx *gorm.DB, stageKey string) error {
	if l.CurrentStageKey == stageKey {
		return nil
	}

	now := time.Now()
	l.CurrentStageKey = stageKey
	l.UpdatedAt = now
	return tx.Model(l).Updates(map[string]any{
		"current_stage_key": stageKey,
		"updated_at":        now,
	}).Error
}

func (l *FactoryWorkOrderLineDispatch) Finish(tx *gorm.DB, result string) error {
	if l.State == FactoryWorkOrderLineDispatchStateFinished {
		return nil
	}

	now := time.Now()
	l.State = FactoryWorkOrderLineDispatchStateFinished
	l.Result = result
	l.UpdatedAt = now
	l.FinishedAt = &now

	return tx.Model(l).Updates(map[string]any{
		"state":       l.State,
		"result":      l.Result,
		"updated_at":  l.UpdatedAt,
		"finished_at": l.FinishedAt,
	}).Error
}

// AbandonActiveLineDispatch finishes the current traversal as cancelled
// so a new dispatch can start. No-op when no active dispatch exists. The
// return lists every step this abandon started, because the traversal
// releases its parallelism slots and waiters move in. The caller must
// publish those runs after commit.
func (o *FactoryWorkOrder) AbandonActiveLineDispatch(tx *gorm.DB) ([]*FactoryLineStepResult, error) {
	if err := o.dropQueuedLineWork(tx); err != nil {
		return nil, err
	}

	dispatch, err := o.FindActiveLineDispatch(tx)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	// Release before finish, so every path takes the line admission lock
	// before the dispatch row and the two cannot deadlock.
	released, err := dispatch.releaseOpenWorkFrom(tx, 0)
	if err != nil {
		return nil, err
	}

	if err := dispatch.Finish(tx, CanvasRunResultCancelled); err != nil {
		return nil, err
	}

	return released, nil
}

// RetryLineStep starts stepIndex again on a traversal that already ran
// earlier steps. It does not open a new dispatch, so earlier steps stay
// on the same history. The second return includes admitted runs and failed
// attempts, including waiters this retry admitted. The caller publishes
// runs and task refreshes after commit.
func (o *FactoryWorkOrder) RetryLineStep(tx *gorm.DB, line *FactoryLine, stepIndex int, startOptions ...FactoryLineStartOptions) (*FactoryLineStepResult, []*FactoryLineStepResult, error) {
	if stepIndex < 0 {
		return nil, nil, ErrFactoryLineStepOutOfRange
	}

	byOrder, err := ListWorkOrderLineDispatchesByWorkOrderIDs(tx, []uuid.UUID{o.ID})
	if err != nil {
		return nil, nil, err
	}

	var onLine []FactoryWorkOrderLineDispatchRecord
	for _, record := range byOrder[o.ID] {
		if record.LineID == line.ID {
			onLine = append(onLine, record)
		}
	}

	// The order never ran this line, so there is no history to keep. A
	// traversal on another line is still the one active traversal of the
	// order, so it must end before the new one opens.
	var options FactoryLineStartOptions
	if len(startOptions) > 0 {
		options = startOptions[0]
	}
	target := pickDispatchForStepRetry(onLine, stepIndex)
	if target == nil {
		var subscriptions lineDispatchSubscriptions
		steps, err := line.ExecutionPlan(tx)
		if err != nil {
			return nil, nil, err
		}
		if stepIndex >= len(steps) {
			return nil, nil, ErrFactoryLineStepOutOfRange
		}
		if options.ValidatePlan != nil {
			if err := options.ValidatePlan(steps, stepIndex, options.Model, options.ThinkingLevel, false); err != nil {
				return nil, nil, err
			}
		}
		abandoned, err := o.AbandonActiveLineDispatch(tx)
		if err != nil {
			return nil, nil, err
		}

		_, results, err := line.dispatchStageWithOptions(tx, o, stepIndex, options, &subscriptions)
		if err != nil {
			return nil, nil, err
		}
		var result *FactoryLineStepResult
		if len(results) > 0 {
			result = results[0]
		}

		return result, append(abandoned, lineStepExecutionResults(results...)...), nil
	}
	return o.retrySavedLineStep(tx, target, stepIndex, options, false)
}

// LockLineStepRetry confirms that the source is the latest retryable failure on the current traversal.
// Hold the work order lock and keep this transaction open through the retry.
func (o *FactoryWorkOrder) LockLineStepRetry(tx *gorm.DB, source *FactoryWorkOrderExecution) (*FactoryWorkOrderLineDispatch, error) {
	if source.RunID == nil || source.WorkOrderID != o.ID || source.FactoryID != o.FactoryID || source.OrganizationID != o.OrganizationID {
		return nil, ErrFactoryWorkOrderExecutionNotFound
	}
	if !o.IsOpen() {
		return nil, &LineStepRetryConflict{Message: "The task is not open. Use the task action to start it again."}
	}
	// The finalizer takes the run lock before the line and dispatch locks.
	run, err := LockCanvasRunInTransaction(tx, *source.RunID)
	if err != nil {
		return nil, err
	}
	if run.State != CanvasRunStateFinished {
		return nil, &LineStepRetryConflict{Message: "The run is active. Wait for it to finish before you retry it."}
	}
	if _, err := lockFactoryLineForStepAdmission(tx, source.LineID); err != nil {
		return nil, err
	}
	target, err := LockWorkOrderLineDispatch(tx, source.LineDispatchID)
	if err != nil {
		return nil, err
	}
	if target.WorkOrderID != o.ID || target.FactoryID != o.FactoryID || target.LineID != source.LineID {
		return nil, ErrFactoryWorkOrderExecutionNotFound
	}
	if source.StepIndex < 0 || source.StepIndex >= len(target.Steps) || target.Steps[source.StepIndex].AppID != run.WorkflowID {
		return nil, ErrFactoryLineStepOutOfRange
	}
	if err := target.checkLatestStepAttempt(tx, source); err != nil {
		return nil, err
	}
	latest, err := o.LatestLineDispatch(tx)
	if err != nil {
		return nil, err
	}
	if latest.ID != target.ID {
		return nil, &LineStepRetryConflict{Message: "The task has a newer traversal. Retry a run from that traversal."}
	}
	active, err := o.FindActiveLineDispatch(tx)
	if err == nil && active.ID != target.ID {
		return nil, ErrFactoryWorkOrderLineDispatchActive
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	current, err := FindWorkOrderExecutionByRunID(tx, run.ID)
	if err != nil {
		return nil, err
	}
	if current.Status != FactoryWorkOrderExecutionStatusFinished {
		return nil, &LineStepRetryConflict{Message: "Wait for the task step to finish before you retry the run."}
	}
	if current.Result != CanvasRunResultFailed {
		return nil, &LineStepRetryConflict{Message: "Only failed task steps can be retried."}
	}
	otherStage, err := target.retryStageChanged(tx, current)
	if err != nil {
		return nil, err
	}
	if otherStage {
		if target.IsActive() {
			return nil, &LineStepRetryConflict{Message: "You cannot retry this run while another stage is active."}
		}
		return nil, &LineStepRetryConflict{Message: "The task is no longer in this stage. Retry a run from its current stage."}
	}
	return target, nil
}

// RetryLockedLineStep replaces only the requested step on the locked traversal.
func (l *FactoryWorkOrderLineDispatch) RetryLockedLineStep(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int, options FactoryLineStartOptions) (*FactoryLineStepResult, []*FactoryLineStepResult, error) {
	return order.retrySavedLineStep(tx, l, stepIndex, options, true)
}

type LineStepRetryConflict struct{ Message string }

func (e *LineStepRetryConflict) Error() string { return e.Message }

func (l *FactoryWorkOrderLineDispatch) retryStageChanged(tx *gorm.DB, source *FactoryWorkOrderExecution) (bool, error) {
	if l.CurrentStageKey != "" {
		return l.CurrentStageKey != l.StepStageKey(source.StepIndex), nil
	}
	// Older traversals may have named stages without a current key. A step
	// with no stage key is its own stage.
	start, end := l.StageStepRange(source.StepIndex)
	otherStage := tx.Where("(step_index < ? OR step_index >= ?)", start, end).Session(&gorm.Session{})
	open, err := l.HasOpenWork(otherStage)
	if err != nil || open {
		return open, err
	}
	var newer int64
	err = otherStage.Model(&FactoryWorkOrderExecution{}).
		Where("line_dispatch_id = ? AND (run_id IS NOT NULL OR result = ?)", l.ID, CanvasRunResultFailed).
		Where("(created_at, id) > (?, ?)", source.CreatedAt, source.ID).
		Count(&newer).Error
	return newer > 0, err
}

func (l *FactoryWorkOrderLineDispatch) checkLatestStepAttempt(tx *gorm.DB, source *FactoryWorkOrderExecution) error {
	step := l.Steps[source.StepIndex]
	var newer struct {
		ID     uuid.UUID
		Queued bool
	}
	// Only an admitted run or a live queue item can replace the retry target.
	// Use the step snapshot on newer traversals because line edits can move steps.
	err := tx.Raw(`
		WITH attempts AS (
			SELECT id, run_id, line_dispatch_id, step_index, created_at, false AS queued
			FROM factory_work_order_executions WHERE work_order_id = @order AND line_id = @line
			  AND run_id IS NOT NULL
			UNION ALL
			SELECT id, NULL, line_dispatch_id, step_index, created_at, true
			FROM factory_work_order_queue_items WHERE work_order_id = @order AND line_id = @line
		)
		SELECT COALESCE(a.run_id, a.id) AS id, a.queued FROM attempts a
		JOIN factory_work_order_line_dispatches d ON d.id = a.line_dispatch_id
		WHERE (d.id = @dispatch AND a.step_index = @index AND (a.created_at, a.id) > (@created, @attempt))
		   OR ((d.created_at, d.id) > (@dispatch_created, @dispatch)
		       AND d.steps->a.step_index->>'app_id' = @app
		       AND d.steps->a.step_index->>'entrypoint' = @entrypoint
		       AND (@stage = '' OR COALESCE(d.steps->a.step_index->>'stage_key', '') IN ('', @stage)))
		ORDER BY d.created_at DESC, d.id DESC, a.created_at DESC, a.id DESC LIMIT 1`,
		map[string]any{"order": l.WorkOrderID, "line": l.LineID, "dispatch": l.ID, "index": source.StepIndex,
			"created": source.CreatedAt, "attempt": source.ID, "app": step.AppID.String(), "entrypoint": step.Entrypoint,
			"stage": step.StageKey, "dispatch_created": l.CreatedAt}).Scan(&newer).Error
	if err != nil || newer.ID == uuid.Nil {
		return err
	}
	if newer.Queued {
		return &LineStepRetryConflict{Message: fmt.Sprintf("A newer attempt is queued as %s.", newer.ID)}
	}
	return &LineStepRetryConflict{Message: fmt.Sprintf("A newer attempt exists: %s.", newer.ID)}
}

func (o *FactoryWorkOrder) retrySavedLineStep(tx *gorm.DB, target *FactoryWorkOrderLineDispatch, stepIndex int, options FactoryLineStartOptions, exactStep bool) (*FactoryLineStepResult, []*FactoryLineStepResult, error) {
	if stepIndex >= len(target.Steps) {
		return nil, nil, ErrFactoryLineStepOutOfRange
	}
	stageKey := target.Steps[stepIndex].StageKey
	stageStart, stageEnd := target.StageStepRange(stepIndex)
	canvasStage := slices.ContainsFunc(target.StagesValue(), func(stage FactoryLineStage) bool {
		return stage.Key == stageKey && stage.Kind == FactoryLineStagePhase && stage.StepIndex == nil
	})
	// Old snapshots can have execution keys without stage metadata.
	parallelStage := canvasStage || stageEnd-stageStart > 1 || (len(target.Stages) == 0 && strings.HasPrefix(stageKey, "custom-"))
	enteringStage := target.CurrentStageKey != "" && target.CurrentStageKey != stageKey
	restartStage := !exactStep && parallelStage && enteringStage
	startIndex := stepIndex
	if restartStage {
		startIndex, _ = target.StageStepRange(stepIndex)
	}
	if options.ValidatePlan != nil {
		if err := options.ValidatePlan(target.Steps, startIndex, target.Model, target.ThinkingLevel, true); err != nil {
			return nil, nil, err
		}
	}
	var subscriptions lineDispatchSubscriptions
	for _, step := range target.Steps[startIndex:] {
		if err := subscriptions.validateStep(tx, o, step, target); err != nil {
			return nil, nil, err
		}
	}

	var started []*FactoryLineStepResult
	if !exactStep {
		active, err := o.FindActiveLineDispatch(tx)
		if err == nil && active.ID != target.ID {
			started, err = o.AbandonActiveLineDispatch(tx)
			if err != nil {
				return nil, nil, err
			}
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, err
		}
	}

	// Release before reactivate, so every path takes the line admission
	// lock before the dispatch row and the two cannot deadlock.
	var released []*FactoryLineStepResult
	var err error
	if parallelStage && !restartStage {
		released, err = target.releaseOpenWorkForCustomRetry(tx, stepIndex)
	} else {
		released, err = target.releaseOpenWorkFrom(tx, startIndex)
	}
	if err != nil {
		return nil, nil, err
	}
	started = append(started, released...)

	if err := target.Reactivate(tx); err != nil {
		return nil, nil, err
	}
	if err := target.EnterStage(tx, stageKey); err != nil {
		return nil, nil, err
	}
	if restartStage {
		results, startErr := target.startStage(tx, o, startIndex, &subscriptions)
		if startErr != nil {
			return nil, nil, startErr
		}
		if len(results) == 0 {
			return nil, started, nil
		}
		return results[0], append(started, lineStepExecutionResults(results...)...), nil
	}

	result, err := target.enqueueOrStartStep(tx, o, stepIndex, &subscriptions)
	if err != nil {
		return nil, nil, err
	}

	return result, append(started, lineStepExecutionResults(result)...), nil
}

func lineStepExecutionResults(results ...*FactoryLineStepResult) []*FactoryLineStepResult {
	var started []*FactoryLineStepResult
	for _, result := range results {
		if result != nil && result.Execution != nil {
			started = append(started, result)
		}
	}
	return started
}

// releaseOpenWorkFrom cancels the open work this traversal holds at
// stepIndex and later, then admits the waiters that the freed
// parallelism slots let in. The caller must publish the returned runs
// after commit.
func (l *FactoryWorkOrderLineDispatch) releaseOpenWorkFrom(tx *gorm.DB, stepIndex int) ([]*FactoryLineStepResult, error) {
	if err := l.settleOpenWorkRange(tx, stepIndex, len(l.Steps)); err != nil {
		return nil, err
	}

	var started []*FactoryLineStepResult
	for index := stepIndex; index < len(l.Steps); index++ {
		admitted, err := AdmitQueuedForStep(tx, l.LineID, l.Steps[index].AppID, l.Steps[index].StageKey)
		if err != nil {
			return nil, err
		}
		started = append(started, lineStepExecutionResults(admitted...)...)
	}

	return started, nil
}

// releaseOpenWorkForCustomRetry restarts one automation without interrupting
// its sibling automations in the same stage. Work in later stages cannot stay
// open because it could advance the traversal independently of the retry.
func (l *FactoryWorkOrderLineDispatch) releaseOpenWorkForCustomRetry(tx *gorm.DB, stepIndex int) ([]*FactoryLineStepResult, error) {
	_, stageEnd := l.StageStepRange(stepIndex)
	if err := l.settleOpenWorkRange(tx, stepIndex, stepIndex+1); err != nil {
		return nil, err
	}
	if err := l.settleOpenWorkRange(tx, stageEnd, len(l.Steps)); err != nil {
		return nil, err
	}

	indices := []int{stepIndex}
	for index := stageEnd; index < len(l.Steps); index++ {
		indices = append(indices, index)
	}

	var started []*FactoryLineStepResult
	for _, index := range indices {
		admitted, err := AdmitQueuedForStep(tx, l.LineID, l.Steps[index].AppID, l.Steps[index].StageKey)
		if err != nil {
			return nil, err
		}
		started = append(started, lineStepExecutionResults(admitted...)...)
	}
	return started, nil
}

func (l *FactoryWorkOrderLineDispatch) settleOpenWorkRange(tx *gorm.DB, start, end int) error {
	if start >= end {
		return nil
	}
	if err := l.cancelQueuedSteps(tx, start, end); err != nil {
		return err
	}

	var executions []FactoryWorkOrderExecution
	err := tx.
		Where("line_dispatch_id = ? AND step_index >= ? AND step_index < ?", l.ID, start, end).
		Where("status IN ?", []string{
			FactoryWorkOrderExecutionStatusPending,
			FactoryWorkOrderExecutionStatusRunning,
		}).
		Find(&executions).Error
	if err != nil {
		return err
	}

	for i := range executions {
		if err := executions[i].MarkFinished(tx, CanvasRunResultCancelled); err != nil {
			return err
		}
	}

	return nil
}

func pickDispatchForStepRetry(records []FactoryWorkOrderLineDispatchRecord, stepIndex int) *FactoryWorkOrderLineDispatch {
	for i := len(records) - 1; i >= 0; i-- {
		if dispatchHasEarlierStep(records[i], stepIndex) {
			dispatch := records[i].FactoryWorkOrderLineDispatch
			return &dispatch
		}
	}
	if len(records) == 0 {
		return nil
	}
	dispatch := records[len(records)-1].FactoryWorkOrderLineDispatch
	return &dispatch
}

func dispatchHasEarlierStep(record FactoryWorkOrderLineDispatchRecord, stepIndex int) bool {
	if stepIndex <= 0 {
		return true
	}
	for _, execution := range record.Executions {
		if execution.StepIndex < stepIndex {
			return true
		}
	}
	return false
}

// FindActiveLineDispatch is a single indexed lookup ("does an active
// traversal exist for this work order") replacing a scan over child
// executions by status.
func (o *FactoryWorkOrder) HasLineDispatch(tx *gorm.DB) (bool, error) {
	if o == nil {
		return false, nil
	}
	var count int64
	err := tx.Model(&FactoryWorkOrderLineDispatch{}).
		Where("work_order_id = ?", o.ID).
		Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (o *FactoryWorkOrder) FindActiveLineDispatch(tx *gorm.DB) (*FactoryWorkOrderLineDispatch, error) {
	var dispatch FactoryWorkOrderLineDispatch
	err := o.activeLineDispatchQuery(tx).First(&dispatch).Error
	if err != nil {
		return nil, err
	}

	return &dispatch, nil
}

// TryLockActiveLineDispatch locks the active traversal without waiting.
func (o *FactoryWorkOrder) TryLockActiveLineDispatch(tx *gorm.DB) error {
	var dispatch FactoryWorkOrderLineDispatch
	return o.activeLineDispatchQuery(tx).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		First(&dispatch).Error
}

// StartCustomStageAutomation admits required work on the captured traversal.
// The line lock serializes admission; the dispatch lock serializes completion.
func (o *FactoryWorkOrder) StartCustomStageAutomation(tx *gorm.DB, appID uuid.UUID, stageKey string) (*FactoryLineStepResult, error) {
	if !o.IsOpen() {
		return nil, errors.New("the task is not in this custom stage")
	}
	var dispatch FactoryWorkOrderLineDispatch
	if err := tx.Where("work_order_id = ?", o.ID).Order("created_at DESC").Order("id DESC").First(&dispatch).Error; err != nil {
		return nil, err
	}
	if _, err := lockFactoryLineForStepAdmission(tx, dispatch.LineID); err != nil {
		return nil, err
	}
	locked, err := LockWorkOrderLineDispatch(tx, dispatch.ID)
	if err != nil {
		return nil, err
	}
	if locked.CurrentStageKey != stageKey {
		return nil, errors.New("the task is not in this custom stage")
	}
	for index, step := range locked.Steps {
		if step.AppID != appID || step.StageKey != stageKey {
			continue
		}
		if step.StartMode != "manual" && !step.ManualStart {
			return nil, errors.New("this stage automation does not use manual start")
		}
		var subscriptions lineDispatchSubscriptions
		if err := subscriptions.requireExecutionOwner(tx, o); err != nil {
			return nil, err
		}
		if err := subscriptions.validateStep(tx, o, step, locked); err != nil {
			return nil, err
		}
		var queued int64
		if err := tx.Model(&FactoryWorkOrderQueueItem{}).Where("line_dispatch_id = ? AND step_index = ?", locked.ID, index).Count(&queued).Error; err != nil {
			return nil, err
		}
		if queued > 0 {
			return nil, errors.New("this automation is already queued")
		}
		var latest FactoryWorkOrderExecution
		err := tx.Where("line_dispatch_id = ? AND step_index = ?", locked.ID, index).Order("created_at DESC").Order("id DESC").First(&latest).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil && (latest.Status != FactoryWorkOrderExecutionStatusFinished || latest.Result == CanvasRunResultPassed) {
			return nil, errors.New("this automation is already started or passed")
		}
		if err := locked.Reactivate(tx); err != nil {
			return nil, err
		}
		return locked.enqueueOrStartStep(tx, o, index, &subscriptions)
	}
	return nil, errors.New("this automation is not required in the current dispatch")
}

// ensureNoActiveLineDispatch returns ErrFactoryWorkOrderLineDispatchActive
// if the work order has an active traversal, nil otherwise.
func (o *FactoryWorkOrder) ensureNoActiveLineDispatch(tx *gorm.DB) error {
	_, err := o.FindActiveLineDispatch(tx)
	if err == nil {
		return ErrFactoryWorkOrderLineDispatchActive
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	return err
}

func (o *FactoryWorkOrder) activeLineDispatchQuery(tx *gorm.DB) *gorm.DB {
	return tx.Where("work_order_id = ?", o.ID).Where("state = ?", FactoryWorkOrderLineDispatchStateActive)
}

func FindWorkOrderLineDispatch(tx *gorm.DB, id uuid.UUID) (*FactoryWorkOrderLineDispatch, error) {
	var dispatch FactoryWorkOrderLineDispatch
	err := tx.Where("id = ?", id).First(&dispatch).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderLineDispatchNotFound
		}
		return nil, err
	}

	return &dispatch, nil
}

// LockWorkOrderLineDispatch reads the traversal with a row lock. The
// finalizer takes it before it decides how the traversal continues, so a
// rerun cannot reactivate the traversal and start a step between the
// open-work check and the state change.
func LockWorkOrderLineDispatch(tx *gorm.DB, id uuid.UUID) (*FactoryWorkOrderLineDispatch, error) {
	var dispatch FactoryWorkOrderLineDispatch
	err := tx.
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", id).
		First(&dispatch).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderLineDispatchNotFound
		}
		return nil, err
	}

	return &dispatch, nil
}

// HasOpenWork reports whether a step of the traversal is queued, pending,
// or running. A traversal with open work has a live owner: it must not
// finish, and no other step run may advance it.
func (l *FactoryWorkOrderLineDispatch) HasOpenWork(tx *gorm.DB) (bool, error) {
	var executions int64
	err := tx.
		Model(&FactoryWorkOrderExecution{}).
		Where("line_dispatch_id = ?", l.ID).
		Where("status IN ?", []string{
			FactoryWorkOrderExecutionStatusPending,
			FactoryWorkOrderExecutionStatusRunning,
		}).
		Count(&executions).
		Error
	if err != nil {
		return false, err
	}
	if executions > 0 {
		return true, nil
	}

	var queued int64
	err = tx.
		Model(&FactoryWorkOrderQueueItem{}).
		Where("line_dispatch_id = ?", l.ID).
		Count(&queued).
		Error
	if err != nil {
		return false, err
	}

	return queued > 0, nil
}

func (l *FactoryWorkOrderLineDispatch) StageStepRange(stepIndex int) (int, int) {
	steps := []FactoryLineStep(l.Steps)
	if stepIndex < 0 || stepIndex >= len(steps) {
		return stepIndex, stepIndex
	}
	stageKey := steps[stepIndex].StageKey
	if stageKey == "" {
		return stepIndex, stepIndex + 1
	}
	start := stepIndex
	for start > 0 && steps[start-1].StageKey == stageKey {
		start--
	}
	end := stepIndex + 1
	for end < len(steps) && steps[end].StageKey == stageKey {
		end++
	}
	return start, end
}

func (l *FactoryWorkOrderLineDispatch) StageResult(tx *gorm.DB, stepIndex int) (string, error) {
	start, end := l.StageStepRange(stepIndex)
	var executions []FactoryWorkOrderExecution
	if err := tx.
		Where("line_dispatch_id = ? AND step_index >= ? AND step_index < ?", l.ID, start, end).
		Order("created_at DESC").
		Order("id DESC").
		Find(&executions).Error; err != nil {
		return "", err
	}

	latestByStep := make(map[int]FactoryWorkOrderExecution, end-start)
	for _, execution := range executions {
		if _, exists := latestByStep[execution.StepIndex]; !exists {
			latestByStep[execution.StepIndex] = execution
		}
	}
	for index := start; index < end; index++ {
		execution, ok := latestByStep[index]
		if !ok || execution.Status != FactoryWorkOrderExecutionStatusFinished {
			return "", nil
		}
		if execution.Result != CanvasRunResultPassed {
			return execution.Result, nil
		}
	}
	return CanvasRunResultPassed, nil
}

func (l *FactoryWorkOrderLineDispatch) StepStageKey(stepIndex int) string {
	steps := []FactoryLineStep(l.Steps)
	if stepIndex < 0 || stepIndex >= len(steps) {
		return ""
	}
	return steps[stepIndex].StageKey
}

// FactoryWorkOrderLineDispatchRecord is a line dispatch with its child step
// executions — and, when the dispatch is waiting for step admission, its
// queue item — preloaded, as used by the serialization layer.
type FactoryWorkOrderLineDispatchRecord struct {
	FactoryWorkOrderLineDispatch
	Executions []FactoryWorkOrderExecutionRecord
	QueueItem  *FactoryWorkOrderQueueItemRecord
}

// ListWorkOrderLineDispatchesByWorkOrderIDs bulk-loads line dispatches (with
// their step executions) for the given work orders, keyed by work order id.
// Dispatches for a given order are ordered oldest-first, matching how
// re-dispatches of the same line should render as separate, ordered
// traversals.
func ListWorkOrderLineDispatchesByWorkOrderIDs(
	tx *gorm.DB,
	workOrderIDs []uuid.UUID,
) (map[uuid.UUID][]FactoryWorkOrderLineDispatchRecord, error) {
	result := make(map[uuid.UUID][]FactoryWorkOrderLineDispatchRecord, len(workOrderIDs))
	if len(workOrderIDs) == 0 {
		return result, nil
	}

	var dispatches []FactoryWorkOrderLineDispatch
	err := tx.
		Where("work_order_id IN ?", workOrderIDs).
		Order("created_at ASC").
		Order("id ASC").
		Find(&dispatches).
		Error
	if err != nil {
		return nil, err
	}

	dispatchIDs := make([]uuid.UUID, len(dispatches))
	for i := range dispatches {
		dispatchIDs[i] = dispatches[i].ID
	}

	executionsByDispatchID, err := ListFactoryWorkOrderExecutionsByLineDispatchIDs(tx, dispatchIDs)
	if err != nil {
		return nil, err
	}

	queueItemsByDispatchID, err := ListFactoryWorkOrderQueueItemsByLineDispatchIDs(tx, dispatchIDs)
	if err != nil {
		return nil, err
	}

	for i := range dispatches {
		dispatch := dispatches[i]
		record := FactoryWorkOrderLineDispatchRecord{
			FactoryWorkOrderLineDispatch: dispatch,
			Executions:                   executionsByDispatchID[dispatch.ID],
		}
		if queueItem, ok := queueItemsByDispatchID[dispatch.ID]; ok {
			record.QueueItem = &queueItem
		}
		result[dispatch.WorkOrderID] = append(result[dispatch.WorkOrderID], record)
	}

	return result, nil
}

// WorkOrderIsWaitingAfterPassedStage reports the backend invariant used by the
// Verify board: an open task whose latest line traversal has no active step and
// whose furthest step passed.
func WorkOrderIsWaitingAfterPassedStage(tx *gorm.DB, workOrderID uuid.UUID) (bool, error) {
	var order FactoryWorkOrder
	if err := tx.Where("id = ?", workOrderID).First(&order).Error; err != nil {
		return false, err
	}
	return order.IsWaitingAfterPassedStage(tx)
}

func (o *FactoryWorkOrder) IsWaitingAfterPassedStage(tx *gorm.DB) (bool, error) {
	if o == nil || o.State != FactoryWorkOrderStateOpen {
		return false, nil
	}
	grouped, err := ListWorkOrderLineDispatchesByWorkOrderIDs(tx, []uuid.UUID{o.ID})
	if err != nil {
		return false, err
	}
	dispatches := grouped[o.ID]
	if len(dispatches) == 0 {
		return false, nil
	}
	current := dispatches[len(dispatches)-1]
	if current.CurrentStageKey != "" && current.CurrentStageKey != CanvasColumnKeyVerify {
		return false, nil
	}
	if current.QueueItem != nil {
		return false, nil
	}
	executions := current.Executions
	if len(executions) == 0 {
		return current.CurrentStageKey == CanvasColumnKeyVerify &&
			current.State == FactoryWorkOrderLineDispatchStateFinished &&
			current.Result == CanvasRunResultPassed, nil
	}
	furthest := executions[0].FactoryWorkOrderExecution
	for i := range executions {
		execution := executions[i].FactoryWorkOrderExecution
		if execution.Status == FactoryWorkOrderExecutionStatusPending ||
			execution.Status == FactoryWorkOrderExecutionStatusRunning {
			return false, nil
		}
		if execution.StepIndex > furthest.StepIndex ||
			(execution.StepIndex == furthest.StepIndex && execution.UpdatedAt.After(furthest.UpdatedAt)) {
			furthest = execution
		}
	}
	return furthest.Status == FactoryWorkOrderExecutionStatusFinished &&
		furthest.Result == CanvasRunResultPassed, nil
}

// WorkOrderBoardColumn is the board column that currently shows this task.
// An archived task is not on the board.
func WorkOrderBoardColumn(tx *gorm.DB, order *FactoryWorkOrder) (string, error) {
	if order == nil {
		return "", nil
	}
	switch order.State {
	case FactoryWorkOrderStateDraft:
		return CanvasColumnKeyBacklog, nil
	case FactoryWorkOrderStateClosed:
		if order.Result == FactoryWorkOrderResultArchived {
			return "", nil
		}
		return CanvasColumnKeyDone, nil
	case FactoryWorkOrderStateOpen:
		inVerify, err := order.IsWaitingAfterPassedStage(tx)
		if err != nil {
			return "", err
		}
		if inVerify {
			return CanvasColumnKeyVerify, nil
		}
		return CanvasColumnKeyImplement, nil
	default:
		return "", nil
	}
}

// rejectStepAdmission records a failed attempt without a run for confirmed
// subscription failures. Contention and database errors still abort the
// caller's transaction so the preceding completion can retry unchanged.
func (l *FactoryWorkOrderLineDispatch) rejectStepAdmission(tx *gorm.DB, order *FactoryWorkOrder, stepIndex int, receiptID uuid.UUID, admissionErr error) (*FactoryLineStepResult, error) {
	if !IsPermanentSubscriptionAdmissionError(admissionErr) {
		return nil, admissionErr
	}
	canvas, err := FindCanvasInTransaction(tx, l.OrganizationID, l.Steps[stepIndex].AppID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	execution := &FactoryWorkOrderExecution{
		ID:             receiptID,
		OrganizationID: l.OrganizationID,
		FactoryID:      l.FactoryID,
		WorkOrderID:    order.ID,
		LineID:         l.LineID,
		LineDispatchID: l.ID,
		StepIndex:      stepIndex,
		StepName:       canvas.Name,
		Status:         FactoryWorkOrderExecutionStatusFinished,
		Result:         CanvasRunResultFailed,
		CreatedAt:      now,
		UpdatedAt:      now,
		FinishedAt:     &now,
	}
	if err := tx.Create(execution).Error; err != nil {
		return nil, err
	}
	if err := l.Finish(tx, CanvasRunResultFailed); err != nil {
		return nil, err
	}
	if _, err := order.SetStatusNote(tx, FactoryWorkOrderStatusNoteParams{
		Key:      subscriptionAdmissionStatusNoteKey,
		Headline: "Task could not start",
		Body:     admissionErr.Error(),
	}); err != nil {
		return nil, err
	}
	return &FactoryLineStepResult{Execution: execution}, nil
}

func (l *FactoryWorkOrderLineDispatch) startInitialStage(
	tx *gorm.DB,
	order *FactoryWorkOrder,
	fallbackStepIndex int,
	subscriptions *lineDispatchSubscriptions,
) ([]*FactoryLineStepResult, error) {
	stage, ok := l.StageByKey(l.CurrentStageKey)
	if !ok {
		return l.startStage(tx, order, fallbackStepIndex, subscriptions)
	}

	for {
		if stepIndex, found := l.FirstStepIndexForStage(stage.Key); found {
			return l.startStage(tx, order, stepIndex, subscriptions)
		}
		if !stage.AutoAdvanceEnabled() {
			return nil, l.Finish(tx, CanvasRunResultPassed)
		}
		next, found := l.NextStageAfter(stage.Key)
		if !found || next.Kind == FactoryLineStageDone {
			return nil, l.Finish(tx, CanvasRunResultPassed)
		}
		if err := l.EnterStage(tx, next.Key); err != nil {
			return nil, err
		}
		stage = next
	}
}

// initialStageKey is the stage a dispatch enters first. The first start of a
// task enters the first stage after Backlog, so an empty stage before the
// first automation can still stop the task. A rerun enters the step's stage.
func initialStageKey(stages []FactoryLineStage, key string, firstStart bool) string {
	if !firstStart || key == "" {
		return key
	}
	for _, stage := range stages {
		if stage.Key == key || stage.Kind == FactoryLineStageDone {
			return key
		}
		if stage.Kind != FactoryLineStageBacklog {
			return stage.Key
		}
	}
	return key
}
