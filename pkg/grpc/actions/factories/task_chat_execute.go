package factories

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/components/factory"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type taskChatCard struct {
	State           string                     `json:"state"`
	Class           string                     `json:"class"`
	Type            string                     `json:"type"`
	Automation      string                     `json:"automation,omitempty"`
	AutomationName  string                     `json:"automation_name,omitempty"`
	CanvasID        string                     `json:"canvas_id,omitempty"`
	Stage           string                     `json:"stage,omitempty"`
	RunID           string                     `json:"run_id,omitempty"`
	Instructions    string                     `json:"instructions,omitempty"`
	Intent          string                     `json:"intent,omitempty"`
	OriginMessageID string                     `json:"origin_message_id,omitempty"`
	Fingerprint     string                     `json:"fingerprint"`
	SideEffects     models.TaskChatSideEffects `json:"side_effects"`
	ActingUserID    string                     `json:"acting_user_id"`
	RequestID       string                     `json:"request_id,omitempty"`
	Choices         []string                   `json:"choices,omitempty"`
	NamedByUser     bool                       `json:"named_by_user"`
}

type TaskChatEffects struct {
	Events           []models.CanvasEvent
	Cancellations    []*models.RunCancellationResult
	Runs             []*models.CanvasRun
	AssistantStopped bool
	move             *taskChatMove
}

type taskChatStartInput struct {
	Automation    string
	ManifestID    string
	CanvasID      uuid.UUID
	Instructions  string
	RequestID     string
	Intent        string
	OriginID      uuid.UUID
	Revision      datatypes.JSON
	Actor         uuid.UUID
	NamedByUser   bool
	Choice        string
	CardMessageID uuid.UUID
}

// prepareTaskChatStart classifies a start and either runs it or stores a card.
func prepareTaskChatStart(
	ctx context.Context,
	deps IntakeDependencies,
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	chat *models.TaskChat,
	input taskChatStartInput,
) (*taskChatCard, *TaskChatEffects, error) {
	if err := validateTaskChatStart(tx, order, input); err != nil {
		return nil, nil, err
	}
	canvas, manifestID, replay, err := prepareTaskChatStartRequest(tx, factoryModel, order, chat, input)
	if err != nil {
		return nil, nil, err
	}
	if replay != nil {
		var stored taskChatCard
		if len(replay.Result) > 0 {
			_ = json.Unmarshal(replay.Result, &stored)
		}
		if stored.State == "" && replay.RunID != nil {
			stored.State = models.TaskChatActionRunning
			stored.RunID = replay.RunID.String()
		}
		if stored.State == "" {
			stored.State = replay.Status
		}
		return &stored, nil, nil
	}
	if reason := chatStartBlock(tx, order, canvas, canvasIsLineStep(tx, factoryModel, canvas.ID)); reason != "" {
		return nil, nil, grpcerrors.FailedPrecondition(nil, reason)
	}
	preview, err := order.PreviewTaskChatStart(tx, canvas.ID)
	if err != nil {
		return nil, nil, err
	}
	active, err := order.TaskChatAutomationActive(tx, canvas.ID)
	if err != nil {
		return nil, nil, err
	}
	writerRun, writer := uuid.Nil, false
	if canvasWritesPullRequest(tx, canvas.ID) {
		writerRun, writer = activeExclusivePullRequestRun(tx, order.ID)
	}
	effects := models.TaskChatSideEffects{}
	stageKind := ""
	if preview != nil {
		effects = preview.SideEffects
		stageKind = preview.StageKind
	}
	proposal := models.TaskChatActionProposal{
		Type:                 models.TaskChatActionStartAutomation,
		Intent:               input.Intent,
		Confirm:              factoryModel.AssistantConfirmMode(),
		NamedByUser:          input.NamedByUser,
		ClosesOrDone:         stageKind == models.FactoryLineStageDone,
		Reopen:               order.State == models.FactoryWorkOrderStateClosed && stageKind != models.FactoryLineStageDone && stageKind != "",
		SameAutomationActive: active,
		WriterConflict:       writer,
		SideEffects:          effects,
	}
	class := models.ClassifyTaskChatAction(proposal)
	card := taskChatCard{
		Class:           class,
		Type:            models.TaskChatActionStartAutomation,
		Automation:      manifestID,
		AutomationName:  canvas.Name,
		CanvasID:        canvas.ID.String(),
		Instructions:    input.Instructions,
		Intent:          input.Intent,
		OriginMessageID: input.OriginID.String(),
		Fingerprint:     models.TaskChatSideEffectFingerprint(effects),
		SideEffects:     effects,
		ActingUserID:    input.Actor.String(),
		RequestID:       input.RequestID,
		NamedByUser:     input.NamedByUser,
	}
	if writer {
		card.RunID = writerRun.String()
		card.Choices = []string{"queue", "stop_and_start", "cancel"}
	} else if active {
		card.Choices = []string{"stop_and_start", "cancel"}
	}
	if input.Choice == "queue" {
		if !writer {
			return nil, nil, errors.New("queue is only available while a pull request writer is active")
		}
		card.State = models.TaskChatActionQueued
		if err := markTaskChatRequestQueued(tx, chat, input, canvas.ID, nil); err != nil {
			return nil, nil, err
		}
		if err := rememberTaskChatRequest(tx, chat, input.RequestID, input.CardMessageID, &card); err != nil {
			return nil, nil, err
		}
		return &card, nil, nil
	}
	if !models.TaskChatActionRunsImmediately(class) {
		card.State = models.TaskChatActionProposed
		if err := rememberTaskChatRequest(tx, chat, input.RequestID, input.CardMessageID, &card); err != nil {
			return nil, nil, err
		}
		return &card, nil, nil
	}
	started, err := runTaskChatStart(ctx, deps, tx, factoryModel, order, chat, canvas, input, writerRun, input.Choice)
	if err != nil {
		return nil, nil, err
	}
	if started.queued {
		card.State = models.TaskChatActionQueued
		if err := rememberTaskChatRequest(tx, chat, input.RequestID, input.CardMessageID, &card); err != nil {
			return nil, nil, err
		}
		return &card, nil, nil
	}
	card.State = models.TaskChatActionRunning
	if started.runID != uuid.Nil {
		card.RunID = started.runID.String()
	}
	return &card, &started.effects, nil
}

func validateTaskChatStart(tx *gorm.DB, order *models.FactoryWorkOrder, input taskChatStartInput) error {
	if err := order.TaskChatActionsAllowed(tx); err != nil {
		return err
	}
	if len(input.Instructions) > models.TaskChatInstructionLimit {
		return grpcerrors.InvalidArgument(nil, "The instructions are too long.")
	}
	return nil
}

func (input taskChatStartInput) requestHash() (func(string) string, error) {
	revisionText, err := models.TaskChatRevisionText(input.Revision)
	if err != nil {
		return nil, err
	}
	return func(ref string) string {
		return models.TaskChatRunRequestHash(ref, input.Instructions, revisionText, input.Intent)
	}, nil
}

func (input taskChatStartInput) selector() (string, string) {
	ref, selector := strings.TrimSpace(input.Automation), "automation"
	if input.ManifestID != "" {
		ref, selector = input.ManifestID, "manifest"
	} else if ref == "" && input.CanvasID != uuid.Nil {
		ref, selector = input.CanvasID.String(), "canvas"
	}
	return ref, selector
}

func (input taskChatStartInput) matchesExactReplay(stored *models.TaskChatRunRequest, hash func(string) string) bool {
	ref, selector := input.selector()
	if stored.CanvasID == nil || stored.AutomationID != ref || stored.OriginMessageID == nil || *stored.OriginMessageID != input.OriginID {
		return false
	}
	selectorHash := hash(selector + "\x00" + ref)
	_, exactHash, _ := strings.Cut(stored.PayloadHash, ":")
	legacyHash := selectorHash
	if selector == "automation" {
		legacyHash = hash(ref)
	}
	// A canvas-only hash lost the selector. A UUID different from the stored
	// canvas could not have selected that canvas directly.
	refID, uuidErr := uuid.Parse(ref)
	legacyManifest := uuidErr != nil || (selector == "manifest" && refID != *stored.CanvasID)
	return exactHash == selectorHash || stored.PayloadHash == legacyHash ||
		(legacyManifest && stored.PayloadHash == hash("canvas\x00"+stored.CanvasID.String()))
}

func prepareTaskChatStartRequest(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat, input taskChatStartInput) (*models.Canvas, string, *models.TaskChatRunRequest, error) {
	if strings.TrimSpace(input.RequestID) == "" {
		canvas, manifestID, err := resolveTaskChatStartInput(tx, factoryModel, input)
		return canvas, manifestID, nil, err
	}
	hash, err := input.requestHash()
	if err != nil {
		return nil, "", nil, err
	}
	stored, err := findTaskChatRequest(tx, chat.ID, input.RequestID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", nil, err
	}
	if err == nil && input.matchesExactReplay(stored, hash) {
		return nil, "", stored, nil
	}
	canvas, manifestID, err := resolveTaskChatStartInput(tx, factoryModel, input)
	if err != nil {
		return nil, "", nil, err
	}
	revision, _, err := models.NormalizeTaskChatRevision(tx, order, input.Revision)
	if err != nil {
		return nil, "", nil, err
	}
	ref, selector := input.selector()
	request, created, err := chat.BeginRunRequest(tx, models.TaskChatRunRequestInput{
		RequestID: input.RequestID,
		// Keep the selector hash for exact replays and the canvas hash for aliases.
		PayloadHash:     hash("canvas\x00"+canvas.ID.String()) + ":" + hash(selector+"\x00"+ref),
		AutomationID:    ref,
		CanvasID:        &canvas.ID,
		Instructions:    input.Instructions,
		Revision:        revision,
		ActingUserID:    &input.Actor,
		OriginMessageID: &input.OriginID,
		MatchesLegacyHash: func(ref, stored string) bool {
			return stored == hash(ref) || stored == hash("manifest\x00"+ref)
		},
	})
	if err != nil {
		return nil, "", nil, err
	}
	if !created {
		return nil, "", request, nil
	}
	return canvas, manifestID, nil, nil
}

func resolveTaskChatStartInput(tx *gorm.DB, factoryModel *models.Factory, input taskChatStartInput) (*models.Canvas, string, error) {
	canvasID := input.CanvasID
	if input.ManifestID != "" {
		var row models.FactoryConfigurationAutomation
		if err := tx.Where("factory_id = ? AND manifest_id = ?", factoryModel.ID, input.ManifestID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, "", grpcerrors.InvalidArgument(err, "Automation manifest ID not found.")
			}
			return nil, "", err
		}
		canvasID = row.CanvasID
	}
	return resolveTaskChatCanvas(tx, factoryModel, input.Automation, canvasID)
}

type taskChatStarted struct {
	runID   uuid.UUID
	queued  bool
	effects TaskChatEffects
}

func runTaskChatStart(
	ctx context.Context,
	deps IntakeDependencies,
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	chat *models.TaskChat,
	canvas *models.Canvas,
	input taskChatStartInput,
	writerRun uuid.UUID,
	choice string,
) (*taskChatStarted, error) {
	if choice == "cancel" {
		return nil, models.ErrTaskChatActionClosed
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != factoryModel.ID ||
		(factoryModel.AssistantCanvasID != nil && *factoryModel.AssistantCanvasID == canvas.ID) {
		return nil, models.ErrTaskChatRequestConflict
	}
	if reason := chatStartBlock(tx, order, canvas, canvasIsLineStep(tx, factoryModel, canvas.ID)); reason != "" {
		return nil, grpcerrors.FailedPrecondition(nil, reason)
	}
	started := &taskChatStarted{}
	if choice == "queue" {
		if err := markTaskChatRequestQueued(tx, chat, input, canvas.ID, nil); err != nil {
			return nil, err
		}
		started.queued = true
		return started, nil
	}
	cancels := choice == "stop_and_start"
	if !cancels {
		preview, err := order.PreviewTaskChatStart(tx, canvas.ID)
		if err != nil {
			return nil, err
		}
		cancels = preview != nil && preview.SideEffects.CancelsWork()
	}
	if err := authorizeTaskChatChange(ctx, deps, input.Actor, order.OrganizationID, cancels); err != nil {
		return nil, err
	}
	if choice == "stop_and_start" && writerRun != uuid.Nil {
		if err := order.LockOpenTaskChatRuns(tx); err != nil {
			return nil, err
		}
		run, err := models.FindUnscopedCanvasRun(tx, writerRun)
		if err != nil {
			return nil, err
		}
		cancelled, err := run.RequestCancellation(tx, &input.Actor)
		if err != nil {
			return nil, err
		}
		started.effects.Cancellations = append(started.effects.Cancellations, cancelled)
	}
	if active, err := order.TaskChatAutomationActive(tx, canvas.ID); err != nil {
		return nil, err
	} else if active && choice != "stop_and_start" {
		return nil, models.ErrTaskChatAutomationActive
	} else if active {
		cancelled, admitted, err := order.SettleTaskChatAutomation(tx, canvas.ID, &input.Actor)
		if err != nil {
			return nil, err
		}
		started.effects.Cancellations = append(started.effects.Cancellations, cancelled...)
		appendAdmittedRuns(&started.effects, admitted)
	}
	placement, err := order.PlaceAutomation(tx, canvas.ID, &input.Actor)
	if err != nil {
		return nil, err
	}
	started.effects.Cancellations = append(started.effects.Cancellations, placement.Cancellations...)
	appendAdmittedRuns(&started.effects, placement.Admitted)
	if placement.Started != nil && placement.Started.QueueItem != nil {
		if err := markTaskChatRequestQueued(tx, chat, input, canvas.ID, &placement.Started.QueueItem.ID); err != nil {
			return nil, err
		}
		started.queued = true
		return started, nil
	}
	if placement.Started != nil && placement.Started.Run != nil {
		started.runID = placement.Started.Run.ID
		started.effects.Runs = append(started.effects.Runs, placement.Started.Run)
	}
	if placement.StartCanvas {
		events, err := startTaskChatCanvas(tx, factoryModel, order, canvas)
		if err != nil {
			return nil, err
		}
		started.effects.Events = append(started.effects.Events, events...)
		if len(events) > 0 {
			run, err := models.FindCanvasRunByRootEventInTransaction(tx, events[len(events)-1].ID)
			if err != nil {
				return nil, err
			}
			started.runID = run.ID
			started.effects.Runs = append(started.effects.Runs, run)
			if err := models.RecordTaskChatRunEvent(tx, order, run, "started", canvas.Name, ""); err != nil {
				return nil, err
			}
		}
	}
	if started.runID != uuid.Nil {
		if err := bindTaskChatRequest(tx, chat, input, started.runID); err != nil {
			return nil, err
		}
		if err := models.MarkTaskChatRunStartedByChat(tx, started.runID); err != nil {
			return nil, err
		}
	}
	if started.runID == uuid.Nil && !started.queued {
		return nil, grpcerrors.FailedPrecondition(nil, "This automation did not start a run.")
	}
	return started, nil
}

func startTaskChatCanvas(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, canvas *models.Canvas) ([]models.CanvasEvent, error) {
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return nil, err
	}
	if models.FactoryAppTemplateID(version.Nodes) != models.FactoryAppTemplateCustomAutomationID {
		return workersctx.CreateWorkOrderEventsOnCanvas(tx, factoryModel, order, canvas.ID)
	}
	event, err := workersctx.StartTaskChatCustomAutomation(tx, factoryModel, canvas, order)
	if err != nil || event == nil {
		return nil, err
	}
	return []models.CanvasEvent{*event}, nil
}

func appendAdmittedRuns(effects *TaskChatEffects, admitted []*models.FactoryLineStepResult) {
	for _, step := range admitted {
		if step != nil && step.Run != nil {
			effects.Runs = append(effects.Runs, step.Run)
		}
	}
}

func markTaskChatRequestQueued(tx *gorm.DB, chat *models.TaskChat, input taskChatStartInput, canvasID uuid.UUID, queueItemID *uuid.UUID) error {
	if chat == nil || strings.TrimSpace(input.RequestID) == "" {
		return nil
	}
	request, err := findTaskChatRequest(tx, chat.ID, input.RequestID)
	if err != nil {
		return err
	}
	if !requestOwnedByCard(request, input.CardMessageID) {
		return nil
	}
	request.Status = models.TaskChatActionQueued
	request.CanvasID = &canvasID
	updates := map[string]any{
		"status":    request.Status,
		"canvas_id": request.CanvasID,
	}
	// A second person can confirm the action. The run belongs to that person.
	if input.Actor != uuid.Nil {
		request.ActingUserID = &input.Actor
		updates["acting_user_id"] = request.ActingUserID
	}
	if queueItemID != nil {
		payload := map[string]any{}
		if len(request.Result) > 0 {
			_ = json.Unmarshal(request.Result, &payload)
		}
		payload["queue_item_id"] = queueItemID.String()
		payload["state"] = models.TaskChatActionQueued
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		updates["result"] = datatypes.JSON(encoded)
	}
	return taskChatRequestUpdate(tx, request, input.CardMessageID).Updates(updates).Error
}

func bindTaskChatRequest(tx *gorm.DB, chat *models.TaskChat, input taskChatStartInput, runID uuid.UUID) error {
	if chat == nil || strings.TrimSpace(input.RequestID) == "" {
		return nil
	}
	request, err := findTaskChatRequest(tx, chat.ID, input.RequestID)
	if err != nil {
		return err
	}
	if !requestOwnedByCard(request, input.CardMessageID) {
		return nil
	}
	result, err := json.Marshal(map[string]string{"status": "accepted", "run_id": runID.String()})
	if err != nil {
		return err
	}
	if err := request.RecordRunInput(tx, runID); err != nil {
		return err
	}
	request.RunID = &runID
	request.Status = "accepted"
	request.Result = result
	if input.Actor != uuid.Nil {
		request.ActingUserID = &input.Actor
	}
	return taskChatRequestUpdate(tx, request, input.CardMessageID).Updates(map[string]any{
		"run_id":         request.RunID,
		"status":         request.Status,
		"acting_user_id": request.ActingUserID,
		"result":         request.Result,
	}).Error
}

func rememberTaskChatRequest(tx *gorm.DB, chat *models.TaskChat, requestID string, messageID uuid.UUID, card *taskChatCard) error {
	if chat == nil || strings.TrimSpace(requestID) == "" || card == nil {
		return nil
	}
	request, err := findTaskChatRequest(tx, chat.ID, requestID)
	if err != nil {
		return err
	}
	if !requestOwnedByCard(request, messageID) {
		return nil
	}
	result, err := json.Marshal(card)
	if err != nil {
		return err
	}
	var preserved map[string]any
	if len(request.Result) > 0 {
		_ = json.Unmarshal(request.Result, &preserved)
	}
	var stored map[string]any
	if err := json.Unmarshal(result, &stored); err != nil {
		return err
	}
	if id, ok := preserved["queue_item_id"]; ok {
		if _, exists := stored["queue_item_id"]; !exists {
			stored["queue_item_id"] = id
		}
	}
	merged, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	request.Status = card.State
	request.Result = merged
	return taskChatRequestUpdate(tx, request, messageID).Updates(map[string]any{
		"status": request.Status,
		"result": request.Result,
	}).Error
}

func taskChatRequestUpdate(tx *gorm.DB, request *models.TaskChatRunRequest, messageID uuid.UUID) *gorm.DB {
	query := tx.Model(&models.TaskChatRunRequest{}).Where("id = ?", request.ID)
	if messageID != uuid.Nil {
		query = query.Where("action_message_id IS NULL OR action_message_id = ?", messageID)
	}
	return query
}

func requestOwnedByCard(request *models.TaskChatRunRequest, messageID uuid.UUID) bool {
	if messageID == uuid.Nil || request == nil || request.ActionMessageID == nil {
		return true
	}
	return *request.ActionMessageID == messageID
}

func findTaskChatRequest(tx *gorm.DB, chatID uuid.UUID, requestID string) (*models.TaskChatRunRequest, error) {
	var request models.TaskChatRunRequest
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("chat_id = ? AND request_id = ?", chatID, strings.TrimSpace(requestID)).
		First(&request).Error
	return &request, err
}

func resolveTaskChatCanvas(tx *gorm.DB, factoryModel *models.Factory, ref string, canvasID uuid.UUID) (*models.Canvas, string, error) {
	if canvasID == uuid.Nil {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return nil, "", models.ErrTaskChatRequestConflict
		}
		var row models.FactoryConfigurationAutomation
		err := tx.Where("factory_id = ? AND manifest_id = ?", factoryModel.ID, ref).First(&row).Error
		if err == nil {
			canvasID = row.CanvasID
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", err
		} else if canvasID, err = uuid.Parse(ref); err != nil {
			return nil, "", models.ErrTaskChatRequestConflict
		}
	}
	canvas, findErr := models.FindCanvasInTransaction(tx, factoryModel.OrganizationID, canvasID)
	if findErr != nil {
		return nil, "", findErr
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != factoryModel.ID {
		return nil, "", models.ErrTaskChatRequestConflict
	}
	if factoryModel.AssistantCanvasID != nil && canvas.ID == *factoryModel.AssistantCanvasID {
		return nil, "", errors.New("the task assistant cannot start itself")
	}
	row, err := models.FindFactoryConfigurationAutomationByCanvas(tx, canvas.ID)
	if err == nil {
		return canvas, row.ManifestID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", err
	}
	return canvas, canvas.ID.String(), nil
}

func chatStartBlock(tx *gorm.DB, order *models.FactoryWorkOrder, canvas *models.Canvas, inLine bool) string {
	if reason := automationRunBlock(tx, canvas); reason != "" {
		return reason
	}
	const moveToDone = "Move the task to Done instead. This automation starts when the task closes."
	if canvas.ColumnKey != nil && *canvas.ColumnKey == models.CanvasColumnKeyDone {
		return moveToDone
	}
	if inLine {
		// Another line can own the step. Only the task's own line can start it.
		preview, err := order.PreviewTaskChatStart(tx, canvas.ID)
		if err != nil || preview == nil {
			return "The task cannot move to this automation's stage."
		}
		if preview.StageKind == models.FactoryLineStageDone {
			return moveToDone
		}
		if preview.InLine {
			return ""
		}
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return "This automation is not ready to run."
	}
	if models.FactoryAppTemplateID(version.Nodes) == models.FactoryAppTemplateCustomAutomationID {
		if !workersctx.CanStartTaskChatCustomAutomation(canvas, version) {
			return "This automation does not start from the task chat."
		}
		preview, err := order.PreviewTaskChatStart(tx, canvas.ID)
		if err != nil || preview == nil || (preview.StageKind == "" && (*canvas.ColumnKey != models.CanvasColumnKeyBacklog || order.State != models.FactoryWorkOrderStateDraft)) {
			return "The task cannot move to this automation's stage."
		}
		return ""
	}
	_, triggers := canvasTaskRunContext(tx, canvas)
	if !allowsTaskChatStart(triggers) {
		return "This automation does not start from the task chat."
	}
	if !canvasAcceptsTaskEvent(tx, canvas) {
		return "This automation starts from other events, such as GitHub, not from a task."
	}
	return ""
}

// canvasAcceptsTaskEvent reports whether a task can start the canvas. Outside
// the line, the chat starts a canvas with a task event, and only the
// onWorkOrder trigger receives it. Template metadata can be missing, so the
// check reads the trigger nodes.
func canvasAcceptsTaskEvent(tx *gorm.DB, canvas *models.Canvas) bool {
	if canvas == nil {
		return false
	}
	var nodes []models.CanvasNode
	if err := tx.Where("workflow_id = ? AND type = ?", canvas.ID, models.NodeTypeTrigger).Find(&nodes).Error; err != nil {
		return false
	}
	for _, node := range nodes {
		ref := node.Ref.Data()
		if ref.Trigger != nil && ref.Trigger.Name == factory.OnWorkOrderTriggerName {
			return true
		}
	}
	return false
}

func allowsTaskChatStart(triggers []string) bool {
	if len(triggers) == 0 {
		return true
	}
	for _, mode := range triggers {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "manual", "schedule", "scheduled", "webhook", "pull_request", "pull_request_updated":
		default:
			return true
		}
	}
	return false
}

func canvasIsLineStep(tx *gorm.DB, factoryModel *models.Factory, canvasID uuid.UUID) bool {
	return lineStepCanvasIDs(tx, factoryModel)[canvasID]
}

func lineStepCanvasIDs(tx *gorm.DB, factoryModel *models.Factory) map[uuid.UUID]bool {
	found := map[uuid.UUID]bool{}
	if factoryModel == nil {
		return found
	}
	lines, err := factoryModel.ListLines(tx)
	if err != nil {
		return found
	}
	for i := range lines {
		steps, err := lines[i].ExecutionPlan(tx)
		if err != nil {
			continue
		}
		for _, step := range steps {
			found[step.AppID] = true
		}
	}
	return found
}

func automationRunBlock(tx *gorm.DB, canvas *models.Canvas) string {
	if canvas == nil || canvas.LiveVersionID == nil {
		return "This automation is not ready to run."
	}
	onTask, _ := canvasTaskRunContext(tx, canvas)
	if !onTask {
		return "This automation runs in the workspace, not on a task."
	}
	return ""
}

func canvasTaskRunContext(tx *gorm.DB, canvas *models.Canvas) (bool, []string) {
	if canvas == nil {
		return false, nil
	}
	var nodes []models.CanvasNode
	if err := tx.Where("workflow_id = ?", canvas.ID).Find(&nodes).Error; err != nil {
		return true, nil
	}
	onTask := true
	var triggers []string
	for _, node := range nodes {
		template, _ := node.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if value, ok := template["runsOnTask"].(bool); ok && !value {
			onTask = false
		}
		if mode, ok := template["startMode"].(string); ok && strings.TrimSpace(mode) != "" {
			triggers = append(triggers, mode)
		}
	}
	return onTask, triggers
}

func taskChatStageNames(tx *gorm.DB, factoryModel *models.Factory) map[string]string {
	names := map[string]string{}
	if factoryModel == nil {
		return names
	}
	lines, err := factoryModel.ListLines(tx)
	if err != nil {
		return names
	}
	for _, line := range lines {
		for _, stage := range line.StagesValue() {
			if stage.Name == "" {
				continue
			}
			names[stage.Key] = stage.Name
			if stage.ConfigurationID != "" {
				names[stage.ConfigurationID] = stage.Name
			}
		}
	}
	return names
}

func canvasWritesPullRequest(tx *gorm.DB, canvasID uuid.UUID) bool {
	var nodes []models.CanvasNode
	if err := tx.Where("workflow_id = ?", canvasID).Find(&nodes).Error; err != nil {
		return false
	}
	for _, node := range nodes {
		raw, err := json.Marshal(node.Configuration.Data())
		if err != nil {
			continue
		}
		var config map[string]any
		if json.Unmarshal(raw, &config) != nil {
			continue
		}
		access, _ := config["access"].(string)
		if access == models.FactoryPullRequestAccessExclusive {
			return true
		}
	}
	var count int64
	err := tx.Model(&models.FactoryPullRequestRun{}).
		Joins("JOIN workflow_runs ON workflow_runs.id = factory_pull_request_runs.run_id").
		Where("workflow_runs.workflow_id = ? AND factory_pull_request_runs.access = ?", canvasID, models.FactoryPullRequestAccessExclusive).
		Count(&count).Error
	return err == nil && count > 0
}

func activeExclusivePullRequestRun(tx *gorm.DB, orderID uuid.UUID) (uuid.UUID, bool) {
	if runID, ok := activePullRequestWriter(tx, orderID); ok {
		return runID, true
	}
	var activity models.FactoryPullRequestRun
	err := tx.Model(&models.FactoryPullRequestRun{}).
		Select("factory_pull_request_runs.run_id").
		Joins("JOIN factory_pull_requests ON factory_pull_requests.id = factory_pull_request_runs.pull_request_id").
		Joins("JOIN workflow_runs ON workflow_runs.id = factory_pull_request_runs.run_id").
		Where("factory_pull_requests.work_order_id = ? AND factory_pull_request_runs.access = ? AND workflow_runs.state <> ?", orderID, models.FactoryPullRequestAccessExclusive, models.CanvasRunStateFinished).
		Order("factory_pull_request_runs.created_at ASC").
		Limit(1).
		Scan(&activity).Error
	if err != nil || activity.RunID == uuid.Nil {
		return uuid.Nil, false
	}
	return activity.RunID, true
}

func activePullRequestWriter(tx *gorm.DB, orderID uuid.UUID) (uuid.UUID, bool) {
	grouped, err := models.ListPullRequestsByWorkOrderIDs(tx, []uuid.UUID{orderID})
	if err != nil {
		return uuid.Nil, false
	}
	for _, pullRequest := range grouped[orderID] {
		if pullRequest.ActiveMutationRunID != nil {
			return *pullRequest.ActiveMutationRunID, true
		}
	}
	return uuid.Nil, false
}

// storeTaskChatStartCard keeps one action message for a request id.
// A repeat call returns that message and reports replay.
func storeTaskChatStartCard(tx *gorm.DB, chat *models.TaskChat, card *taskChatCard, actor uuid.UUID, requestID string) (*models.TaskChatMessage, bool, error) {
	if messageID, ok, err := taskChatLinkedActionMessage(tx, chat, requestID); err != nil {
		return nil, false, err
	} else if ok {
		message, err := chat.FindMessage(tx, messageID)
		return message, true, err
	}
	message, err := storeTaskChatCard(tx, chat, card, actor)
	if err != nil {
		return nil, false, err
	}
	if err := linkTaskChatActionMessage(tx, chat, requestID, message.ID); err != nil {
		return nil, false, err
	}
	return message, false, nil
}

func taskChatLinkedActionMessage(tx *gorm.DB, chat *models.TaskChat, requestID string) (uuid.UUID, bool, error) {
	if chat == nil || strings.TrimSpace(requestID) == "" {
		return uuid.Nil, false, nil
	}
	request, err := findTaskChatRequest(tx, chat.ID, requestID)
	if err != nil {
		return uuid.Nil, false, err
	}
	if request.ActionMessageID == nil {
		return uuid.Nil, false, nil
	}
	return *request.ActionMessageID, true, nil
}

func linkTaskChatActionMessage(tx *gorm.DB, chat *models.TaskChat, requestID string, messageID uuid.UUID) error {
	if chat == nil || strings.TrimSpace(requestID) == "" {
		return nil
	}
	request, err := findTaskChatRequest(tx, chat.ID, requestID)
	if err != nil {
		return err
	}
	return tx.Model(request).Update("action_message_id", messageID).Error
}

func storeTaskChatCard(tx *gorm.DB, chat *models.TaskChat, card *taskChatCard, actor uuid.UUID) (*models.TaskChatMessage, error) {
	data, err := json.Marshal(card)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(card.AutomationName)
	if text == "" {
		text = strings.TrimSpace(card.Stage)
	}
	if text == "" {
		text = "the action"
	}
	if card.State == models.TaskChatActionRunning {
		text = "Started " + text
	} else if card.State == models.TaskChatActionProposed {
		text = "Proposed " + text
	}
	return chat.AppendMessage(tx, models.TaskChatMessageInput{
		Kind:         models.TaskChatMessageAction,
		Text:         text,
		Data:         data,
		AuthorUserID: &actor,
		Delivered:    true,
	})
}

// ResumeQueuedTaskChatCards starts a card that waited for a writer run.
// The user already confirmed the card. The card starts when that run finishes.
func ResumeQueuedTaskChatCards(ctx context.Context, deps IntakeDependencies, db *gorm.DB, finishedRunID uuid.UUID) error {
	if finishedRunID == uuid.Nil {
		return nil
	}
	var messages []models.TaskChatMessage
	err := db.Where(
		"kind = ? AND data ->> 'state' = ? AND data ->> 'run_id' = ?",
		models.TaskChatMessageAction,
		models.TaskChatActionQueued,
		finishedRunID.String(),
	).Order("sequence ASC").Find(&messages).Error
	if err != nil || len(messages) == 0 {
		return err
	}
	var waitingRun string
	for i := range messages {
		if waitingRun != "" {
			repointQueuedTaskChatCard(db, messages[i].ID, waitingRun)
			continue
		}
		nextRun, err := resumeQueuedTaskChatCard(ctx, deps, db, messages[i].ID, finishedRunID)
		if err != nil {
			if taskChatLockError(err) {
				continue
			}
			failQueuedTaskChatCard(db, messages[i].ID)
			noticeQueuedResumeFailed(db, messages[i].ChatID)
			continue
		}
		if nextRun != "" {
			waitingRun = nextRun
		}
	}
	return nil
}

func noticeQueuedResumeFailed(db *gorm.DB, chatID uuid.UUID) {
	chat := &models.TaskChat{ID: chatID}
	_, _ = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind:      models.TaskChatMessageNotice,
		Text:      "The queued action did not start.",
		Delivered: true,
	})
}

func failQueuedTaskChatCard(db *gorm.DB, messageID uuid.UUID) {
	var message models.TaskChatMessage
	if err := db.First(&message, "id = ?", messageID).Error; err != nil {
		return
	}
	var card taskChatCard
	if json.Unmarshal(message.Data, &card) != nil || card.State != models.TaskChatActionQueued {
		return
	}
	card.State = models.TaskChatActionFailed
	_ = saveTaskChatCard(db, &message, &card)
}

func runningTaskChatCanvasRun(tx *gorm.DB, order *models.FactoryWorkOrder, canvasID uuid.UUID) (uuid.UUID, error) {
	var executions []models.FactoryWorkOrderExecution
	err := tx.Where(
		"work_order_id = ? AND status IN ? AND run_id IS NOT NULL",
		order.ID,
		[]string{models.FactoryWorkOrderExecutionStatusPending, models.FactoryWorkOrderExecutionStatusRunning},
	).Find(&executions).Error
	if err != nil {
		return uuid.Nil, err
	}
	for _, execution := range executions {
		if execution.RunID == nil {
			continue
		}
		run, err := models.FindUnscopedCanvasRun(tx, *execution.RunID)
		if err != nil {
			return uuid.Nil, err
		}
		if run.WorkflowID == canvasID && run.State != models.CanvasRunStateFinished {
			return run.ID, nil
		}
	}
	runs, err := order.OpenCanvasRuns(tx, canvasID)
	if err != nil {
		return uuid.Nil, err
	}
	if len(runs) > 0 {
		return runs[0].ID, nil
	}
	return uuid.Nil, nil
}

func taskChatLockError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "55P03" || pgErr.Code == "40P01"
	}
	text := ""
	if err != nil {
		text = err.Error()
	}
	return strings.Contains(text, "55P03") || strings.Contains(text, "40P01")
}

func repointQueuedTaskChatCard(db *gorm.DB, messageID uuid.UUID, runID string) {
	var message models.TaskChatMessage
	if err := db.First(&message, "id = ?", messageID).Error; err != nil {
		return
	}
	var card taskChatCard
	if json.Unmarshal(message.Data, &card) != nil || card.State != models.TaskChatActionQueued {
		return
	}
	card.RunID = runID
	_ = saveTaskChatCard(db, &message, &card)
}

func resumeQueuedTaskChatCard(ctx context.Context, deps IntakeDependencies, db *gorm.DB, messageID, finishedRunID uuid.UUID) (string, error) {
	var effects *TaskChatEffects
	var factoryModel *models.Factory
	var order *models.FactoryWorkOrder
	var waitingRun string
	err := db.Transaction(func(tx *gorm.DB) error {
		var chat models.TaskChat
		chatID := tx.Model(&models.TaskChatMessage{}).Select("chat_id").Where("id = ?", messageID)
		if err := tx.First(&chat, "id = (?)", chatID).Error; err != nil {
			return err
		}
		order = &models.FactoryWorkOrder{}
		if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
			return err
		}
		if err := order.LockTaskChatExecution(tx); err != nil {
			return err
		}
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		var message models.TaskChatMessage
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&message, "id = ? AND chat_id = ?", messageID, chat.ID).Error; err != nil {
			return err
		}
		var card taskChatCard
		if err := json.Unmarshal(message.Data, &card); err != nil {
			return err
		}
		if card.State != models.TaskChatActionQueued || card.RunID != finishedRunID.String() {
			return nil
		}
		factoryModel = &models.Factory{}
		if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
			return err
		}
		actor, err := uuid.Parse(card.ActingUserID)
		if err != nil {
			return err
		}
		if err := authorizeTaskChatExecution(ctx, deps, tx, order, order.OrganizationID, actor, false); err != nil {
			return err
		}
		fresh, freshErr := taskChatCardEffects(tx, factoryModel, order, &card)
		if freshErr != nil {
			return freshErr
		}
		if !resumeEffectsMatch(card, fresh, finishedRunID.String()) {
			card.State = models.TaskChatActionProposed
			card.SideEffects = fresh
			card.Fingerprint = models.TaskChatSideEffectFingerprint(fresh)
			if err := saveTaskChatCard(tx, &message, &card); err != nil {
				return err
			}
			_, _ = chat.AppendMessage(tx, models.TaskChatMessageInput{
				Kind: models.TaskChatMessageNotice, Text: "The task changed. Confirm the action again.", Delivered: true,
			})
			return nil
		}
		if writerRun, active := activeExclusivePullRequestRun(tx, order.ID); active {
			card.RunID = writerRun.String()
			waitingRun = writerRun.String()
			return saveTaskChatCard(tx, &message, &card)
		}
		canvasID, _ := uuid.Parse(card.CanvasID)
		canvas, _, err := resolveTaskChatCanvas(tx, factoryModel, card.Automation, canvasID)
		if err != nil {
			return err
		}
		origin, _ := uuid.Parse(card.OriginMessageID)
		started, err := runTaskChatStart(ctx, deps, tx, factoryModel, order, &chat, canvas, taskChatStartInput{
			Automation:    card.Automation,
			Instructions:  card.Instructions,
			RequestID:     card.RequestID,
			Intent:        card.Intent,
			OriginID:      origin,
			Actor:         actor,
			NamedByUser:   card.NamedByUser,
			CardMessageID: message.ID,
		}, uuid.Nil, "")
		if errors.Is(err, models.ErrTaskChatAutomationActive) {
			existing, findErr := runningTaskChatCanvasRun(tx, order, canvas.ID)
			if findErr != nil {
				return findErr
			}
			if existing == uuid.Nil {
				card.State = models.TaskChatActionProposed
				card.RunID = ""
				card.Choices = []string{"stop_and_start", "cancel"}
				return saveTaskChatCard(tx, &message, &card)
			}
			// This run blocks the request; it does not satisfy it.
			if card.RequestID != "" {
				request, err := findTaskChatRequest(tx, chat.ID, card.RequestID)
				if err != nil {
					return err
				}
				if request.RunID != nil && *request.RunID == existing && requestOwnedByCard(request, message.ID) {
					card.State = models.TaskChatActionRunning
				}
			}
			card.RunID = existing.String()
			if err := saveTaskChatCard(tx, &message, &card); err != nil {
				return err
			}
			waitingRun = existing.String()
			return nil
		}
		if err != nil {
			return err
		}
		if started.queued {
			card.State = models.TaskChatActionQueued
			card.RunID = ""
		} else {
			card.State = models.TaskChatActionRunning
			if started.runID != uuid.Nil {
				card.RunID = started.runID.String()
				waitingRun = started.runID.String()
			}
		}
		if err := saveTaskChatCard(tx, &message, &card); err != nil {
			return err
		}
		effects = &started.effects
		return nil
	})
	if err != nil {
		return "", err
	}
	PublishTaskChatEffects(factoryModel, order, effects)
	return waitingRun, nil
}

func taskChatCardEffects(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, card *taskChatCard) (models.TaskChatSideEffects, error) {
	if card.Type == models.TaskChatActionMoveTask {
		preview, err := previewTaskChatMove(tx, factoryModel, order, card.Stage)
		if err != nil || preview == nil {
			return models.TaskChatSideEffects{}, err
		}
		return preview.SideEffects, nil
	}
	if card.Type != models.TaskChatActionStartAutomation || card.CanvasID == "" {
		return card.SideEffects, nil
	}
	canvasID, err := uuid.Parse(card.CanvasID)
	if err != nil {
		return models.TaskChatSideEffects{}, err
	}
	preview, err := order.PreviewTaskChatStart(tx, canvasID)
	if err != nil || preview == nil {
		return models.TaskChatSideEffects{}, err
	}
	return preview.SideEffects, nil
}

// resumeEffectsMatch ignores the writer run the card waited on, and a stage
// change caused only by that run finishing.
func resumeEffectsMatch(card taskChatCard, fresh models.TaskChatSideEffects, writerRunID string) bool {
	if strings.TrimSpace(card.Fingerprint) == "" {
		return false
	}
	return models.TaskChatSideEffectFingerprint(effectsWithoutWriter(card.SideEffects, writerRunID)) ==
		models.TaskChatSideEffectFingerprint(effectsWithoutWriter(fresh, writerRunID))
}

func effectsWithoutWriter(effects models.TaskChatSideEffects, writerRunID string) models.TaskChatSideEffects {
	kept := make([]string, 0, len(effects.CancelsRunIDs))
	for _, id := range effects.CancelsRunIDs {
		if id == writerRunID {
			continue
		}
		kept = append(kept, id)
	}
	effects.CancelsRunIDs = kept
	effects.FromStage = ""
	effects.FromStageName = ""
	return effects
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
