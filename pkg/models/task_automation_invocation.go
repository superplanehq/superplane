package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TaskAutomationInstructionsKey = "task_assistant_instructions"

// AssistantAutomationUnavailable explains why an automation cannot receive task-only input.
func AssistantAutomationUnavailable(nodes []Node) string {
	if FactoryAppTemplateID(nodes) != FactoryAppTemplateCustomAutomationID {
		return "Only custom task automations can be invoked by the task assistant."
	}
	promptStep := false
	for _, node := range nodes {
		metadata, _ := node.Metadata[FactoryAppTemplateMetadataKey].(map[string]any)
		if metadata["runsOnTask"] == false {
			return "This automation runs without a task."
		}
		steps, _ := node.Configuration["steps"].([]any)
		for _, raw := range steps {
			step, _ := raw.(map[string]any)
			if step["type"] == "prompt" {
				promptStep = true
			}
			if step["type"] == "chat" {
				return "Chat steps are not supported. Use a finite prompt step."
			}
		}
	}
	if AssistantAutomationTriggerID(nodes) == "" {
		return "This automation needs trigger-specific input, such as a pull request event."
	}
	if !promptStep {
		return "This automation has no prompt step to receive instructions."
	}
	return ""
}

// AssistantAutomationTriggerID selects the task-entry trigger used by custom editors.
func AssistantAutomationTriggerID(nodes []Node) string {
	for _, node := range nodes {
		if node.Type != NodeTypeTrigger {
			continue
		}
		if node.ID == "on-task" || (node.ID == "on-run" && node.Ref.Trigger != nil && node.Ref.Trigger.Name == "onRun") {
			return node.ID
		}
	}
	return ""
}

// SetTaskAssistantInstructions stores per-run input without editing the canvas version.
func (r *CanvasRun) SetTaskAssistantInstructions(tx *gorm.DB, instructions string) error {
	input, _ := r.Input.Data().(map[string]any)
	if input == nil {
		input = map[string]any{}
	}
	input[TaskAutomationInstructionsKey] = instructions
	r.Input = NewJSONValue(input)
	return tx.Model(r).Update("input", r.Input).Error
}

func (r *CanvasRun) TaskAssistantInstructions() string {
	input, _ := r.Input.Data().(map[string]any)
	value, _ := input[TaskAutomationInstructionsKey].(string)
	return value
}

// RequireActiveTaskAssistant rechecks persisted authority, not environment flags.
func RequireActiveTaskAssistant(tx *gorm.DB, sessionID, runID, taskID uuid.UUID) (*FactoryPlanningSession, error) {
	var session FactoryPlanningSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", sessionID).First(&session).Error; err != nil {
		return nil, err
	}
	if !session.IsTaskAssistant() || session.State == PlanningSessionStateEnded || session.CanvasRunID == nil || *session.CanvasRunID != runID || session.DraftWorkOrderID == nil || *session.DraftWorkOrderID != taskID {
		return nil, errors.New("only the active task assistant can invoke automations")
	}
	return &session, nil
}
