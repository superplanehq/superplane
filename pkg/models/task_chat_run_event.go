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
	starter := taskChatRunStarter(tx, order, run)
	text := fmt.Sprintf("%s %s", automationName, state)
	if stageName != "" {
		text = fmt.Sprintf("%s in %s %s", automationName, stageName, state)
	}
	payload := map[string]any{
		"state":           state,
		"automation_name": automationName,
		"stage":           stageName,
		"started_by":      starter.Kind,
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
	payload["canvas_id"] = run.WorkflowID.String()
	if starter.UserID != "" {
		payload["started_by_user_id"] = starter.UserID
	}
	if starter.UserName != "" {
		payload["started_by_name"] = starter.UserName
	}
	if starter.Trigger != "" {
		payload["trigger"] = starter.Trigger
	}
	assistant, err := taskChatRunIsAssistant(tx, order, run)
	if err != nil {
		return err
	}
	if assistant {
		payload["assistant"] = true
	}
	checkRows, err := taskChatRunChecks(tx, order, run.ID)
	if err != nil {
		return err
	}
	if len(checkRows) > 0 {
		payload["checks"] = checkRows
	}
	artifactRows, err := taskChatRunArtifacts(tx, order.ID, run.ID)
	if err != nil {
		return err
	}
	if len(artifactRows) > 0 {
		payload["artifact_versions"] = artifactRows
	}
	if state == "started" || state == "running" {
		line := "The run is in progress."
		if automationName != "" {
			line = automationName + " is in progress."
		}
		payload["activity"] = []string{line}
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
	if state == "finished" || state == "failed" || state == "cancelled" {
		if err := FinishRunningTaskChatAction(tx, run.ID, state); err != nil {
			return err
		}
	}
	if chat.CanvasRunID != nil && *chat.CanvasRunID == run.ID && (state == "finished" || state == "failed" || state == "cancelled") {
		return tx.Model(chat).Where("canvas_run_id = ?", run.ID).Updates(map[string]any{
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
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return uuid.Nil, uuid.Nil, nil
		}
		return uuid.Nil, uuid.Nil, err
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
	} else if !errors.Is(chatErr, ErrTaskChatNotFound) {
		return uuid.Nil, uuid.Nil, chatErr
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

func taskChatRunIsAssistant(tx *gorm.DB, order *FactoryWorkOrder, run *CanvasRun) (bool, error) {
	if order == nil || run == nil {
		return false, nil
	}
	var factory Factory
	err := tx.Select("assistant_canvas_id").First(&factory, "id = ?", order.FactoryID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return factory.AssistantCanvasID != nil && *factory.AssistantCanvasID == run.WorkflowID, nil
}

func taskChatRunChecks(tx *gorm.DB, order *FactoryWorkOrder, runID uuid.UUID) ([]map[string]any, error) {
	checks, err := order.ListChecks(tx)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0)
	for _, check := range checks {
		if check.RunID == nil || *check.RunID != runID {
			continue
		}
		rows = append(rows, map[string]any{"key": check.Key, "name": check.Name, "level": check.Level})
	}
	return rows, nil
}

func taskChatRunArtifacts(tx *gorm.DB, orderID, runID uuid.UUID) ([]map[string]any, error) {
	versions, err := ListArtifactVersionsByRun(tx, orderID, runID)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(versions))
	for _, version := range versions {
		name := version.ArtifactID.String()
		artifact := &FactoryWorkOrderArtifact{}
		if err := tx.Select("key").First(artifact, "id = ?", version.ArtifactID).Error; err == nil && artifact.Key != nil && *artifact.Key != "" {
			name = *artifact.Key
		}
		rows = append(rows, map[string]any{
			"key":         name,
			"artifact_id": version.ArtifactID.String(),
			"version":     version.Version,
		})
	}
	return rows, nil
}

func taskChatOrderForRun(tx *gorm.DB, run *CanvasRun) (*FactoryWorkOrder, error) {
	if run != nil && run.FactoryContext != nil {
		if id, err := uuid.Parse(run.FactoryContext.Data().WorkOrderID); err == nil && id != uuid.Nil {
			order := &FactoryWorkOrder{}
			if err := tx.First(order, "id = ?", id).Error; err == nil {
				return order, nil
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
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

// taskChatRunStarter says who started a run: a person, the chat for a person,
// or a trigger such as a schedule, a webhook, or a task moving in.
type taskChatRunStarterInfo struct {
	Kind     string
	UserID   string
	UserName string
	Trigger  string
}

func taskChatRunStarter(tx *gorm.DB, order *FactoryWorkOrder, run *CanvasRun) taskChatRunStarterInfo {
	starter := taskChatRunStarterInfo{Kind: "trigger"}
	if run.FactoryContext != nil {
		starter.Trigger = run.FactoryContext.Data().Trigger
	}
	if request, err := FindTaskChatRunRequestByRun(tx, run.ID); err == nil && request != nil {
		starter.Kind = "chat"
		if request.ActingUserID != nil {
			starter.UserID = request.ActingUserID.String()
			starter.UserName = taskChatUserName(tx, order, *request.ActingUserID)
		}
		return starter
	}
	if run.FactoryContext != nil && run.FactoryContext.Data().InitiatorID != "" {
		context := run.FactoryContext.Data()
		starter.Kind = "user"
		starter.UserID = context.InitiatorID
		starter.UserName = context.InitiatorName
	}
	return starter
}

func taskChatUserName(tx *gorm.DB, order *FactoryWorkOrder, userID uuid.UUID) string {
	user, err := FindMaybeDeletedUserByIDInTransaction(tx, order.OrganizationID.String(), userID.String())
	if err != nil || user == nil {
		return ""
	}
	return user.Name
}
