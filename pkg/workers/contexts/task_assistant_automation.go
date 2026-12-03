package contexts

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// StartAssistantAutomation uses task input regardless of the current column.
// It creates no line dispatch, so completion does not advance the task.
func StartAssistantAutomation(db *gorm.DB, sessionID, assistantRunID uuid.UUID, order *models.FactoryWorkOrder, canvasID uuid.UUID, instructions, requestID string) (*models.CanvasEvent, error) {
	var event *models.CanvasEvent
	err := db.Transaction(func(tx *gorm.DB) error {
		session, err := models.RequireActiveTaskAssistant(tx, sessionID, assistantRunID, order.ID)
		if err != nil {
			return err
		}
		if err := order.LockForUpdate(tx); err != nil {
			return err
		}
		if session.FactoryID != order.FactoryID || session.OrganizationID != order.OrganizationID || order.IsArchived() || order.State == models.FactoryWorkOrderStateClosed {
			return errors.New("task is not available")
		}
		canvas, err := models.FindCanvasInTransaction(tx, order.OrganizationID, canvasID)
		if err != nil {
			return err
		}
		if canvas.FactoryID == nil || *canvas.FactoryID != order.FactoryID {
			return errors.New("automation is not in this workspace")
		}
		nodes, _, err := models.FindLiveCanvasSpecInTransaction(tx, canvas.ID)
		if err != nil {
			return err
		}
		if reason := models.AssistantAutomationUnavailable(nodes); reason != "" {
			return errors.New(reason)
		}
		if err := order.RequireExecutionOwner(tx, true); err != nil {
			return err
		}
		if err := order.ValidateSubscriptionCanvasModels(tx, canvas.ID, ""); err != nil {
			return err
		}
		node, err := models.FindCanvasNode(tx, canvas.ID, models.AssistantAutomationTriggerID(nodes))
		if err != nil {
			return err
		}
		// SourceRunID records provenance without making the assistant wait for a child callback.
		event, err = NewEventContext(tx, node, nil, nil).WithSourceRun(&assistantRunID).buildEvent(factory.OnWorkOrderPayloadType, workOrderCreatedPayload(tx, order))
		if err != nil {
			return err
		}
		created, err := node.CreateDeduplicatedRootEvent(tx, event, "assistant|"+session.ID.String()+"|"+requestID)
		if err != nil {
			return err
		}
		run, err := models.FindCanvasRunInTransaction(tx, canvas.ID, event.RunID)
		if err != nil {
			return err
		}
		if !created {
			if run.TaskAssistantInstructions() != instructions {
				return errors.New("request_id was already used with different instructions")
			}
			return nil
		}
		if err := run.SetTaskAssistantInstructions(tx, instructions); err != nil {
			return err
		}
		return order.RecordRefinementRun(tx, run.ID)
	})
	return event, err
}

func (b *NodeConfigurationBuilder) applyTaskAssistantInstructions(resolved map[string]any) (map[string]any, error) {
	steps, _ := resolved["steps"].([]any)
	if b.tx == nil || b.nodeID == "" || len(steps) == 0 {
		return resolved, nil
	}
	runID, err := b.executionRunID()
	if err != nil {
		return nil, err
	}
	if runID == uuid.Nil {
		return resolved, nil
	}
	run, err := models.FindCanvasRunInTransaction(b.tx, b.workflowID, runID)
	if err != nil {
		return nil, err
	}
	if b.nodeID == "task-assistant" {
		session, err := models.FindPlanningSessionByRun(b.tx, runID)
		if err != nil && !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
			return nil, err
		}
		if session != nil && session.IsTaskAssistant() {
			for _, raw := range steps {
				step, _ := raw.(map[string]any)
				if step["type"] == "prompt" {
					step["prompt"] = models.TaskAssistantInstructions + "\n\nRead analysis_continuation.md for the current task and conversation."
				}
			}
			return resolved, nil
		}
	}
	instructions := run.TaskAssistantInstructions()
	if instructions == "" {
		return resolved, nil
	}
	node, err := models.FindCanvasNode(b.tx, b.workflowID, b.nodeID)
	if err != nil {
		return nil, err
	}
	if !isAgentModelRunner(node.ComponentName()) {
		return resolved, nil
	}
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		if step["type"] != "prompt" {
			continue
		}
		prompt, _ := step["prompt"].(string)
		step["prompt"] = prompt + "\n\nInstructions for this run from the task assistant:\n" + instructions
	}
	return resolved, nil
}
