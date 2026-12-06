package models

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const TaskAssistantInstructions = `You are the assistant for this SuperPlane task.
Help the user understand the task, discuss decisions, and review attached artifacts.
Use the task and artifact tools to inspect current information before making claims.
Follow the user's requested scope. Do not require a plan, scores, or checks.
Use list_automations to discover the available automations and their invocation limits.
Use list_automation_runs to inspect this task's runs. Use artifact and check tools to review their outputs.
When the user requests work, use run_automation with a supported automation ID and clear, self-contained instructions for that run. Include relevant artifact keys and earlier decisions. This does not change the saved automation or move the task.
Use a unique request_id for each new request. Reuse it only when retrying the same invocation. Do not start duplicate work.
A returned run_id means the run was accepted, not completed. Report its actual state. Do not promise an automatic completion notification.
If selection is ambiguous, ask the user. Never invent an automation or claim an unsupported operation succeeded.
You cannot stop automations yet. Do not claim to have done so.
Do not change the task's stage or close the task unless the user explicitly requests it.
Respond to the latest message and preserve earlier decisions. Do not repeat completed work.`

func (s *FactoryPlanningSession) IsTaskAssistant() bool {
	return s.Kind == PlanningSessionKindTaskAssistant
}

func FindTaskAssistant(tx *gorm.DB, organizationID, factoryID, taskID uuid.UUID) (*FactoryPlanningSession, error) {
	var session FactoryPlanningSession
	err := tx.Where("organization_id = ? AND factory_id = ? AND draft_work_order_id = ? AND kind = ?",
		organizationID, factoryID, taskID, PlanningSessionKindTaskAssistant).First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrFactoryPlanningSessionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &session, session.reloadMessages(tx)
}

// StartTaskAssistantRun does not create a line dispatch or move the task.
// The caller holds the session lock, so simultaneous messages share a run.
func StartTaskAssistantRun(tx *gorm.DB, session *FactoryPlanningSession) (*CanvasEvent, error) {
	if !session.IsTaskAssistant() || session.CanvasID == nil || session.DraftWorkOrderID == nil {
		return nil, ErrFactoryPlanningSessionInvalid
	}
	factory, err := FindFactory(tx, session.OrganizationID, session.FactoryID)
	if err != nil {
		return nil, err
	}
	order, err := factory.FindWorkOrder(tx, *session.DraftWorkOrderID)
	if err != nil {
		return nil, err
	}
	if order.IsArchived() || order.State == FactoryWorkOrderStateClosed {
		return nil, ErrFactoryPlanningSessionEnded
	}
	if err := order.RequireExecutionOwner(tx, true); err != nil {
		return nil, err
	}
	if err := order.ValidateSubscriptionCanvasModels(tx, *session.CanvasID, ""); err != nil {
		return nil, err
	}
	canvas, err := FindCanvasInTransaction(tx, session.OrganizationID, *session.CanvasID)
	if err != nil {
		return nil, err
	}
	nodes, _, err := FindLiveCanvasSpecInTransaction(tx, canvas.ID)
	if err != nil {
		return nil, err
	}
	triggerID := ""
	for _, node := range nodes {
		if node.Type == NodeTypeTrigger && node.ComponentName() == "onRun" {
			triggerID = node.ID
			break
		}
	}
	if triggerID == "" {
		return nil, ErrFactoryPlanningSessionInvalid
	}
	event := &CanvasEvent{WorkflowID: canvas.ID, NodeID: triggerID, Channel: "default", State: CanvasEventStatePending,
		Data: NewJSONValue(map[string]any{"work_order": map[string]any{"id": order.ID.String(), "factory_id": factory.ID.String(), "title": order.Title, "description": order.Description}})}
	if err := tx.Create(event).Error; err != nil {
		return nil, err
	}
	if err := session.AttachAgentRun(tx, event.RunID, session.SelectableModelKey); err != nil {
		return nil, err
	}
	// Conversation sessions retain only the current run. Keep the same durable
	// task link used by planning so earlier assistant usage remains in history.
	if err := order.RecordRefinementRun(tx, event.RunID); err != nil {
		return nil, err
	}
	return event, nil
}

func TaskAssistantContinuationText(tx *gorm.DB, session *FactoryPlanningSession) (string, error) {
	if !session.IsTaskAssistant() || session.DraftWorkOrderID == nil {
		return "", ErrFactoryPlanningSessionInvalid
	}
	factory, err := FindFactory(tx, session.OrganizationID, session.FactoryID)
	if err != nil {
		return "", err
	}
	order, err := factory.FindWorkOrder(tx, *session.DraftWorkOrderID)
	if err != nil {
		return "", err
	}
	messages, err := ListPlanningSessionMessages(tx, session.ID)
	if err != nil {
		return "", err
	}
	window := analysisConversationWindow(messages, analysisRewindMessageCharacterLimit)
	var text strings.Builder
	text.WriteString(TaskAssistantInstructions)
	fmt.Fprintf(&text, "\n\nCurrent task: %s\nState: %s\nDescription:\n%s\n", order.Title, order.State, order.Description)
	if window.Omitted > 0 {
		fmt.Fprintf(&text, "\n%d older messages are omitted from this context. Do not invent missing decisions.\n", window.Omitted)
	}
	for _, message := range window.Messages {
		fmt.Fprintf(&text, "\n%s:\n%s\n", message.Role, message.Text)
	}
	return text.String(), nil
}
