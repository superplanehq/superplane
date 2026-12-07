package models

import (
	"fmt"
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
	startedBy := "trigger"
	if request, findErr := FindTaskChatRunRequestByRun(tx, run.ID); findErr == nil && request != nil {
		startedBy = "chat"
	}
	text := fmt.Sprintf("%s %s", automationName, state)
	if stageName != "" {
		text = fmt.Sprintf("%s in %s %s", automationName, stageName, state)
	}
	data, err := jsonData(map[string]any{
		"state":           state,
		"automation_name": automationName,
		"stage":           stageName,
		"started_by":      startedBy,
		"run_id":          run.ID.String(),
		"run_state":       run.State,
		"result":          run.Result,
	})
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
		chat, chatErr := FindTaskChatByRun(tx, runID)
		if chatErr != nil {
			return uuid.Nil, uuid.Nil, nil
		}
		order := &FactoryWorkOrder{}
		if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		state := "finished"
		if run.Result == CanvasRunResultFailed {
			state = "failed"
		}
		if run.Result == CanvasRunResultCancelled {
			state = "cancelled"
		}
		if err := RecordTaskChatRunEvent(tx, order, run, state, "Assistant", ""); err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		return order.FactoryID, order.ID, nil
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
	if err := RecordTaskChatRunEvent(tx, order, run, state, execution.StepName, ""); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return order.FactoryID, order.ID, nil
}
