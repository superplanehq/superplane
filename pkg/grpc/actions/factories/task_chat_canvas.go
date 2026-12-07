package factories

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/gorm"
)

const (
	taskChatCanvasName    = "Task assistant"
	taskChatTriggerNodeID = "on-task"
	taskChatAgentNodeID   = "assistant"
)

// ensureTaskChatCanvas creates the hidden assistant automation for a workspace.
// It is not a manifest stage and it has no board column.
func ensureTaskChatCanvas(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory) (uuid.UUID, error) {
	if factoryModel.AssistantCanvasID != nil {
		canvas, err := models.FindCanvasInTransaction(tx, factoryModel.OrganizationID, *factoryModel.AssistantCanvasID)
		if err == nil && canvas.LiveVersionID != nil {
			return canvas.ID, nil
		}
	}
	agent := assistantAgent(tx, factoryModel)
	doc := buildTaskChatCanvas(agent, factoryModel.AssistantConfig().Instructions, resolveVCSInstallationName(tx, factoryModel))
	nodes, edges, err := doc.Parse(deps.Registry, factoryModel.OrganizationID.String())
	if err != nil {
		return uuid.Nil, err
	}
	response, err := canvases.CreateCanvasInTransaction(
		ctx,
		tx,
		deps.Registry,
		deps.Encryptor,
		deps.AuthService,
		deps.WebhookBaseURL,
		factoryModel.OrganizationID,
		doc.Metadata.Name,
		doc.Metadata.Description,
		&factoryModel.ID,
		nodes,
		edges,
	)
	if err != nil {
		return uuid.Nil, err
	}
	canvasID, err := uuid.Parse(response.GetCanvas().GetMetadata().GetId())
	if err != nil {
		return uuid.Nil, err
	}
	if err := tx.Model(factoryModel).Update("assistant_canvas_id", canvasID).Error; err != nil {
		return uuid.Nil, err
	}
	factoryModel.AssistantCanvasID = &canvasID
	return canvasID, nil
}

func assistantAgent(tx *gorm.DB, factoryModel *models.Factory) *intakeAgent {
	base := resolveIntakeAgent(tx, factoryModel)
	component := assistantComponent(factoryModel.AssistantConfig().Agent)
	if component == "" {
		return base
	}
	agent := &intakeAgent{Component: component, Model: strings.TrimSpace(factoryModel.AssistantConfig().Model)}
	if base != nil && base.Component == component {
		agent.Credentials = base.Credentials
		agent.LLMProvider = base.LLMProvider
		if agent.Model == "" {
			agent.Model = base.Model
		}
	}
	return agent
}

func assistantComponent(agent string) string {
	switch strings.TrimSpace(agent) {
	case "claude", string(automationspecHarnessClaude):
		return "runnerClaudeCode"
	case "codex":
		return "runnerCodex"
	case "openrouter":
		return "runnerOpenRouter"
	case "superplane":
		return models.SuperPlaneRunnerComponent
	default:
		return ""
	}
}

const automationspecHarnessClaude = "claude-code"

func buildTaskChatCanvas(agent *intakeAgent, instructions, vcsName string) *yaml.Canvas {
	prompt := "You are the assistant for this task. Explain results and direct work across the workspace automations. " +
		"Nothing on the task should surprise the user. When the next action is evident, do it and show it. When it is not, explain it and ask. " +
		"Use the task chat tools. Do not change artifacts, checks, or pull requests yourself. Automations do that work."
	if extra := strings.TrimSpace(instructions); extra != "" {
		prompt += "\n\nWorkspace instructions:\n" + extra
	}
	configuration := intakeRunnerConfiguration(agent, vcsName)
	configuration["steps"] = []any{
		map[string]any{
			"name":   "Assist",
			"type":   "prompt",
			"prompt": prompt,
		},
	}
	return &yaml.Canvas{
		APIVersion: yaml.APIVersion,
		Kind:       yaml.KindCanvas,
		Metadata: &yaml.CanvasMetadata{
			Name:        taskChatCanvasName,
			Description: "Hidden task assistant. This automation is not on the board.",
		},
		Spec: &yaml.CanvasSpec{
			Edges: []yaml.Edge{{Channel: "default", SourceID: taskChatTriggerNodeID, TargetID: taskChatAgentNodeID}},
			Nodes: []yaml.Node{
				{
					ID:            taskChatTriggerNodeID,
					Name:          "On Task",
					Type:          yaml.NodeTypeTrigger,
					Component:     factory.OnWorkOrderTriggerName,
					Configuration: map[string]any{},
					Position:      yaml.Position{X: 160, Y: 80},
				},
				agentSettingsNode(agent, configuration),
			},
		},
	}
}

func agentSettingsNode(agent *intakeAgent, configuration map[string]any) yaml.Node {
	return yaml.Node{
		ID:            taskChatAgentNodeID,
		Name:          "Assistant",
		Type:          yaml.NodeTypeAction,
		Component:     agent.component(),
		Configuration: configuration,
		Position:      yaml.Position{X: 160, Y: 280},
	}
}

func noteTaskChatWake(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat, text string) ([]models.CanvasEvent, error) {
	if _, err := chat.AppendMessage(tx, models.TaskChatMessageInput{
		Kind:      models.TaskChatMessageNotice,
		Text:      text,
		Delivered: false,
	}); err != nil {
		return nil, err
	}
	return wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
}

// WakeTaskChatForFinishedRun wakes the assistant when a run the chat started
// finishes. The assistant's own run does not start another turn.
func WakeTaskChatForFinishedRun(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, runID uuid.UUID) ([]models.CanvasEvent, *models.Factory, *models.FactoryWorkOrder, error) {
	request, err := models.FindTaskChatRunRequestByRun(tx, runID)
	if errors.Is(err, models.ErrTaskChatNotFound) || request == nil {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	chat, err := models.FindTaskChat(tx, request.ChatID)
	if err != nil {
		return nil, nil, nil, err
	}
	if chat.CanvasRunID != nil && *chat.CanvasRunID == runID {
		return nil, nil, nil, nil
	}
	order := &models.FactoryWorkOrder{}
	if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
		return nil, nil, nil, err
	}
	factoryModel := &models.Factory{}
	if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
		return nil, nil, nil, err
	}
	events, err := noteTaskChatWake(ctx, deps, tx, factoryModel, order, chat, "A run the chat started has finished.")
	if err != nil {
		return nil, nil, nil, err
	}
	return events, factoryModel, order, nil
}

func wakeTaskChatAssistant(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat) ([]models.CanvasEvent, error) {
	if chat.State == models.TaskChatStateRunning && chat.CanvasRunID != nil {
		return nil, nil
	}
	canvasID, err := ensureTaskChatCanvas(ctx, deps, tx, factoryModel)
	if err != nil {
		return nil, err
	}
	chat.CanvasID = &canvasID
	events, err := workersctx.CreateWorkOrderEventsOnCanvas(tx, factoryModel, order, canvasID)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, fmt.Errorf("task assistant did not start")
	}
	run, err := models.FindCanvasRunByRootEventInTransaction(tx, events[len(events)-1].ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Model(chat).Updates(map[string]any{
		"canvas_id":     canvasID,
		"canvas_run_id": run.ID,
		"state":         models.TaskChatStateRunning,
	}).Error; err != nil {
		return nil, err
	}
	chat.CanvasRunID = &run.ID
	chat.State = models.TaskChatStateRunning
	return events, nil
}
