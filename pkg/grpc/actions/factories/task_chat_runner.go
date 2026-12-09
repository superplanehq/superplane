package factories

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// TaskChatAutomationView is one automation the assistant can see.
type TaskChatAutomationView struct {
	ManifestID   string   `json:"manifest_id"`
	CanvasID     string   `json:"canvas_id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	StageID      string   `json:"stage_id,omitempty"`
	StageName    string   `json:"stage_name,omitempty"`
	RunContext   string   `json:"run_context"`
	TriggerModes []string `json:"trigger_modes,omitempty"`
	CanRun       bool     `json:"can_run"`
	Reason       string   `json:"reason,omitempty"`
	WritesPR     bool     `json:"writes_pr"`
}

// ListTaskChatAutomations reads automations from the workspace configuration.
func ListTaskChatAutomations(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder) ([]TaskChatAutomationView, error) {
	canvases, err := factoryModel.ListCanvases(tx)
	if err != nil {
		return nil, err
	}
	var rows []models.FactoryConfigurationAutomation
	if err := tx.Where("factory_id = ?", factoryModel.ID).Find(&rows).Error; err != nil {
		return nil, err
	}
	manifestByCanvas := map[uuid.UUID]string{}
	stageByCanvas := map[uuid.UUID]string{}
	for _, row := range rows {
		manifestByCanvas[row.CanvasID] = row.ManifestID
		stageByCanvas[row.CanvasID] = row.StageKey
	}
	stageNames := taskChatStageNames(tx, factoryModel)
	lineSteps := lineStepCanvasIDs(tx, factoryModel)
	closed := order.TaskChatActionsAllowed() != nil
	views := []TaskChatAutomationView{}
	for i := range canvases {
		canvas := &canvases[i]
		if factoryModel.AssistantCanvasID != nil && canvas.ID == *factoryModel.AssistantCanvasID {
			continue
		}
		if canvas.LiveVersionID == nil {
			continue
		}
		onTask, triggers := canvasTaskRunContext(tx, canvas)
		inLine := lineSteps[canvas.ID]
		stageKey := stageByCanvas[canvas.ID]
		if stageKey == "" && canvas.ColumnKey != nil {
			stageKey = *canvas.ColumnKey
		}
		block := chatStartBlock(tx, canvas, inLine)
		view := TaskChatAutomationView{
			ManifestID:   manifestByCanvas[canvas.ID],
			CanvasID:     canvas.ID.String(),
			Name:         canvas.Name,
			Description:  canvas.Description,
			StageID:      stageKey,
			StageName:    stageNames[stageKey],
			RunContext:   "task",
			TriggerModes: triggers,
			CanRun:       block == "",
			WritesPR:     canvasWritesPullRequest(tx, canvas.ID),
		}
		if view.ManifestID == "" {
			view.ManifestID = canvas.ID.String()
		}
		if reason := block; reason != "" {
			view.CanRun = false
			if !onTask {
				view.RunContext = "workspace"
			}
			view.Reason = reason
		}
		if closed {
			view.CanRun = false
			view.Reason = "Actions are disabled for this task."
		}
		views = append(views, view)
	}
	return views, nil
}

// RunnerTaskChatStart is the assistant start_automation tool.
type RunnerTaskChatStart struct {
	Automation   string
	Instructions string
	RequestID    string
	Intent       string
	OriginID     uuid.UUID
	Revision     datatypes.JSON
	Actor        uuid.UUID
}

// StartTaskChatAutomationFromRunner classifies and runs or proposes a start.
func StartTaskChatAutomationFromRunner(
	ctx context.Context,
	deps IntakeDependencies,
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	input RunnerTaskChatStart,
) (map[string]any, *TaskChatEffects, error) {
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, nil, err
	}
	card, effects, err := prepareTaskChatStart(ctx, deps, tx, factoryModel, order, chat, taskChatStartInput{
		Automation:   input.Automation,
		Instructions: input.Instructions,
		RequestID:    input.RequestID,
		Intent:       input.Intent,
		OriginID:     input.OriginID,
		Revision:     input.Revision,
		Actor:        input.Actor,
		NamedByUser:  input.Intent != models.TaskChatActionIntentInferred,
	})
	if err != nil {
		return nil, nil, err
	}
	message, replay, err := storeTaskChatStartCard(tx, chat, card, input.Actor, input.RequestID)
	if err != nil {
		return nil, nil, err
	}
	if replay {
		effects = nil
	}
	return taskChatActionBody(card, message.ID.String()), effects, nil
}

func taskChatActionBody(card *taskChatCard, messageID string) map[string]any {
	body := map[string]any{"status": card.State, "card_id": messageID}
	if card.State == models.TaskChatActionDone {
		body["status"] = "accepted"
	}
	if card.RunID != "" && (card.State == models.TaskChatActionRunning || card.State == models.TaskChatActionDone) {
		body["run_id"] = card.RunID
		body["status"] = "accepted"
	}
	if card.State == models.TaskChatActionProposed {
		body["status"] = "proposed"
	}
	if len(card.Choices) > 0 && card.State == models.TaskChatActionProposed {
		body["choices"] = card.Choices
	}
	return body
}

// StopTaskChatRunFromRunner stops a run, or stores a card when policy requires it.
func StopTaskChatRunFromRunner(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, runID, originID, actor uuid.UUID, intent string) (map[string]any, *TaskChatEffects, error) {
	if err := order.TaskChatActionsAllowed(); err != nil {
		return nil, nil, err
	}
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, nil, err
	}
	run, err := taskChatRunOnOrder(tx, order, chat, runID)
	if err != nil {
		return nil, nil, err
	}
	startedByChat := chat.CanvasRunID != nil && *chat.CanvasRunID == run.ID
	if !startedByChat {
		request, findErr := models.FindTaskChatRunRequestByRun(tx, run.ID)
		startedByChat = findErr == nil && request != nil
	}
	proposal := models.TaskChatActionProposal{
		Type:                  models.TaskChatActionStopRun,
		Intent:                intent,
		Confirm:               factoryModel.AssistantConfirmMode(),
		NamedByUser:           intent != models.TaskChatActionIntentInferred,
		StopsRunStartedByChat: startedByChat,
	}
	class := models.ClassifyTaskChatAction(proposal)
	card := taskChatCard{
		Class:           class,
		Type:            models.TaskChatActionStopRun,
		RunID:           run.ID.String(),
		Intent:          intent,
		OriginMessageID: originID.String(),
		ActingUserID:    actor.String(),
		NamedByUser:     proposal.NamedByUser,
	}
	if !models.TaskChatActionRunsImmediately(class) {
		card.State = models.TaskChatActionProposed
		message, err := storeTaskChatCard(tx, chat, &card, actor)
		if err != nil {
			return nil, nil, err
		}
		return taskChatActionBody(&card, message.ID.String()), nil, nil
	}
	cancelled, err := run.RequestCancellation(tx, &actor)
	if err != nil {
		return nil, nil, err
	}
	if err := models.StopRunningTaskChatAction(tx, run.ID); err != nil {
		return nil, nil, err
	}
	card.State = models.TaskChatActionDone
	message, err := storeTaskChatCard(tx, chat, &card, actor)
	if err != nil {
		return nil, nil, err
	}
	return taskChatActionBody(&card, message.ID.String()), &TaskChatEffects{Cancellations: []*models.RunCancellationResult{cancelled}}, nil
}

// MoveTaskChatFromRunner moves the task, or stores a card when policy requires it.
func MoveTaskChatFromRunner(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, stage string, originID, actor uuid.UUID, intent string) (map[string]any, *TaskChatEffects, error) {
	if err := order.TaskChatActionsAllowed(); err != nil {
		return nil, nil, err
	}
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, nil, err
	}
	preview, err := order.PreviewTaskChatMove(tx, stage)
	if err != nil {
		return nil, nil, err
	}
	effects := models.TaskChatSideEffects{}
	stageKind := ""
	stageKey := strings.TrimSpace(stage)
	if preview != nil {
		effects = preview.SideEffects
		stageKind = preview.StageKind
		if preview.OwnerStage != "" {
			stageKey = preview.OwnerStage
		}
	}
	proposal := models.TaskChatActionProposal{
		Type:         models.TaskChatActionMoveTask,
		Intent:       intent,
		Confirm:      factoryModel.AssistantConfirmMode(),
		NamedByUser:  intent != models.TaskChatActionIntentInferred,
		ClosesOrDone: stageKind == models.FactoryLineStageDone,
		Reopen:       order.State == models.FactoryWorkOrderStateClosed && stageKind != models.FactoryLineStageDone && stageKind != "",
		SideEffects:  effects,
	}
	class := models.ClassifyTaskChatAction(proposal)
	card := taskChatCard{
		Class:           class,
		Type:            models.TaskChatActionMoveTask,
		Stage:           stageKey,
		Intent:          intent,
		OriginMessageID: originID.String(),
		Fingerprint:     models.TaskChatSideEffectFingerprint(effects),
		SideEffects:     effects,
		ActingUserID:    actor.String(),
		NamedByUser:     proposal.NamedByUser,
	}
	if !models.TaskChatActionRunsImmediately(class) {
		card.State = models.TaskChatActionProposed
		message, err := storeTaskChatCard(tx, chat, &card, actor)
		if err != nil {
			return nil, nil, err
		}
		return taskChatActionBody(&card, message.ID.String()), nil, nil
	}
	moved, err := order.MoveToStage(tx, stageKey, &actor)
	if err != nil {
		return nil, nil, err
	}
	card.State = models.TaskChatActionDone
	started := &TaskChatEffects{Cancellations: moved.Cancellations}
	for _, step := range moved.Started {
		if step != nil && step.Run != nil {
			started.Runs = append(started.Runs, step.Run)
			card.RunID = step.Run.ID.String()
		}
	}
	message, err := storeTaskChatCard(tx, chat, &card, actor)
	if err != nil {
		return nil, nil, err
	}
	return taskChatActionBody(&card, message.ID.String()), started, nil
}

// DescribeTaskChatRun returns one run linked to this task.
func DescribeTaskChatRun(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID) (map[string]any, error) {
	chat, err := models.FindTaskChatByWorkOrder(tx, order.ID)
	if err != nil && !errors.Is(err, models.ErrTaskChatNotFound) {
		return nil, err
	}
	run, err := taskChatRunOnOrder(tx, order, chat, runID)
	if err != nil {
		return nil, err
	}
	versions, err := models.ListArtifactVersionsByRun(tx, order.ID, run.ID)
	if err != nil {
		return nil, err
	}
	versionRows := make([]map[string]any, 0, len(versions))
	for _, version := range versions {
		versionRows = append(versionRows, map[string]any{
			"artifact_id": version.ArtifactID.String(),
			"version":     version.Version,
		})
	}
	checks, err := order.ListChecks(tx)
	if err != nil {
		return nil, err
	}
	checkRows := []map[string]any{}
	for _, check := range checks {
		if check.RunID == nil || *check.RunID != run.ID {
			continue
		}
		checkRows = append(checkRows, map[string]any{"key": check.Key, "name": check.Name, "level": check.Level})
	}
	questions := []map[string]any{}
	if chat != nil {
		messages, listErr := chat.ListMessages(tx, 200)
		if listErr != nil {
			return nil, listErr
		}
		for _, message := range messages {
			if message.Kind != models.TaskChatMessageQuestion || message.AuthorRunID == nil || *message.AuthorRunID != run.ID {
				continue
			}
			questions = append(questions, map[string]any{"id": message.ID.String(), "text": message.Text})
		}
	}
	return map[string]any{
		"id":                run.ID.String(),
		"canvas_id":         run.WorkflowID.String(),
		"state":             run.State,
		"result":            run.Result,
		"artifact_versions": versionRows,
		"checks":            checkRows,
		"questions":         questions,
	}, nil
}

func taskChatRunOnOrder(tx *gorm.DB, order *models.FactoryWorkOrder, chat *models.TaskChat, runID uuid.UUID) (*models.CanvasRun, error) {
	if chat != nil && chat.CanvasRunID != nil && *chat.CanvasRunID == runID {
		return models.FindUnscopedCanvasRun(tx, runID)
	}
	runs, err := order.ListRuns(tx)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		if runs[i].ID == runID {
			return &runs[i], nil
		}
	}
	return nil, models.ErrTaskChatNotFound
}

// AskTaskChatUser stores one open question for the calling run.
func AskTaskChatUser(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID, automationName string, questions []models.TaskChatQuestionInput) (*models.TaskChatMessage, error) {
	if err := order.TaskChatDiscussionAllowed(); err != nil {
		return nil, err
	}
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, err
	}
	if chat.WaitKind == models.TaskChatWaitKindEnded {
		return nil, models.ErrTaskChatReadOnly
	}
	factoryModel := &models.Factory{}
	if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
		return nil, err
	}
	for _, question := range questions {
		for _, option := range question.Options {
			if option.Action == nil || strings.TrimSpace(option.Action.Automation) == "" {
				continue
			}
			canvas, _, err := resolveTaskChatCanvas(tx, factoryModel, option.Action.Automation)
			if err != nil {
				return nil, err
			}
			if reason := automationRunBlock(tx, canvas); reason != "" {
				return nil, errors.New(reason)
			}
		}
	}
	automationID := ""
	if run, err := models.FindUnscopedCanvasRun(tx, runID); err == nil {
		automationID = run.WorkflowID.String()
	}
	return chat.AskQuestions(tx, runID, automationID, automationName, questions)
}

// PostTaskChatRunMessage records a progress note from a run.
func PostTaskChatRunMessage(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID, text string) (*models.TaskChatMessage, error) {
	if err := order.TaskChatDiscussionAllowed(); err != nil {
		return nil, err
	}
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, err
	}
	if chat.WaitKind == models.TaskChatWaitKindEnded {
		return nil, models.ErrTaskChatReadOnly
	}
	return chat.PostRunMessage(tx, runID, text)
}

// SearchTaskChatMessages returns older messages that match the query.
func SearchTaskChatMessages(tx *gorm.DB, order *models.FactoryWorkOrder, query string, before, after time.Time, limit int) ([]models.TaskChatMessage, error) {
	chat, err := models.FindTaskChatByWorkOrder(tx, order.ID)
	if err != nil {
		return nil, err
	}
	messages, err := chat.ListMessagesBefore(tx, before, query, limit)
	if err != nil {
		return nil, err
	}
	kept := make([]models.TaskChatMessage, 0, len(messages))
	for _, message := range messages {
		if taskChatAssistantSearchHit(message) {
			continue
		}
		if !after.IsZero() && !message.CreatedAt.Before(after) {
			continue
		}
		kept = append(kept, message)
	}
	return kept, nil
}

func taskChatAssistantSearchHit(message models.TaskChatMessage) bool {
	if message.Kind != models.TaskChatMessageRunEvent {
		return false
	}
	var payload struct {
		Assistant bool `json:"assistant"`
	}
	_ = json.Unmarshal(message.Data, &payload)
	return payload.Assistant
}

// RecordTaskChatDecision pins a decision the user can see and remove.
func RecordTaskChatDecision(tx *gorm.DB, order *models.FactoryWorkOrder, actor uuid.UUID, text string, sourceID uuid.UUID) (*models.TaskChatMessage, error) {
	if err := order.TaskChatActionsAllowed(); err != nil {
		return nil, err
	}
	if actor == uuid.Nil {
		return nil, models.ErrTaskChatOrigin
	}
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]any{"state": "pinned", "source_message_id": sourceID.String()})
	if err != nil {
		return nil, err
	}
	var source *uuid.UUID
	if sourceID != uuid.Nil {
		source = &sourceID
	}
	var author *uuid.UUID
	if actor != uuid.Nil {
		author = &actor
	}
	return chat.AppendMessage(tx, models.TaskChatMessageInput{
		Kind:         models.TaskChatMessageDecision,
		Text:         strings.TrimSpace(text),
		Data:         data,
		AuthorUserID: author,
		SourceID:     source,
		Delivered:    true,
	})
}
