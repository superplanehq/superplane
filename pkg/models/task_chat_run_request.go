package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TaskChatRunRequestHash identifies one start payload. A retry with the same
// request id and the same hash returns the first result. A different payload
// with the same id is a conflict.
func TaskChatRunRequestHash(automationID, instructions, revision, intent string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		strings.TrimSpace(automationID),
		instructions,
		revision,
		strings.TrimSpace(intent),
	}, "\n")))
	return hex.EncodeToString(sum[:])
}

type TaskChatRunRequestInput struct {
	RequestID       string
	PayloadHash     string
	AutomationID    string
	CanvasID        *uuid.UUID
	Instructions    string
	Revision        datatypes.JSON
	ActingUserID    *uuid.UUID
	OriginMessageID *uuid.UUID
	Status          string
	Result          datatypes.JSON
	// Match older selector-based hashes only after the stored canvas matches.
	MatchesLegacyHash func(automationID, storedHash string) bool
}

// TaskChatRunInput is the immutable input admitted for one run.
type TaskChatRunInput struct {
	Instructions string         `json:"instructions"`
	Revision     datatypes.JSON `json:"revision,omitempty"`
}

// PlanningMessageRequestPrefix starts the request ID of a Planning run that
// reads user messages. That run also receives the files of the messages.
const PlanningMessageRequestPrefix = "planning-message:"

func (request *TaskChatRunRequest) RecordRunInput(tx *gorm.DB, runID uuid.UUID) error {
	input, err := json.Marshal(TaskChatRunInput{Instructions: request.Instructions, Revision: request.Revision})
	if err != nil {
		return err
	}
	return tx.Model(&CanvasRun{}).Where("id = ? AND factory_context->'taskChatInput' IS NULL", runID).
		UpdateColumn("factory_context", gorm.Expr(`jsonb_set(COALESCE(factory_context, '{}'::jsonb), '{taskChatInput}', CAST(? AS jsonb))`, string(input))).Error
}

// BeginRunRequest stores a request or returns the first one.
// created is false when the same payload was already stored.
func (c *TaskChat) BeginRunRequest(tx *gorm.DB, input TaskChatRunRequestInput) (*TaskChatRunRequest, bool, error) {
	requestID := strings.TrimSpace(input.RequestID)
	if requestID == "" || input.PayloadHash == "" {
		return nil, false, ErrTaskChatRequestConflict
	}
	var existing TaskChatRunRequest
	err := tx.Session(&gorm.Session{NewDB: true}).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("chat_id = ? AND request_id = ?", c.ID, requestID).
		First(&existing).Error
	if err == nil {
		newTurn := input.OriginMessageID != nil && existing.OriginMessageID != nil && *input.OriginMessageID != *existing.OriginMessageID
		if newTurn {
			open, openErr := existing.stillOpen(tx)
			if openErr != nil {
				return nil, false, openErr
			}
			if open {
				return nil, false, ErrTaskChatRequestBusy
			}
			result := input.Result
			if len(result) == 0 {
				result = datatypes.JSON([]byte("{}"))
			}
			revision := any(input.Revision)
			if len(input.Revision) == 0 {
				revision = gorm.Expr("NULL")
			}
			reset := tx.Session(&gorm.Session{NewDB: true}).Model(&TaskChatRunRequest{}).Where("id = ?", existing.ID)
			if existing.RunID == nil {
				reset = reset.Where("run_id IS NULL")
			} else {
				reset = reset.Where("run_id = ?", *existing.RunID)
			}
			if existing.ActionMessageID == nil {
				reset = reset.Where("action_message_id IS NULL")
			} else {
				reset = reset.Where("action_message_id = ?", *existing.ActionMessageID)
			}
			resetResult := reset.Updates(map[string]any{
				"payload_hash":      input.PayloadHash,
				"instructions":      input.Instructions,
				"automation_id":     strings.TrimSpace(input.AutomationID),
				"origin_message_id": input.OriginMessageID,
				"acting_user_id":    input.ActingUserID,
				"revision":          revision,
				"result":            result,
				"initial_result":    gorm.Expr("NULL"),
				"status":            "",
				"run_id":            gorm.Expr("NULL"),
				"canvas_id":         input.CanvasID,
				"action_message_id": gorm.Expr("NULL"),
			})
			if resetResult.Error != nil {
				return nil, false, resetResult.Error
			}
			if resetResult.RowsAffected == 0 {
				return nil, false, ErrTaskChatRequestBusy
			}
			if err := tx.Session(&gorm.Session{NewDB: true}).First(&existing, "id = ?", existing.ID).Error; err != nil {
				return nil, false, err
			}
			return &existing, true, nil
		}
		if !input.matchesPayload(&existing) {
			return nil, false, ErrTaskChatRequestConflict
		}
		return &existing, false, nil
	}
	if !errorsIsNotFound(err) {
		return nil, false, err
	}
	result := input.Result
	if len(result) == 0 {
		result = datatypes.JSON([]byte("{}"))
	}
	revision := input.Revision
	request := &TaskChatRunRequest{
		ID:              uuid.New(),
		ChatID:          c.ID,
		RequestID:       requestID,
		PayloadHash:     input.PayloadHash,
		AutomationID:    strings.TrimSpace(input.AutomationID),
		CanvasID:        input.CanvasID,
		Instructions:    input.Instructions,
		Revision:        revision,
		ActingUserID:    input.ActingUserID,
		OriginMessageID: input.OriginMessageID,
		Status:          input.Status,
		Result:          result,
		CreatedAt:       time.Now(),
	}
	// A failed insert aborts the Postgres transaction, so a later select in
	// the same transaction cannot recover the first row. Do nothing on the
	// unique key, then read the stored row.
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "chat_id"}, {Name: "request_id"}},
		DoNothing: true,
	}).Create(request).Error; err != nil {
		return nil, false, err
	}
	var stored TaskChatRunRequest
	if err := tx.Where("chat_id = ? AND request_id = ?", c.ID, requestID).First(&stored).Error; err != nil {
		return nil, false, err
	}
	if !input.matchesPayload(&stored) {
		return nil, false, ErrTaskChatRequestConflict
	}
	return &stored, stored.ID == request.ID, nil
}

func (input TaskChatRunRequestInput) matchesPayload(stored *TaskChatRunRequest) bool {
	// The first hash identifies the resolved canvas payload across selectors.
	incomingHash, _, _ := strings.Cut(input.PayloadHash, ":")
	storedHash, _, _ := strings.Cut(stored.PayloadHash, ":")
	return incomingHash == storedHash ||
		(input.MatchesLegacyHash != nil && input.CanvasID != nil && stored.CanvasID != nil &&
			*input.CanvasID == *stored.CanvasID && input.MatchesLegacyHash(stored.AutomationID, stored.PayloadHash))
}

func (request *TaskChatRunRequest) stillOpen(tx *gorm.DB) (bool, error) {
	if request == nil {
		return false, nil
	}
	if request.RunID != nil {
		run, err := FindUnscopedCanvasRun(tx, *request.RunID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return run.State != CanvasRunStateFinished, nil
	}
	queuedCard, err := request.cardStillQueued(tx)
	if err != nil {
		return false, err
	}
	if queuedCard {
		// A queued card with no queue item is waiting for a pull request writer.
		// A line queue item that was deleted must not keep the request id busy.
		if requestQueueItemID(request.Result) == uuid.Nil {
			return true, nil
		}
		return request.queueItemExists(tx)
	}
	if request.Status != TaskChatActionQueued {
		return false, nil
	}
	return request.queueItemExists(tx)
}

func (request *TaskChatRunRequest) cardStillQueued(tx *gorm.DB) (bool, error) {
	if request.ActionMessageID == nil {
		return false, nil
	}
	var message TaskChatMessage
	err := tx.Select("data").First(&message, "id = ?", *request.ActionMessageID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var payload struct {
		State string `json:"state"`
	}
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &payload); err != nil {
			return false, err
		}
	}
	return payload.State == TaskChatActionQueued, nil
}

func (request *TaskChatRunRequest) queueItemExists(tx *gorm.DB) (bool, error) {
	itemID := requestQueueItemID(request.Result)
	if itemID == uuid.Nil {
		return false, nil
	}
	var count int64
	err := tx.Model(&FactoryWorkOrderQueueItem{}).Where("id = ?", itemID).Count(&count).Error
	return count > 0, err
}

func requestQueueItemID(result datatypes.JSON) uuid.UUID {
	if len(result) == 0 {
		return uuid.Nil
	}
	var payload map[string]any
	if err := json.Unmarshal(result, &payload); err != nil {
		return uuid.Nil
	}
	id, _ := payload["queue_item_id"].(string)
	parsed, err := uuid.Parse(strings.TrimSpace(id))
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

// SetTaskChatRequestStatus records a terminal card state on the request.
// An empty request id is a card that did not start work.
func SetTaskChatRequestStatus(tx *gorm.DB, chatID uuid.UUID, requestID, status string, messageID uuid.UUID) error {
	requestID = strings.TrimSpace(requestID)
	if tx == nil || chatID == uuid.Nil || requestID == "" || status == "" {
		return nil
	}
	query := tx.Model(&TaskChatRunRequest{}).Where("chat_id = ? AND request_id = ?", chatID, requestID)
	if messageID != uuid.Nil {
		query = query.Where("action_message_id IS NULL OR action_message_id = ?", messageID)
	}
	return query.Update("status", status).Error
}

// CancelTaskChatCardsForQueueItems closes chat cards that waited on queue
// items the caller is about to drop. Admission also deletes an item before
// the run is bound, and cancels the card when that admission does not start.
func CancelTaskChatCardsForQueueItems(tx *gorm.DB, items []FactoryWorkOrderQueueItem) error {
	return cancelTaskChatCardsNotified(tx, items, map[uuid.UUID]bool{})
}

func cancelTaskChatCardsNotified(tx *gorm.DB, items []FactoryWorkOrderQueueItem, notified map[uuid.UUID]bool) error {
	if tx == nil || len(items) == 0 {
		return nil
	}
	if notified == nil {
		notified = map[uuid.UUID]bool{}
	}
	for i := range items {
		var requests []TaskChatRunRequest
		err := tx.Where(
			"run_id IS NULL AND status = ? AND result->>'queue_item_id' = ?",
			TaskChatActionQueued, items[i].ID.String(),
		).Find(&requests).Error
		if err != nil {
			return err
		}
		for j := range requests {
			if err := cancelQueuedTaskChatRequest(tx, &requests[j], notified); err != nil {
				return err
			}
		}
	}
	return nil
}

func cancelQueuedTaskChatRequest(tx *gorm.DB, request *TaskChatRunRequest, notified map[uuid.UUID]bool) error {
	if err := tx.Model(request).Update("status", TaskChatActionCancelled).Error; err != nil {
		return err
	}
	request.Status = TaskChatActionCancelled
	if request.ActionMessageID != nil {
		var message TaskChatMessage
		err := tx.First(&message, "id = ?", *request.ActionMessageID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if updateErr := cancelQueuedTaskChatMessage(tx, &message); updateErr != nil {
				return updateErr
			}
		}
	}
	if notified[request.ChatID] {
		return nil
	}
	notified[request.ChatID] = true
	chat := &TaskChat{ID: request.ChatID}
	_, err := chat.AppendMessage(tx, TaskChatMessageInput{
		Kind:      TaskChatMessageNotice,
		Text:      "The queued action was cancelled.",
		Delivered: true,
	})
	return err
}

func cancelQueuedTaskChatMessage(tx *gorm.DB, message *TaskChatMessage) error {
	payload := map[string]any{}
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &payload); err != nil {
			return err
		}
	}
	if payload["state"] != TaskChatActionQueued {
		return nil
	}
	payload["state"] = TaskChatActionCancelled
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.Model(message).Updates(map[string]any{
		"data": datatypes.JSON(encoded),
		"text": TaskChatActionCancelled,
	}).Error
}

func errorsIsNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

func FindTaskChatRunRequestByRun(tx *gorm.DB, runID uuid.UUID) (*TaskChatRunRequest, error) {
	var request TaskChatRunRequest
	err := tx.Where("run_id = ?", runID).First(&request).Error
	if errorsIsNotFound(err) {
		return nil, ErrTaskChatNotFound
	}
	if err != nil {
		return nil, err
	}
	return &request, nil
}

// BindAdmittedTaskChatRequest binds the request queued for this placement
// item. A request that only waits for a pull request writer has no queue
// item id, so another admission of the same canvas does not take it.
func BindAdmittedTaskChatRequest(tx *gorm.DB, workOrderID, canvasID, runID, queueItemID uuid.UUID) error {
	if workOrderID == uuid.Nil || canvasID == uuid.Nil || runID == uuid.Nil || queueItemID == uuid.Nil {
		return nil
	}
	chat, err := FindTaskChatByWorkOrder(tx, workOrderID)
	if errors.Is(err, ErrTaskChatNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var request TaskChatRunRequest
	err = tx.Where(
		"chat_id = ? AND canvas_id = ? AND run_id IS NULL AND status = ? AND result->>'queue_item_id' = ?",
		chat.ID, canvasID, "queued", queueItemID.String(),
	).Order("created_at ASC").First(&request).Error
	if errorsIsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := request.BindRun(tx, runID, "accepted", nil); err != nil {
		return err
	}
	return markAdmittedTaskChatCard(tx, chat.ID, request.ActionMessageID, canvasID, runID)
}

func markAdmittedTaskChatCard(tx *gorm.DB, chatID uuid.UUID, messageID *uuid.UUID, canvasID, runID uuid.UUID) error {
	var message TaskChatMessage
	query := tx.Where("chat_id = ? AND kind = ? AND data->>'state' = ?", chatID, TaskChatMessageAction, TaskChatActionQueued)
	if messageID != nil {
		query = query.Where("id = ?", *messageID)
	} else {
		query = query.Where("data->>'canvas_id' = ?", canvasID.String()).Order("sequence ASC")
	}
	err := query.First(&message).Error
	if errorsIsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var payload map[string]any
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &payload); err != nil {
			return err
		}
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["state"] = TaskChatActionRunning
	payload["run_id"] = runID.String()
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.Model(&message).Updates(map[string]any{"data": datatypes.JSON(encoded), "text": TaskChatActionRunning}).Error
}

// MarkTaskChatRunStartedByChat records that a run the chat started was
// requested by the chat. The start event is written before the request is
// bound, so this updates that event.
func MarkTaskChatRunStartedByChat(tx *gorm.DB, runID uuid.UUID) error {
	if runID == uuid.Nil {
		return nil
	}
	var message TaskChatMessage
	err := tx.Where("author_run_id = ? AND kind = ?", runID, TaskChatMessageRunEvent).
		Order("sequence DESC").
		First(&message).Error
	if errorsIsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var payload map[string]any
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &payload); err != nil {
			return err
		}
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["started_by"] = "chat"
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.Model(&message).Update("data", datatypes.JSON(encoded)).Error
}

func (request *TaskChatRunRequest) BindRun(tx *gorm.DB, runID uuid.UUID, status string, result datatypes.JSON) error {
	if err := request.RecordRunInput(tx, runID); err != nil {
		return err
	}
	request.RunID = &runID
	request.Status = status
	if len(result) > 0 {
		request.Result = result
	}
	return tx.Model(request).Updates(map[string]any{
		"run_id": request.RunID,
		"status": request.Status,
		"result": request.Result,
	}).Error
}
