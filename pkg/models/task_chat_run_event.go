package models

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// RecordTaskChatRunEvent writes a run_event for a run linked to a task.
// The chat is created when the first linked run starts. Opening a task does
// not start the assistant.
func RecordTaskChatRunEvent(tx *gorm.DB, order *FactoryWorkOrder, run *CanvasRun, state, automationName, stageName string) error {
	if order == nil || run == nil {
		return nil
	}
	chat, err := EnsureTaskChat(tx, order)
	if err != nil {
		return err
	}
	var existing int64
	if err := tx.Model(&TaskChatMessage{}).
		Where("chat_id = ? AND kind = ? AND author_run_id = ? AND data->>'state' = ?", chat.ID, TaskChatMessageRunEvent, run.ID, state).
		Count(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	if stageName == "" && run.FactoryContext != nil {
		stageName = run.FactoryContext.Data().StageName
	}
	if automationName == "" && run.FactoryContext != nil {
		automationName = run.FactoryContext.Data().AutomationName
	}
	startedBy := "trigger"
	if request, findErr := FindTaskChatRunRequestByRun(tx, run.ID); findErr == nil && request != nil {
		startedBy = "chat"
	} else if run.FactoryContext != nil && run.FactoryContext.Data().InitiatorID != "" {
		startedBy = "user"
	}
	text := fmt.Sprintf("%s %s", automationName, state)
	if stageName != "" {
		text = fmt.Sprintf("%s in %s %s", automationName, stageName, state)
	}
	payload := map[string]any{
		"state":           state,
		"automation_name": automationName,
		"stage":           stageName,
		"started_by":      startedBy,
		"run_id":          run.ID.String(),
		"run_state":       run.State,
		"result":          run.Result,
	}
	if run.CreatedAt != nil && run.FinishedAt != nil {
		payload["duration_seconds"] = int(run.FinishedAt.Sub(*run.CreatedAt).Seconds())
	}
	if len(run.Errors) > 0 && strings.TrimSpace(run.Errors[0].Message) != "" {
		payload["failure_reason"] = run.Errors[0].Message
	}
	data, err := jsonData(payload)
	if err != nil {
		return err
	}
	if _, err := chat.AppendMessage(tx, TaskChatMessageInput{
		Kind:        TaskChatMessageRunEvent,
		Text:        text,
		Data:        data,
		AuthorRunID: &run.ID,
		Delivered:   true,
	}); err != nil {
		return err
	}
	if chat.CanvasRunID != nil && *chat.CanvasRunID == run.ID && (state == "finished" || state == "failed" || state == "cancelled") {
		return tx.Model(chat).Updates(map[string]any{
			"state":         TaskChatStateIdle,
			"canvas_run_id": nil,
			"updated_at":    time.Now(),
		}).Error
	}
	return nil
}

// RecordFinishedTaskChatRun writes the finished run event for a task run.
// It returns the factory and task ids when the UI should refresh the chat.
func RecordFinishedTaskChatRun(tx *gorm.DB, runID uuid.UUID) (uuid.UUID, uuid.UUID, error) {
	run, err := FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return uuid.Nil, uuid.Nil, nil
	}
	execution, err := FindWorkOrderExecutionByRunID(tx, runID)
	if err != nil {
		if !errors.Is(err, ErrFactoryWorkOrderExecutionNotFound) {
			return uuid.Nil, uuid.Nil, err
		}
		return recordFinishedTaskChatRunWithoutExecution(tx, run)
	}
	order := &FactoryWorkOrder{}
	if err := tx.First(order, "id = ?", execution.WorkOrderID).Error; err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	state := "finished"
	if run.Result == CanvasRunResultFailed || execution.Status == FactoryWorkOrderExecutionStatusFinished && run.Result == CanvasRunResultFailed {
		state = "failed"
	}
	if run.Result == CanvasRunResultCancelled {
		state = "cancelled"
	}
	stageName := ""
	if run.FactoryContext != nil {
		stageName = run.FactoryContext.Data().StageName
	}
	if err := RecordTaskChatRunEvent(tx, order, run, state, execution.StepName, stageName); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return order.FactoryID, order.ID, nil
}

func recordFinishedTaskChatRunWithoutExecution(tx *gorm.DB, run *CanvasRun) (uuid.UUID, uuid.UUID, error) {
	state := "finished"
	if run.Result == CanvasRunResultFailed {
		state = "failed"
	}
	if run.Result == CanvasRunResultCancelled {
		state = "cancelled"
	}
	if chat, chatErr := FindTaskChatByRun(tx, run.ID); chatErr == nil {
		order := &FactoryWorkOrder{}
		if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		if err := RecordTaskChatRunEvent(tx, order, run, state, "Assistant", ""); err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		return order.FactoryID, order.ID, nil
	}
	order, err := taskChatOrderForRun(tx, run)
	if err != nil || order == nil {
		return uuid.Nil, uuid.Nil, err
	}
	name := "Run"
	if run.FactoryContext != nil && run.FactoryContext.Data().AutomationName != "" {
		name = run.FactoryContext.Data().AutomationName
	}
	if err := RecordTaskChatRunEvent(tx, order, run, state, name, ""); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return order.FactoryID, order.ID, nil
}

func taskChatOrderForRun(tx *gorm.DB, run *CanvasRun) (*FactoryWorkOrder, error) {
	if run != nil && run.FactoryContext != nil {
		if id, err := uuid.Parse(run.FactoryContext.Data().WorkOrderID); err == nil && id != uuid.Nil {
			order := &FactoryWorkOrder{}
			if err := tx.First(order, "id = ?", id).Error; err == nil {
				return order, nil
			}
		}
	}
	linked, err := FindWorkOrderIDsByLinkedRunIDs(tx, []uuid.UUID{run.ID})
	if err != nil {
		return nil, err
	}
	orderID := linked[run.ID]
	if orderID == uuid.Nil {
		return nil, nil
	}
	order := &FactoryWorkOrder{}
	if err := tx.First(order, "id = ?", orderID).Error; err != nil {
		return nil, err
	}
	return order, nil
}
