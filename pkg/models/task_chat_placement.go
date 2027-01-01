package models

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TaskChatPlacement is the result of moving a task so one automation can start.
// Started is set when the automation is a line step. StartCanvas is set when
// the caller must emit a canvas event. Other entry and leave automations do
// not start.
type TaskChatPlacement struct {
	FromStage     string
	ToStage       string
	Moved         bool
	Started       *FactoryLineStepResult
	Admitted      []*FactoryLineStepResult
	Cancellations []*RunCancellationResult
	StartCanvas   bool
	CanvasID      uuid.UUID
}

// TaskChatStartPreview describes a start before it runs.
type TaskChatStartPreview struct {
	InLine      bool
	StepIndex   int
	OwnerStage  string
	StageKind   string
	SideEffects TaskChatSideEffects
	WritesPR    bool
}

// PreviewTaskChatStart computes the side effects of starting appID.
// It does not change the task.
func (o *FactoryWorkOrder) PreviewTaskChatStart(tx *gorm.DB, appID uuid.UUID) (*TaskChatStartPreview, error) {
	plan, err := o.planTaskChatStart(tx, appID)
	if err != nil || plan == nil {
		return nil, err
	}
	return &TaskChatStartPreview{
		InLine:      plan.InLine,
		StepIndex:   plan.Index,
		OwnerStage:  plan.Stage.Key,
		StageKind:   plan.Stage.Kind,
		SideEffects: plan.Effects,
	}, nil
}

// PreviewTaskChatMove computes the side effects of moving the task to a stage.
// stageRef is a stage key or a stage name. It does not change the task.
func (o *FactoryWorkOrder) PreviewTaskChatMove(tx *gorm.DB, stageRef string) (*TaskChatStartPreview, error) {
	line, dispatch, err := o.placementLine(tx)
	if err != nil {
		return nil, err
	}
	if line == nil {
		return nil, ErrFactoryTaskMoveInvalid
	}
	steps, stages, err := placementPlan(tx, line, dispatch)
	if err != nil {
		return nil, err
	}
	stage, found := matchPlacementStage(stages, stageRef)
	if !found {
		return nil, ErrFactoryTaskMoveInvalid
	}
	from := placementCurrentStage(o, dispatch, stages)
	effects := TaskChatSideEffects{FromStage: from, ToStage: stage.Key, ToStageName: stage.Name}
	if err := o.previewPlanningCancellation(tx, stage, &effects); err != nil {
		return nil, err
	}
	if from != stage.Key {
		if err := o.previewPlacementCancellation(tx, dispatch, &effects); err != nil {
			return nil, err
		}
		if stage.Kind == FactoryLineStageDone {
			if err := o.previewCloseCancellation(tx, &effects); err != nil {
				return nil, err
			}
		}
		for _, step := range steps {
			if step.StageKey == stage.Key && step.StartMode != "manual" {
				effects.EntryAutomationIDs = append(effects.EntryAutomationIDs, step.AppID.String())
			}
		}
	}
	landed, ids, closes := walkAutoAdvance(stages, steps, stage)
	if landed.Key != stage.Key {
		effects.AutoAdvanceStage = landed.Key
		effects.AutoAdvanceStageName = landed.Name
		effects.AutoAdvanceAutomationIDs = ids
		effects.AutoAdvanceCloses = closes
	}
	return &TaskChatStartPreview{OwnerStage: stage.Key, StageKind: stage.Kind, SideEffects: effects}, nil
}

func matchPlacementStage(stages []FactoryLineStage, stageRef string) (FactoryLineStage, bool) {
	stageRef = strings.TrimSpace(stageRef)
	if stage, found := stageByKey(stages, stageRef); found {
		return stage, true
	}
	for _, stage := range stages {
		if strings.EqualFold(stage.Name, stageRef) || strings.EqualFold(stage.Key, stageRef) {
			return stage, true
		}
	}
	return FactoryLineStage{}, false
}

// PlaceAutomation moves the task to the automation's stage when needed and
// starts only that automation when it is a line step.
func (o *FactoryWorkOrder) PlaceAutomation(tx *gorm.DB, appID uuid.UUID, actor *uuid.UUID) (*TaskChatPlacement, error) {
	if err := o.TaskChatActionsAllowed(tx); err != nil {
		return nil, err
	}
	plan, err := o.planTaskChatStart(tx, appID)
	if err != nil {
		return nil, err
	}
	result := &TaskChatPlacement{CanvasID: appID, StartCanvas: plan.StartCanvas, FromStage: plan.From, ToStage: plan.Stage.Key}
	model := ""
	if plan.Dispatch != nil {
		model = plan.Dispatch.Model
	}
	if err := o.ValidateSubscriptionCanvasModels(tx, appID, model); err != nil {
		return nil, err
	}
	if plan.Line == nil || (!plan.InLine && plan.Stage.Key == "") {
		return result, nil
	}
	dispatch, err := lockTaskChatPlacement(tx, o, plan.Line.ID, plan.Dispatch)
	if err != nil {
		return nil, err
	}
	plan.Dispatch = dispatch
	if dispatch != nil {
		busy, busyErr := stepIsBusy(tx, dispatch.ID, plan.Index)
		if busyErr != nil {
			return nil, busyErr
		}
		if busy {
			return nil, ErrTaskChatAutomationActive
		}
	}
	if plan.Stage.Kind == FactoryLineStageBacklog {
		return o.placeBacklogAutomation(tx, plan, dispatch, actor, result)
	}
	if dispatch == nil && plan.Stage.Key != "" {
		dispatch, err = createPlacementDispatch(tx, plan.Line, o, plan.Steps, plan.Stages, plan.Stage.Key)
		if err != nil {
			return nil, err
		}
	} else if dispatch != nil && plan.From != plan.Stage.Key && plan.Stage.Key != "" {
		if err := o.cancelPlacementWork(tx, dispatch, actor, result); err != nil {
			return nil, err
		}
		if err := dispatch.EnterStage(tx, plan.Stage.Key); err != nil {
			return nil, err
		}
	}
	if plan.From != plan.Stage.Key && plan.Stage.Key != "" {
		result.Moved = true
	}
	if err := o.applyPlacementState(tx, dispatch, plan.Stage, actor); err != nil {
		return nil, err
	}
	if plan.Index < 0 || plan.Stage.Kind == FactoryLineStageDone {
		result.StartCanvas = plan.Index < 0 && plan.Stage.Kind != FactoryLineStageDone
		return result, nil
	}
	if err := dispatch.Reactivate(tx); err != nil {
		return nil, err
	}
	if running, runErr := o.ExclusiveWriterStillRunning(tx, appID); runErr != nil {
		return nil, runErr
	} else if running {
		return nil, ErrTaskChatAutomationActive
	}
	started, err := dispatch.EnqueueOrStartStep(tx, o, plan.Index)
	if err != nil {
		return nil, err
	}
	if err := dispatch.markPlacementStep(tx, plan.Index); err != nil {
		return nil, err
	}
	result.Started = started
	result.StartCanvas = false
	return result, nil
}

// placeBacklogAutomation runs a Backlog column app without leaving an
// active traversal. A later Start can dispatch the line.
func (o *FactoryWorkOrder) placeBacklogAutomation(tx *gorm.DB, plan *taskChatStartPlan, dispatch *FactoryWorkOrderLineDispatch, actor *uuid.UUID, result *TaskChatPlacement) (*TaskChatPlacement, error) {
	if dispatch != nil {
		if plan.From != plan.Stage.Key {
			if err := o.cancelPlacementWork(tx, dispatch, actor, result); err != nil {
				return nil, err
			}
			if err := dispatch.EnterStage(tx, plan.Stage.Key); err != nil {
				return nil, err
			}
		}
		if err := dispatch.Finish(tx, CanvasRunResultCancelled); err != nil {
			return nil, err
		}
	}
	if plan.From != plan.Stage.Key && plan.Stage.Key != "" {
		result.Moved = true
	}
	if err := o.applyPlacementState(tx, nil, plan.Stage, actor); err != nil {
		return nil, err
	}
	result.StartCanvas = true
	return result, nil
}

// SettleTaskChatAutomation stops one active automation so it can start again.
// Sibling automations in the stage stay. The acting user is stored on the
// cancellation.
func (o *FactoryWorkOrder) SettleTaskChatAutomation(tx *gorm.DB, appID uuid.UUID, actor *uuid.UUID) ([]*RunCancellationResult, []*FactoryLineStepResult, error) {
	plan, err := o.planTaskChatStart(tx, appID)
	if err != nil || plan == nil {
		return nil, nil, err
	}
	if plan.Index < 0 || plan.Line == nil || plan.Dispatch == nil {
		cancelled, err := o.cancelOpenCanvasRuns(tx, appID, actor)
		return cancelled, nil, err
	}
	dispatch, err := lockTaskChatPlacement(tx, o, plan.Line.ID, plan.Dispatch)
	if err != nil {
		return nil, nil, err
	}
	var cancelled []*RunCancellationResult
	var executions []FactoryWorkOrderExecution
	if err := tx.Where("line_dispatch_id = ? AND step_index = ? AND status IN ?", dispatch.ID, plan.Index, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).Find(&executions).Error; err != nil {
		return nil, nil, err
	}
	for _, execution := range executions {
		if execution.RunID == nil {
			continue
		}
		run, err := FindUnscopedCanvasRun(tx, *execution.RunID)
		if err != nil {
			return nil, nil, err
		}
		result, err := run.RequestCancellation(tx, actor)
		if err != nil {
			return nil, nil, err
		}
		cancelled = append(cancelled, result)
	}
	admitted, err := dispatch.releaseOpenWorkForCustomRetry(tx, plan.Index)
	if err != nil {
		return nil, nil, err
	}
	return cancelled, admitted, nil
}

type taskChatStartPlan struct {
	Line        *FactoryLine
	Dispatch    *FactoryWorkOrderLineDispatch
	Steps       []FactoryLineStep
	Stages      []FactoryLineStage
	Stage       FactoryLineStage
	Index       int
	InLine      bool
	StartCanvas bool
	From        string
	Effects     TaskChatSideEffects
}

func (o *FactoryWorkOrder) planTaskChatStart(tx *gorm.DB, appID uuid.UUID) (*taskChatStartPlan, error) {
	line, dispatch, err := o.placementLine(tx)
	if err != nil {
		return nil, err
	}
	plan := &taskChatStartPlan{Line: line, Dispatch: dispatch, Index: -1, StartCanvas: true}
	if line == nil {
		return plan, nil
	}
	steps, stages, err := placementPlan(tx, line, dispatch)
	if err != nil {
		return nil, err
	}
	plan.Steps = steps
	plan.Stages = stages
	index, stageKey, found := findPlacementStep(steps, appID)
	if found {
		stage, ok := stageByKey(stages, stageKey)
		if !ok {
			return nil, fmt.Errorf("%w: destination stage not found", ErrFactoryTaskMoveInvalid)
		}
		plan.Index = index
		plan.InLine = true
		plan.Stage = stage
		plan.StartCanvas = false
	} else {
		canvas, canvasErr := FindCanvasInTransaction(tx, o.OrganizationID, appID)
		if canvasErr != nil {
			return nil, canvasErr
		}
		if canvas.ColumnKey == nil || strings.TrimSpace(*canvas.ColumnKey) == "" {
			return plan, nil
		}
		stage, ok := stageByKey(stages, *canvas.ColumnKey)
		if !ok && *canvas.ColumnKey == CanvasColumnKeyImplement {
			for _, candidate := range stages {
				if candidate.Kind == FactoryLineStagePhase && candidate.StepIndex != nil && *candidate.StepIndex == 0 {
					stage, ok = candidate, true
					break
				}
			}
		}
		if !ok {
			return nil, fmt.Errorf("%w: destination stage not found", ErrFactoryTaskMoveInvalid)
		}
		plan.Stage = stage
		plan.StartCanvas = stage.Kind != FactoryLineStageDone
	}
	plan.From = placementCurrentStage(o, dispatch, stages)
	plan.Effects = previewSideEffects(plan.From, plan.Stage, stages, steps)
	if err := o.previewPlanningCancellation(tx, plan.Stage, &plan.Effects); err != nil {
		return nil, err
	}
	if plan.Stage.Key != "" && plan.From != plan.Stage.Key {
		if err := o.previewPlacementCancellation(tx, dispatch, &plan.Effects); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (o *FactoryWorkOrder) placementLine(tx *gorm.DB) (*FactoryLine, *FactoryWorkOrderLineDispatch, error) {
	dispatch, err := o.LatestLineDispatch(tx)
	if err != nil && !errors.Is(err, ErrFactoryWorkOrderLineDispatchNotFound) {
		return nil, nil, err
	}
	factory, err := FindFactory(tx, o.OrganizationID, o.FactoryID)
	if err != nil {
		return nil, nil, err
	}
	if dispatch != nil {
		line, lineErr := factory.FindLine(tx, dispatch.LineID)
		return line, dispatch, lineErr
	}
	lines, err := factory.ListLines(tx)
	if err != nil {
		return nil, nil, err
	}
	if len(lines) == 0 {
		return nil, nil, nil
	}
	for index := range lines {
		for _, stage := range lines[index].StagesValue() {
			if stage.Kind == FactoryLineStageBacklog {
				return &lines[index], nil, nil
			}
		}
	}
	return &lines[0], nil, nil
}

func placementPlan(tx *gorm.DB, line *FactoryLine, dispatch *FactoryWorkOrderLineDispatch) ([]FactoryLineStep, []FactoryLineStage, error) {
	if dispatch != nil && len(dispatch.Steps) > 0 {
		return []FactoryLineStep(dispatch.Steps), dispatch.StagesValue(), nil
	}
	steps, err := line.ExecutionPlan(tx)
	if err != nil {
		return nil, nil, err
	}
	stages, err := line.executionStages(tx)
	if err != nil {
		return nil, nil, err
	}
	return steps, stages, nil
}

func findPlacementStep(steps []FactoryLineStep, appID uuid.UUID) (int, string, bool) {
	for index, step := range steps {
		if step.AppID == appID {
			return index, step.StageKey, true
		}
	}
	return -1, "", false
}

func stageByKey(stages []FactoryLineStage, key string) (FactoryLineStage, bool) {
	for _, stage := range stages {
		if stage.Key == key {
			return stage, true
		}
	}
	return FactoryLineStage{}, false
}

func placementCurrentStage(order *FactoryWorkOrder, dispatch *FactoryWorkOrderLineDispatch, stages []FactoryLineStage) string {
	if dispatch != nil && dispatch.CurrentStageKey != "" {
		return dispatch.CurrentStageKey
	}
	if order != nil && order.State == FactoryWorkOrderStateDraft {
		for _, stage := range stages {
			if stage.Kind == FactoryLineStageBacklog {
				return stage.Key
			}
		}
	}
	return ""
}

// previewPlanningCancellation lists the Planning runs that stop when the
// action takes the draft out of Backlog.
func (o *FactoryWorkOrder) previewPlanningCancellation(tx *gorm.DB, stage FactoryLineStage, effects *TaskChatSideEffects) error {
	if o.State != FactoryWorkOrderStateDraft || stage.Key == "" || stage.Kind == FactoryLineStageBacklog {
		return nil
	}
	runs, err := o.unfinishedPlanningRuns(tx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.State != CanvasRunStateCancelling {
			effects.addCancelledRun(run.ID)
		}
	}
	return nil
}

// previewCloseCancellation lists the open runs of the task in any stage. Closing
// the task stops all of them. The assistant run is not task work.
func (o *FactoryWorkOrder) previewCloseCancellation(tx *gorm.DB, effects *TaskChatSideEffects) error {
	runs, err := o.ListRuns(tx)
	if err != nil {
		return err
	}
	factoryModel, err := FindFactory(tx, o.OrganizationID, o.FactoryID)
	if err != nil {
		return err
	}
	for _, run := range runs {
		assistant := factoryModel.AssistantCanvasID != nil && *factoryModel.AssistantCanvasID == run.WorkflowID
		if !assistant && run.State != CanvasRunStateFinished && run.State != CanvasRunStateCancelling {
			effects.addCancelledRun(run.ID)
		}
	}
	return nil
}

func (effects *TaskChatSideEffects) addCancelledRun(runID uuid.UUID) {
	id := runID.String()
	if !slices.Contains(effects.CancelsRunIDs, id) {
		effects.CancelsRunIDs = append(effects.CancelsRunIDs, id)
		slices.Sort(effects.CancelsRunIDs)
	}
}

// openStageAppRuns returns the open runs of column apps in the stage that the
// task leaves. These runs have no line execution. Backlog keeps its apps: a
// normal start does not stop them.
func (o *FactoryWorkOrder) openStageAppRuns(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch) ([]CanvasRun, error) {
	if dispatch == nil {
		return nil, nil
	}
	stage, ok := stageByKey(dispatch.StagesValue(), dispatch.CurrentStageKey)
	if !ok || stage.Kind == FactoryLineStageBacklog || stage.Kind == FactoryLineStageDone {
		return nil, nil
	}
	columns := []string{stage.Key}
	if stage.Kind == FactoryLineStagePhase && stage.StepIndex != nil && *stage.StepIndex == 0 {
		columns = append(columns, CanvasColumnKeyImplement)
	}
	runs, err := o.ListRuns(tx)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		if run.State != CanvasRunStateFinished && run.State != CanvasRunStateCancelling {
			ids = append(ids, run.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var open []CanvasRun
	err = tx.Model(&CanvasRun{}).Select("workflow_runs.*").
		Joins("JOIN workflows ON workflows.id = workflow_runs.workflow_id").
		Where("workflow_runs.id IN ? AND workflows.column_key IN ?", ids, columns).
		Order("workflow_runs.id").Find(&open).Error
	return open, err
}

// cancelStageAppRuns stops the runs that openStageAppRuns lists. The caller
// holds the locks on the task's runs.
func (o *FactoryWorkOrder) cancelStageAppRuns(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, actor *uuid.UUID) ([]*RunCancellationResult, error) {
	runs, err := o.openStageAppRuns(tx, dispatch)
	if err != nil {
		return nil, err
	}
	cancelled := make([]*RunCancellationResult, 0, len(runs))
	for i := range runs {
		result, err := runs[i].RequestCancellation(tx, actor)
		if err != nil {
			return nil, err
		}
		cancelled = append(cancelled, result)
	}
	return cancelled, nil
}

func (o *FactoryWorkOrder) previewPlacementCancellation(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, effects *TaskChatSideEffects) error {
	if dispatch == nil {
		return nil
	}
	var executions []FactoryWorkOrderExecution
	if err := tx.Where("line_dispatch_id = ? AND status IN ?", dispatch.ID, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).
		Find(&executions).Error; err != nil {
		return err
	}
	for _, execution := range executions {
		if execution.RunID != nil {
			effects.addCancelledRun(*execution.RunID)
		}
	}
	appRuns, err := o.openStageAppRuns(tx, dispatch)
	if err != nil {
		return err
	}
	for _, run := range appRuns {
		effects.addCancelledRun(run.ID)
	}
	return dispatch.queuedSteps(tx, 0, len(dispatch.Steps)).Order("id").Pluck("id", &effects.CancelsQueueItemIDs).Error
}

func previewSideEffects(from string, stage FactoryLineStage, stages []FactoryLineStage, steps []FactoryLineStep) TaskChatSideEffects {
	effects := TaskChatSideEffects{
		FromStage:     from,
		FromStageName: stageNameByKey(stages, from),
		ToStage:       stage.Key,
		ToStageName:   stage.Name,
	}
	landed, ids, closes := walkAutoAdvance(stages, steps, stage)
	if landed.Key == "" || landed.Key == stage.Key {
		return effects
	}
	effects.AutoAdvanceStage = landed.Key
	effects.AutoAdvanceStageName = landed.Name
	effects.AutoAdvanceAutomationIDs = ids
	effects.AutoAdvanceCloses = closes
	return effects
}

// walkAutoAdvance follows the same empty-stage walk as execution.
// It stops on a stage that starts work, a stage that does not advance, or Done.
func walkAutoAdvance(stages []FactoryLineStage, steps []FactoryLineStep, stage FactoryLineStage) (FactoryLineStage, []string, bool) {
	// A Backlog automation leaves the task in Backlog. A person or auto-start
	// moves it later.
	if stage.Kind == FactoryLineStageBacklog {
		return stage, nil, false
	}
	cursor := stage
	for {
		if !cursor.AutoAdvanceEnabled() {
			return cursor, nil, false
		}
		next, found := nextStage(stages, cursor.Key)
		if !found {
			return cursor, nil, false
		}
		var ids []string
		for _, step := range steps {
			if step.StageKey == next.Key && step.StartMode != "manual" {
				ids = append(ids, step.AppID.String())
			}
		}
		if stageHasSteps(steps, next.Key) || next.Kind == FactoryLineStageDone || !next.AutoAdvanceEnabled() {
			return next, ids, next.Kind == FactoryLineStageDone
		}
		cursor = next
	}
}

// stageHasSteps reports a stage that execution will enter and then stop on.
// Manual steps count. An empty stage does not.
func stageHasSteps(steps []FactoryLineStep, key string) bool {
	for _, step := range steps {
		if step.StageKey == key {
			return true
		}
	}
	return false
}

func stageNameByKey(stages []FactoryLineStage, key string) string {
	for _, stage := range stages {
		if stage.Key == key {
			return stage.Name
		}
	}
	return ""
}

func nextStage(stages []FactoryLineStage, key string) (FactoryLineStage, bool) {
	for index, stage := range stages {
		if stage.Key == key && index+1 < len(stages) {
			return stages[index+1], true
		}
	}
	return FactoryLineStage{}, false
}

// TaskChatAutomationActive reports a pending or running execution of appID.
func (o *FactoryWorkOrder) TaskChatAutomationActive(tx *gorm.DB, appID uuid.UUID) (bool, error) {
	preview, err := o.PreviewTaskChatStart(tx, appID)
	if err != nil || preview == nil {
		return false, err
	}
	if !preview.InLine {
		return o.HasOpenCanvasRun(tx, appID)
	}
	_, dispatch, err := o.placementLine(tx)
	if err != nil || dispatch == nil {
		return false, err
	}
	busy, err := stepIsBusy(tx, dispatch.ID, preview.StepIndex)
	return busy, err
}

// HasOpenCanvasRun reports a run of this canvas that has not finished for the task.
func (o *FactoryWorkOrder) HasOpenCanvasRun(tx *gorm.DB, canvasID uuid.UUID) (bool, error) {
	runs, err := o.OpenCanvasRuns(tx, canvasID)
	return len(runs) > 0, err
}

// OpenCanvasRuns lists unfinished runs of this canvas for the task.
func (o *FactoryWorkOrder) OpenCanvasRuns(tx *gorm.DB, canvasID uuid.UUID) ([]CanvasRun, error) {
	if o == nil || tx == nil || canvasID == uuid.Nil {
		return nil, nil
	}
	var runs []CanvasRun
	err := tx.Where("workflow_id = ? AND state <> ?", canvasID, CanvasRunStateFinished).
		Where(`factory_context->>'workOrderId' = ? OR id IN (
			SELECT author_run_id FROM task_chat_messages
			WHERE author_run_id IS NOT NULL AND kind = ? AND chat_id IN (
				SELECT id FROM task_chats WHERE work_order_id = ?
			)
		)`, o.ID.String(), TaskChatMessageRunEvent, o.ID).
		Order("id").
		Find(&runs).Error
	return runs, err
}

// cancelOpenCanvasRuns stops the open runs of a column app. The task's runs
// are locked first, in the same order as other chat actions.
func (o *FactoryWorkOrder) cancelOpenCanvasRuns(tx *gorm.DB, canvasID uuid.UUID, actor *uuid.UUID) ([]*RunCancellationResult, error) {
	if err := o.LockOpenTaskChatRuns(tx); err != nil {
		return nil, err
	}
	runs, err := o.OpenCanvasRuns(tx, canvasID)
	if err != nil {
		return nil, err
	}
	cancelled := make([]*RunCancellationResult, 0, len(runs))
	for i := range runs {
		if runs[i].State == CanvasRunStateCancelling {
			continue
		}
		result, err := runs[i].RequestCancellation(tx, actor)
		if err != nil {
			return nil, err
		}
		cancelled = append(cancelled, result)
	}
	return cancelled, nil
}

// ExclusiveWriterStillRunning reports an exclusive pull request writer of
// this automation that has not been asked to stop.
func (o *FactoryWorkOrder) ExclusiveWriterStillRunning(tx *gorm.DB, appID uuid.UUID) (bool, error) {
	if o == nil || tx == nil || appID == uuid.Nil {
		return false, nil
	}
	var count int64
	err := tx.Model(&FactoryPullRequestRun{}).
		Joins("JOIN factory_pull_requests ON factory_pull_requests.id = factory_pull_request_runs.pull_request_id").
		Joins("JOIN workflow_runs ON workflow_runs.id = factory_pull_request_runs.run_id").
		Where("factory_pull_requests.work_order_id = ? AND factory_pull_request_runs.access = ? AND workflow_runs.workflow_id = ? AND workflow_runs.state NOT IN ?",
			o.ID, FactoryPullRequestAccessExclusive, appID, []string{CanvasRunStateFinished, CanvasRunStateCancelling}).
		Count(&count).Error
	return count > 0, err
}

func stepIsBusy(tx *gorm.DB, dispatchID uuid.UUID, index int) (bool, error) {
	if index < 0 || dispatchID == uuid.Nil {
		return false, nil
	}
	var executions int64
	err := tx.Model(&FactoryWorkOrderExecution{}).
		Where("line_dispatch_id = ? AND step_index = ? AND status IN ?", dispatchID, index, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).
		Count(&executions).Error
	if err != nil {
		return false, err
	}
	var queued int64
	err = tx.Model(&FactoryWorkOrderQueueItem{}).
		Where("line_dispatch_id = ? AND step_index = ?", dispatchID, index).
		Count(&queued).Error
	if err != nil {
		return false, err
	}
	return executions+queued > 0, nil
}

func lockTaskChatPlacement(tx *gorm.DB, order *FactoryWorkOrder, lineID uuid.UUID, dispatch *FactoryWorkOrderLineDispatch) (*FactoryWorkOrderLineDispatch, error) {
	if err := order.LockOpenTaskChatRuns(tx); err != nil {
		return nil, err
	}
	if lineID != uuid.Nil {
		if _, err := lockFactoryLineForStepAdmission(tx, lineID); err != nil {
			return nil, err
		}
	}
	if dispatch != nil {
		locked, err := LockWorkOrderLineDispatch(tx, dispatch.ID)
		if err != nil {
			return nil, err
		}
		dispatch = locked
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", order.ID).First(order).Error; err != nil {
		return nil, err
	}
	return dispatch, nil
}

// LockTaskChatExecution acquires run and admission locks before the chat lock.
// Finalization can hold both while appending chat events for any task on the line.
func (o *FactoryWorkOrder) LockTaskChatExecution(tx *gorm.DB) error {
	if err := o.LockOpenTaskChatRuns(tx); err != nil {
		return err
	}
	line, _, err := o.placementLine(tx)
	if err != nil || line == nil {
		return err
	}
	_, err = lockFactoryLineForStepAdmission(tx, line.ID)
	return err
}

// LockOpenTaskChatRuns locks the task's runs in id order and does not wait.
// MoveToStage uses the same order so a finalizer and a chat action cannot
// deadlock.
func (o *FactoryWorkOrder) LockOpenTaskChatRuns(tx *gorm.DB) error {
	runs, err := o.ListRuns(tx)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	var lockedRuns []CanvasRun
	return tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id IN ?", ids).Order("id").Find(&lockedRuns).Error
}

func (l *FactoryWorkOrderLineDispatch) markPlacementStep(tx *gorm.DB, startedIndex int) error {
	if l == nil || startedIndex < 0 {
		return nil
	}
	l.PlacementStepIndex = &startedIndex
	return tx.Model(l).Update("placement_step_index", startedIndex).Error
}

func createPlacementDispatch(tx *gorm.DB, line *FactoryLine, order *FactoryWorkOrder, steps []FactoryLineStep, stages []FactoryLineStage, stageKey string) (*FactoryWorkOrderLineDispatch, error) {
	if _, err := lockFactoryLineForStepAdmission(tx, line.ID); err != nil {
		return nil, err
	}
	now := time.Now()
	dispatch := &FactoryWorkOrderLineDispatch{
		ID:              uuid.New(),
		OrganizationID:  line.OrganizationID,
		FactoryID:       line.FactoryID,
		WorkOrderID:     order.ID,
		LineID:          line.ID,
		LineName:        line.Name,
		Steps:           datatypes.JSONSlice[FactoryLineStep](steps),
		Stages:          datatypes.JSONSlice[FactoryLineStage](stages),
		State:           FactoryWorkOrderLineDispatchStateActive,
		CurrentStageKey: stageKey,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := dispatch.create(tx); err != nil {
		return nil, err
	}
	return dispatch, nil
}

func (o *FactoryWorkOrder) cancelPlacementWork(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, actor *uuid.UUID, result *TaskChatPlacement) error {
	if err := o.LockOpenTaskChatRuns(tx); err != nil {
		return err
	}
	if _, err := lockFactoryLineForStepAdmission(tx, dispatch.LineID); err != nil {
		return err
	}
	locked, err := LockWorkOrderLineDispatch(tx, dispatch.ID)
	if err != nil {
		return err
	}
	*dispatch = *locked
	var openExecutions []FactoryWorkOrderExecution
	if err := tx.Where("line_dispatch_id = ? AND status IN ?", dispatch.ID, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).Find(&openExecutions).Error; err != nil {
		return err
	}
	for _, execution := range openExecutions {
		if execution.RunID == nil {
			continue
		}
		run, err := FindUnscopedCanvasRun(tx, *execution.RunID)
		if err != nil {
			return err
		}
		cancelled, err := run.RequestCancellation(tx, actor)
		if err != nil {
			return err
		}
		result.Cancellations = append(result.Cancellations, cancelled)
	}
	appRuns, err := o.cancelStageAppRuns(tx, dispatch, actor)
	if err != nil {
		return err
	}
	result.Cancellations = append(result.Cancellations, appRuns...)
	admitted, err := dispatch.releaseOpenWorkFrom(tx, 0)
	if err != nil {
		return err
	}
	result.Admitted = admitted
	return nil
}

func (o *FactoryWorkOrder) applyPlacementState(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, stage FactoryLineStage, actor *uuid.UUID) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", o.ID).First(o).Error; err != nil {
		return err
	}
	switch stage.Kind {
	case FactoryLineStageBacklog:
		if o.State == FactoryWorkOrderStateDraft {
			return nil
		}
		_, err := o.UpdateStatus(tx, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateDraft, Actor: actor, SkipSame: true})
		return err
	case FactoryLineStageDone:
		if dispatch != nil {
			if err := dispatch.Finish(tx, CanvasRunResultPassed); err != nil {
				return err
			}
		}
		_, err := o.UpdateStatus(tx, FactoryWorkOrderStatusUpdate{
			ToState: FactoryWorkOrderStateClosed,
			Result:  FactoryWorkOrderResultCompleted,
			Actor:   actor,
		})
		return err
	default:
		return o.TransitionOnDispatch(tx, actor)
	}
}
