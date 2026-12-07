package factories

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// TaskChatAutomationView is one automation the assistant can see.
type TaskChatAutomationView struct {
	ManifestID  string `json:"manifest_id"`
	CanvasID    string `json:"canvas_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	StageID     string `json:"stage_id,omitempty"`
	StageName   string `json:"stage_name,omitempty"`
	RunContext  string `json:"run_context"`
	CanRun      bool   `json:"can_run"`
	Reason      string `json:"reason,omitempty"`
	WritesPR    bool   `json:"writes_pr"`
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
		view := TaskChatAutomationView{
			ManifestID:  manifestByCanvas[canvas.ID],
			CanvasID:    canvas.ID.String(),
			Name:        canvas.Name,
			Description: canvas.Description,
			StageID:     stageByCanvas[canvas.ID],
			RunContext:  "task",
			CanRun:      true,
			WritesPR:    canvasWritesPullRequest(tx, canvas.ID),
		}
		if view.ManifestID == "" {
			view.ManifestID = canvas.ID.String()
		}
		if canvas.ColumnKey != nil {
			view.StageID = *canvas.ColumnKey
		}
		if reason := automationRunBlock(tx, canvas); reason != "" {
			view.CanRun = false
			view.RunContext = "workspace"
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
) (map[string]any, []models.CanvasEvent, error) {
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
	message, err := storeTaskChatCard(tx, chat, card, input.Actor)
	if err != nil {
		return nil, nil, err
	}
	body := map[string]any{"status": card.State, "card_id": message.ID.String()}
	if card.RunID != "" {
		body["run_id"] = card.RunID
		body["status"] = "accepted"
	}
	if card.State == models.TaskChatActionProposed || card.State == models.TaskChatActionClassAlwaysConfirm {
		body["status"] = "proposed"
	}
	var events []models.CanvasEvent
	if effects != nil {
		events = effects.Events
	}
	return body, events, nil
}

// AskTaskChatUser stores one open question for the calling run.
func AskTaskChatUser(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID, automationName string, questions []models.TaskChatQuestionInput) (*models.TaskChatMessage, error) {
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, err
	}
	for _, question := range questions {
		for _, option := range question.Options {
			if option.Action == nil {
				continue
			}
			if _, _, err := resolveTaskChatCanvas(tx, &models.Factory{ID: order.FactoryID, OrganizationID: order.OrganizationID}, option.Action.Automation); err != nil {
				return nil, err
			}
		}
	}
	return chat.AskQuestions(tx, runID, "", automationName, questions)
}

// PostTaskChatRunMessage records a progress note from a run.
func PostTaskChatRunMessage(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID, text string) (*models.TaskChatMessage, error) {
	chat, err := models.EnsureTaskChat(tx, order)
	if err != nil {
		return nil, err
	}
	return chat.PostRunMessage(tx, runID, text)
}

// SearchTaskChatMessages returns older messages that match the query.
func SearchTaskChatMessages(tx *gorm.DB, order *models.FactoryWorkOrder, query string, limit int) ([]models.TaskChatMessage, error) {
	chat, err := models.FindTaskChatByWorkOrder(tx, order.ID)
	if err != nil {
		return nil, err
	}
	return chat.ListMessagesBefore(tx, chat.CreatedAt.AddDate(100, 0, 0), query, limit)
}

// RecordTaskChatDecision pins a decision the user can see and remove.
func RecordTaskChatDecision(tx *gorm.DB, order *models.FactoryWorkOrder, actor uuid.UUID, text string, sourceID uuid.UUID) (*models.TaskChatMessage, error) {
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
	return chat.AppendMessage(tx, models.TaskChatMessageInput{
		Kind:         models.TaskChatMessageDecision,
		Text:         strings.TrimSpace(text),
		Data:         data,
		AuthorUserID: &actor,
		SourceID:     source,
		Delivered:    true,
	})
}
