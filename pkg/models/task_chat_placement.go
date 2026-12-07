package models

import (
	"errors"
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
	line, dispatch, err := o.placementLine(tx)
	if err != nil {
		return nil, err
	}
	if line == nil {
		return &TaskChatStartPreview{}, nil
	}
	steps, stages, err := placementPlan(tx, line, dispatch)
	if err != nil {
		return nil, err
	}
	index, stageKey, found := findPlacementStep(steps, appID)
	preview := &TaskChatStartPreview{InLine: found, StepIndex: index}
	if !found {
		canvas, canvasErr := FindCanvasInTransaction(tx, o.OrganizationID, appID)
		if canvasErr != nil {
			return nil, canvasErr
		}
		if canvas.ColumnKey != nil {
			preview.OwnerStage = *canvas.ColumnKey
		}
		return preview, nil
	}
	stage, _ := stageByKey(stages, stageKey)
	preview.OwnerStage = stageKey
	preview.StageKind = stage.Kind
	from := placementCurrentStage(o, dispatch)
	cancels, err := openRunIDs(tx, dispatch)
	if err != nil {
		return nil, err
	}
	preview.SideEffects = previewSideEffects(from, stage, stages, steps, index, cancels)
	return preview, nil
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
	from := placementCurrentStage(o, dispatch)
	effects := TaskChatSideEffects{FromStage: from, ToStage: stage.Key}
	if from != stage.Key {
		cancels, err := openRunIDs(tx, dispatch)
		if err != nil {
			return nil, err
		}
		effects.CancelsRunIDs = cancels
		for _, step := range steps {
			if step.StageKey == stage.Key && step.StartMode != "manual" {
				effects.EntryAutomationIDs = append(effects.EntryAutomationIDs, step.AppID.String())
			}
		}
	}
	if stage.AutoAdvanceEnabled() {
		if next, ok := nextStage(stages, stage.Key); ok {
			effects.AutoAdvanceStage = next.Key
			effects.AutoAdvanceCloses = next.Kind == FactoryLineStageDone
		}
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
	if err := o.TaskChatActionsAllowed(); err != nil {
		return nil, err
	}
	line, dispatch, err := o.placementLine(tx)
	if err != nil {
		return nil, err
	}
	result := &TaskChatPlacement{CanvasID: appID, StartCanvas: true}
	if line == nil {
		return result, nil
	}
	steps, stages, err := placementPlan(tx, line, dispatch)
	if err != nil {
		return nil, err
	}
	index, stageKey, found := findPlacementStep(steps, appID)
	if !found {
		canvas, canvasErr := FindCanvasInTransaction(tx, o.OrganizationID, appID)
		if canvasErr != nil {
			return nil, canvasErr
		}
		if canvas.ColumnKey == nil || *canvas.ColumnKey == "" {
			return result, nil
		}
		stageKey = *canvas.ColumnKey
		index = -1
	} else {
		result.StartCanvas = false
	}
	stage, ok := stageByKey(stages, stageKey)
	if !ok && index >= 0 {
		stage = FactoryLineStage{Key: stageKey, Kind: steps[index].StageKind, Name: steps[index].StageName}
	}
	if dispatch != nil && activeStep(tx, dispatch.ID, index) {
		return nil, ErrTaskChatAutomationActive
	}
	from := placementCurrentStage(o, dispatch)
	result.FromStage = from
	result.ToStage = stage.Key
	if dispatch == nil {
		dispatch, err = createPlacementDispatch(tx, line, o, steps, stages, stage.Key)
		if err != nil {
			return nil, err
		}
	} else if from != stage.Key {
		if err := o.cancelPlacementWork(tx, dispatch, result); err != nil {
			return nil, err
		}
		if err := dispatch.EnterStage(tx, stage.Key); err != nil {
			return nil, err
		}
		result.Moved = true
	}
	if from != stage.Key {
		result.Moved = true
	}
	if err := o.applyPlacementState(tx, dispatch, stage, actor); err != nil {
		return nil, err
	}
	if index < 0 || stage.Kind == FactoryLineStageDone {
		result.StartCanvas = index < 0 && stage.Kind != FactoryLineStageDone
		return result, nil
	}
	if err := dispatch.Reactivate(tx); err != nil {
		return nil, err
	}
	started, err := dispatch.EnqueueOrStartStep(tx, o, index)
	if err != nil {
		return nil, err
	}
	result.Started = started
	result.StartCanvas = false
	return result, nil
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

func placementCurrentStage(order *FactoryWorkOrder, dispatch *FactoryWorkOrderLineDispatch) string {
	if dispatch != nil && dispatch.CurrentStageKey != "" {
		return dispatch.CurrentStageKey
	}
	if order != nil && order.State == FactoryWorkOrderStateDraft {
		return FactoryLineStageBacklog
	}
	return ""
}

func openRunIDs(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch) ([]string, error) {
	if dispatch == nil {
		return nil, nil
	}
	var executions []FactoryWorkOrderExecution
	if err := tx.Where("line_dispatch_id = ? AND status IN ?", dispatch.ID, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).
		Order("run_id ASC").
		Find(&executions).Error; err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(executions))
	for _, execution := range executions {
		if execution.RunID != nil {
			ids = append(ids, execution.RunID.String())
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func previewSideEffects(from string, stage FactoryLineStage, stages []FactoryLineStage, steps []FactoryLineStep, index int, cancels []string) TaskChatSideEffects {
	effects := TaskChatSideEffects{FromStage: from, ToStage: stage.Key}
	if from != "" && from != stage.Key {
		effects.CancelsRunIDs = cancels
	}
	if !stage.AutoAdvanceEnabled() {
		return effects
	}
	next, found := nextStage(stages, stage.Key)
	if !found {
		return effects
	}
	effects.AutoAdvanceStage = next.Key
	if next.Kind == FactoryLineStageDone {
		effects.AutoAdvanceCloses = true
	}
	for _, step := range steps {
		if step.StageKey == next.Key && step.StartMode != "manual" {
			effects.AutoAdvanceAutomationIDs = append(effects.AutoAdvanceAutomationIDs, step.AppID.String())
		}
	}
	return effects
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
	if err != nil || preview == nil || !preview.InLine {
		return false, err
	}
	_, dispatch, err := o.placementLine(tx)
	if err != nil || dispatch == nil {
		return false, err
	}
	return activeStep(tx, dispatch.ID, preview.StepIndex), nil
}

func activeStep(tx *gorm.DB, dispatchID uuid.UUID, index int) bool {
	if index < 0 {
		return false
	}
	var count int64
	err := tx.Model(&FactoryWorkOrderExecution{}).
		Where("line_dispatch_id = ? AND step_index = ? AND status IN ?", dispatchID, index, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).
		Count(&count).Error
	return err == nil && count > 0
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
	if err := tx.Create(dispatch).Error; err != nil {
		return nil, err
	}
	return dispatch, nil
}

func (o *FactoryWorkOrder) cancelPlacementWork(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, result *TaskChatPlacement) error {
	if _, err := lockFactoryLineForStepAdmission(tx, dispatch.LineID); err != nil {
		return err
	}
	locked, err := LockWorkOrderLineDispatch(tx, dispatch.ID)
	if err != nil {
		return err
	}
	*dispatch = *locked
	runs, err := o.ListRuns(tx)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	if len(ids) > 0 {
		var lockedRuns []CanvasRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id IN ?", ids).Order("id").Find(&lockedRuns).Error; err != nil {
			return err
		}
	}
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
		cancelled, err := run.RequestCancellation(tx, nil)
		if err != nil {
			return err
		}
		result.Cancellations = append(result.Cancellations, cancelled)
	}
	admitted, err := dispatch.releaseOpenWorkFrom(tx, 0)
	if err != nil {
		return err
	}
	result.Admitted = admitted
	return nil
}

func (o *FactoryWorkOrder) applyPlacementState(tx *gorm.DB, dispatch *FactoryWorkOrderLineDispatch, stage FactoryLineStage, actor *uuid.UUID) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("id = ?", o.ID).First(o).Error; err != nil {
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
