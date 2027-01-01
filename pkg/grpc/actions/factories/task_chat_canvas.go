package factories

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	taskChatCanvasName    = "Task assistant"
	taskChatTriggerNodeID = "on-task"
	taskChatAgentNodeID   = "assistant"

	assistantRunFailedNotice = "The assistant failed to start. Send a new message to try again."
)

// ensureTaskChatCanvas creates the hidden assistant automation for a workspace.
// It is not a manifest stage and it has no board column.
func ensureTaskChatCanvas(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory) (uuid.UUID, error) {
	if err := factoryModel.LockForUpdate(tx); err != nil {
		return uuid.Nil, err
	}
	var current models.Factory
	if err := tx.Select("assistant_canvas_id").First(&current, "id = ?", factoryModel.ID).Error; err != nil {
		return uuid.Nil, err
	}
	factoryModel.AssistantCanvasID = current.AssistantCanvasID
	if factoryModel.AssistantCanvasID != nil {
		canvas, err := models.FindCanvasInTransaction(tx, factoryModel.OrganizationID, *factoryModel.AssistantCanvasID)
		if err == nil && canvas.LiveVersionID != nil {
			if err := refreshTaskChatCanvas(tx, factoryModel, canvas); err != nil {
				return uuid.Nil, err
			}
			return canvas.ID, nil
		}
	}
	agent := assistantAgent(tx, factoryModel)
	doc := buildTaskChatCanvas(agent, factoryModel.AssistantConfig(), resolveVCSInstallationName(tx, factoryModel))
	nodes, edges, err := doc.Parse(deps.Registry, factoryModel.OrganizationID.String())
	if err != nil {
		return uuid.Nil, err
	}
	if _, ok := authentication.GetUserIdFromMetadata(ctx); !ok {
		owners, err := models.ListOrganizationOwners(tx, factoryModel.OrganizationID)
		if err != nil {
			return uuid.Nil, err
		}
		if len(owners) == 0 {
			return uuid.Nil, grpcerrors.FailedPrecondition(nil, "The workspace needs an owner to create the task assistant.")
		}
		ctx = authentication.SetUserIdInMetadata(ctx, owners[0].ID.String())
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
	model := strings.TrimSpace(factoryModel.AssistantConfig().Model)
	if base != nil && base.Component == models.CursorRunnerComponent {
		// Cursor does not support assistant replies or waiting for the next turn.
		base = fillCustomProviderModel(tx, factoryModel, intakeAgentFromInstallations(tx, factoryModel))
		if base == nil {
			base = &intakeAgent{Component: models.SuperPlaneRunnerComponent}
		}
	}
	if component == "" {
		if base == nil || model == "" {
			return base
		}
		copied := *base
		copied.Model = model
		return &copied
	}
	agent := &intakeAgent{Component: component, Model: model}
	if base != nil && base.Component == component {
		agent.Credentials = base.Credentials
		agent.LLMProvider = base.LLMProvider
		if agent.Model == "" {
			agent.Model = base.Model
		}
		return agent
	}
	credentials, provider := credentialsForAssistantComponent(tx, factoryModel, component)
	agent.Credentials = credentials
	agent.LLMProvider = provider
	return agent
}

func credentialsForAssistantComponent(tx *gorm.DB, factoryModel *models.Factory, component string) (map[string]any, string) {
	integrations, err := factoryAutomationIntegrations(tx, factoryModel.OrganizationID)
	if err != nil {
		return nil, ""
	}
	for _, spec := range intakeAgentSpecs {
		if spec.component != component {
			continue
		}
		for i := range integrations {
			if integrations[i].AppName != spec.integrationApp {
				continue
			}
			agent := intakeAgentFromIntegration(&integrations[i])
			if agent == nil {
				continue
			}
			return agent.Credentials, agent.LLMProvider
		}
	}
	return nil, ""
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

func buildTaskChatCanvas(agent *intakeAgent, assistant models.FactoryAssistantConfig, vcsName string) *yaml.Canvas {
	prompt := "You are the assistant for this task. Explain results and direct work across the workspace automations. " +
		"Nothing on the task should surprise the user. When the next action is evident, do it and show it. When it is not, explain it and ask. " +
		"Use the task chat tools. Do not change artifacts, checks, or pull requests yourself. Automations do that work. " +
		"Your final reply is posted to the task chat for you. Use post_message only for a short progress note while you work. Do not post your final reply with post_message. " +
		"Start or offer only automations with can_run true. To change code on the task's open pull request, start Implement with the new context in instructions and the pull request in revision."
	if extra := strings.TrimSpace(assistant.Instructions); extra != "" {
		prompt += "\n\nWorkspace instructions:\n" + extra
	}
	configuration := intakeRunnerConfiguration(agent, vcsName)
	configuration[models.AutomationRequestedModelKey] = strings.TrimSpace(assistant.Model)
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

// refreshTaskChatCanvas writes a later assistant Apply onto the hidden canvas.
// A saved canvas is not left on the configuration from the first run.
func refreshTaskChatCanvas(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas) error {
	agent := assistantAgent(tx, factoryModel)
	doc := buildTaskChatCanvas(agent, factoryModel.AssistantConfig(), resolveVCSInstallationName(tx, factoryModel))
	desired := agentSettingsNode(agent, doc.Spec.Nodes[1].Configuration)
	node := &models.CanvasNode{}
	err := tx.Where("workflow_id = ? AND node_id = ?", canvas.ID, taskChatAgentNodeID).First(node).Error
	if err != nil {
		return err
	}
	if assistantNodeCurrent(node, desired) {
		return nil
	}
	node.Configuration = datatypes.NewJSONType(desired.Configuration)
	node.Ref = datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: desired.Component}})
	if err := tx.Save(node).Error; err != nil {
		return err
	}
	if canvas.LiveVersionID == nil {
		return nil
	}
	version, err := models.FindCanvasVersionInTransaction(tx, canvas.ID, *canvas.LiveVersionID)
	if err != nil {
		return err
	}
	for i := range version.Nodes {
		if version.Nodes[i].ID != taskChatAgentNodeID {
			continue
		}
		version.Nodes[i].Configuration = desired.Configuration
		version.Nodes[i].Ref.Component = &models.ComponentRef{Name: desired.Component}
	}
	return tx.Model(version).Update("nodes", version.Nodes).Error
}

func assistantNodeCurrent(node *models.CanvasNode, desired yaml.Node) bool {
	if node.ComponentName() != desired.Component {
		return false
	}
	current := node.Configuration.Data()
	return assistantPrompt(current) == assistantPrompt(desired.Configuration) &&
		assistantConfigString(current, "model") == assistantConfigString(desired.Configuration, "model") &&
		assistantConfigJSON(current, models.AutomationRequestedModelKey) == assistantConfigJSON(desired.Configuration, models.AutomationRequestedModelKey) &&
		assistantConfigJSON(current, "credentials") == assistantConfigJSON(desired.Configuration, "credentials") &&
		assistantConfigJSON(current, "environmentFrom") == assistantConfigJSON(desired.Configuration, "environmentFrom") &&
		assistantConfigString(current, "llmProvider") == assistantConfigString(desired.Configuration, "llmProvider")
}

func assistantConfigJSON(config map[string]any, key string) string {
	encoded, err := json.Marshal(config[key])
	if err != nil {
		return ""
	}
	return string(encoded)
}

func assistantPrompt(config map[string]any) string {
	steps, _ := config["steps"].([]any)
	if len(steps) == 0 {
		return ""
	}
	step, _ := steps[0].(map[string]any)
	prompt, _ := step["prompt"].(string)
	return prompt
}

func assistantConfigString(config map[string]any, key string) string {
	value, _ := config[key].(string)
	return value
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
	if order != nil && order.TaskChatDiscussionAllowed(tx) != nil {
		return nil, nil
	}
	if _, err := chat.AppendMessage(tx, models.TaskChatMessageInput{
		Kind:      models.TaskChatMessageNotice,
		Text:      text,
		Delivered: false,
	}); err != nil {
		return nil, err
	}
	previousChat := *chat
	var previousFactory models.Factory
	if factoryModel != nil {
		previousFactory = *factoryModel
	}
	var events []models.CanvasEvent
	err := tx.Transaction(func(inner *gorm.DB) error {
		woke, wakeErr := wakeTaskChatAssistant(ctx, deps, inner, factoryModel, order, chat)
		events = woke
		return wakeErr
	})
	if err != nil {
		*chat = previousChat
		if factoryModel != nil {
			*factoryModel = previousFactory
		}
		if !taskChatBillingBlocked(err) {
			log.WithError(err).Warnf("failed to wake task chat %s", chat.ID)
		}
		return nil, nil
	}
	return events, nil
}

func assistantDidNotStartReason(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder) string {
	if factoryModel != nil && factoryModel.OnboardingConfigValue().CodexSubscription {
		owners, err := order.ListAssignees(tx)
		if err != nil || len(owners) != 1 {
			return "The assistant did not start. Assign one owner to this task."
		}
		eligible, err := models.SubscriptionOwnerEligible(tx, order.OrganizationID, order.FactoryID, owners[0].UserID)
		if err != nil || !eligible {
			return "The assistant did not start. The owner is not eligible to run agents."
		}
	}
	return "The assistant did not start."
}

func taskChatBillingBlocked(err error) bool {
	return errors.Is(err, billing.ErrPaymentMethodRequired) || errors.Is(err, billing.ErrHostedSubscriptionRequired)
}

// WakeTaskChatForFinishedRun wakes the assistant when a run the chat started
// finishes. The assistant's own run does not start another turn.
func WakeTaskChatForFinishedRun(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, runID uuid.UUID) ([]models.CanvasEvent, *models.Factory, *models.FactoryWorkOrder, error) {
	var events []models.CanvasEvent
	var factoryModel *models.Factory
	var order *models.FactoryWorkOrder
	err := tx.Transaction(func(inner *gorm.DB) error {
		var callErr error
		events, factoryModel, order, callErr = finishTaskChatRunWake(ctx, deps, inner, runID)
		return callErr
	})
	return events, factoryModel, order, err
}

func finishTaskChatRunWake(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, runID uuid.UUID) ([]models.CanvasEvent, *models.Factory, *models.FactoryWorkOrder, error) {
	request, err := models.FindTaskChatRunRequestByRun(tx, runID)
	if errors.Is(err, models.ErrTaskChatNotFound) || request == nil {
		chat, chatErr := models.FindTaskChatByRun(tx, runID)
		if chatErr == nil && chat.CanvasRunID != nil && *chat.CanvasRunID == runID {
			order := &models.FactoryWorkOrder{}
			if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
				return nil, nil, nil, err
			}
			factoryModel := &models.Factory{}
			if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
				return nil, nil, nil, err
			}
			return finishAssistantCanvasRun(ctx, deps, tx, factoryModel, order, chat, runID)
		}
		if chatErr != nil && !errors.Is(chatErr, models.ErrTaskChatNotFound) {
			return nil, nil, nil, chatErr
		}
		return wakeIdleAssistantAfterItsRun(ctx, deps, tx, runID)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	chat, err := models.FindTaskChat(tx, request.ChatID)
	if err != nil {
		return nil, nil, nil, err
	}
	order := &models.FactoryWorkOrder{}
	if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
		return nil, nil, nil, err
	}
	factoryModel := &models.Factory{}
	if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
		return nil, nil, nil, err
	}
	if chat.CanvasRunID != nil && *chat.CanvasRunID == runID {
		return finishAssistantCanvasRun(ctx, deps, tx, factoryModel, order, chat, runID)
	}
	// Only the task chat feature wakes the assistant when a run finishes.
	if !models.TaskChatFeatureEnabled(tx, order.OrganizationID) {
		return nil, factoryModel, order, nil
	}
	events, err := noteTaskChatWake(ctx, deps, tx, factoryModel, order, chat, "A run the chat started has finished.")
	if err != nil {
		return nil, nil, nil, err
	}
	return events, factoryModel, order, nil
}

// RetryIdleTaskChatWakes starts the assistant for chats that still have an
// unread user message or answer. The finalizer calls this when an earlier
// wake failed after the run was already finished.
func RetryIdleTaskChatWakes(ctx context.Context, deps IntakeDependencies, db *gorm.DB) error {
	ids, err := models.IdleTaskChatsWithPendingMessages(db, 50)
	if err != nil {
		return err
	}
	for _, id := range ids {
		var events []models.CanvasEvent
		var factoryModel *models.Factory
		var order *models.FactoryWorkOrder
		err := db.Transaction(func(tx *gorm.DB) error {
			chat, err := models.FindTaskChat(tx, id)
			if err != nil {
				return err
			}
			order = &models.FactoryWorkOrder{}
			if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
				return err
			}
			factoryModel = &models.Factory{}
			if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
				return err
			}
			woke, err := wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
			if err != nil && taskChatBillingBlocked(err) {
				return tx.Model(chat).Update("updated_at", time.Now()).Error
			}
			events = woke
			return err
		})
		if err != nil {
			log.WithError(err).Warnf("failed to wake idle task chat %s", id)
			gaveUp, markErr := models.RecordTaskChatWakeAttempt(db, id)
			if markErr != nil {
				log.WithError(markErr).Warnf("failed to record the wake attempt for task chat %s", id)
			}
			if gaveUp {
				chat := &models.TaskChat{ID: id}
				if _, noticeErr := chat.AppendMessage(db, models.TaskChatMessageInput{
					Kind:      models.TaskChatMessageNotice,
					Text:      assistantRunFailedNotice,
					Delivered: true,
				}); noticeErr != nil {
					log.WithError(noticeErr).Warnf("failed to record the wake notice for task chat %s", id)
				}
			}
			if touchErr := db.Model(&models.TaskChat{}).Where("id = ?", id).Update("updated_at", time.Now()).Error; touchErr != nil {
				log.WithError(touchErr).Warnf("failed to move idle task chat %s back in the sweep", id)
			}
			continue
		}
		PublishTaskChatEffects(factoryModel, order, &TaskChatEffects{Events: events})
	}
	return nil
}

func wakeTaskChatAssistant(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat) ([]models.CanvasEvent, error) {
	if order != nil && order.TaskChatDiscussionAllowed(tx) != nil {
		return nil, tx.Model(chat).Update("updated_at", time.Now()).Error
	}
	if err := chat.LockForUpdate(tx); err != nil {
		return nil, err
	}
	if err := assertTaskChatBilling(tx, factoryModel.OrganizationID); err != nil {
		return nil, err
	}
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
		reason := assistantDidNotStartReason(tx, factoryModel, order)
		if _, err := chat.AppendMessage(tx, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageNotice, Text: reason, Delivered: true,
		}); err != nil {
			return nil, err
		}
		if err := models.MarkTaskChatWakeFailed(tx, chat.ID); err != nil {
			return nil, err
		}
		return nil, nil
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
	// The first prompt already contains this batch. Deliver it with the wake
	// so the runner's first /wait does not start a second turn.
	message, err := chat.BeginWait(tx)
	if err != nil {
		return nil, err
	}
	if message != nil {
		if err := chat.AcknowledgeWait(tx, message.ID); err != nil {
			return nil, err
		}
	}
	return events, nil
}

func finishAssistantCanvasRun(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat, runID uuid.UUID) ([]models.CanvasEvent, *models.Factory, *models.FactoryWorkOrder, error) {
	if err := chat.LockForUpdate(tx); err != nil {
		return nil, nil, nil, err
	}
	if err := tx.Model(chat).Where("canvas_run_id = ?", runID).Updates(map[string]any{
		"state":         models.TaskChatStateIdle,
		"canvas_run_id": nil,
	}).Error; err != nil {
		return nil, nil, nil, err
	}
	chat.State = models.TaskChatStateIdle
	chat.CanvasRunID = nil
	finished, findErr := models.FindUnscopedCanvasRun(tx, runID)
	if findErr == nil && finished.Result == models.CanvasRunResultFailed {
		return retryFailedAssistantRun(ctx, deps, tx, factoryModel, order, chat)
	}
	var pending int64
	if err := tx.Model(&models.TaskChatMessage{}).
		Where("chat_id = ? AND delivered = ? AND kind IN ? AND COALESCE(data->>'hold', '') <> 'true'", chat.ID, false, []string{models.TaskChatMessageUser, models.TaskChatMessageAnswer}).
		Count(&pending).Error; err != nil {
		return nil, nil, nil, err
	}
	if pending == 0 {
		return nil, factoryModel, order, nil
	}
	events, err := wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
	if err != nil && taskChatBillingBlocked(err) {
		return nil, factoryModel, order, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	return events, factoryModel, order, nil
}

// retryFailedAssistantRun starts one more assistant run after a failure.
// Two failed runs for the same origin stop the sweep and post one notice.
func retryFailedAssistantRun(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat) ([]models.CanvasEvent, *models.Factory, *models.FactoryWorkOrder, error) {
	if chat.WaitMessageID == nil {
		return nil, factoryModel, order, nil
	}
	if err := chat.LockForUpdate(tx); err != nil {
		return nil, nil, nil, err
	}
	if chat.State != models.TaskChatStateIdle {
		return nil, factoryModel, order, nil
	}
	count, err := models.RecordAssistantRunFailure(tx, *chat.WaitMessageID)
	if err != nil {
		return nil, nil, nil, err
	}
	if count >= models.TaskChatAssistantFailureCap {
		origin, originErr := chat.FindMessage(tx, *chat.WaitMessageID)
		if originErr == nil {
			if err := models.MarkTaskChatWakeFailedThrough(tx, chat.ID, origin.Sequence); err != nil {
				return nil, nil, nil, err
			}
		} else if err := models.MarkTaskChatWakeFailed(tx, chat.ID); err != nil {
			return nil, nil, nil, err
		}
		if _, err := chat.AppendMessage(tx, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageNotice, Text: assistantRunFailedNotice, Delivered: true,
		}); err != nil {
			return nil, nil, nil, err
		}
		return nil, factoryModel, order, nil
	}
	if err := tx.Model(&models.TaskChatMessage{}).Where("id = ? AND chat_id = ?", *chat.WaitMessageID, chat.ID).Update("delivered", false).Error; err != nil {
		return nil, nil, nil, err
	}
	events, err := wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
	if err != nil && taskChatBillingBlocked(err) {
		return nil, factoryModel, order, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	return events, factoryModel, order, nil
}

// wakeIdleAssistantAfterItsRun starts another turn when the assistant run
// finished and a message is still waiting.
func wakeIdleAssistantAfterItsRun(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, runID uuid.UUID) ([]models.CanvasEvent, *models.Factory, *models.FactoryWorkOrder, error) {
	var row struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	err := tx.Table("task_chats").
		Select("task_chats.id").
		Joins("JOIN task_chat_messages ON task_chat_messages.chat_id = task_chats.id").
		Where("task_chat_messages.author_run_id = ? AND task_chat_messages.kind = ? AND task_chats.state = ?", runID, models.TaskChatMessageRunEvent, models.TaskChatStateIdle).
		Limit(1).
		Scan(&row).Error
	if err != nil || row.ID == uuid.Nil {
		return nil, nil, nil, err
	}
	chat, err := models.FindTaskChat(tx, row.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	finished, findErr := models.FindUnscopedCanvasRun(tx, runID)
	if findErr == nil && finished.Result == models.CanvasRunResultFailed && finished.CancelledBy == nil && chat.CanvasID != nil && finished.WorkflowID == *chat.CanvasID {
		order := &models.FactoryWorkOrder{}
		if err := tx.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
			return nil, nil, nil, err
		}
		factoryModel := &models.Factory{}
		if err := tx.First(factoryModel, "id = ?", order.FactoryID).Error; err != nil {
			return nil, nil, nil, err
		}
		return retryFailedAssistantRun(ctx, deps, tx, factoryModel, order, chat)
	}
	var pending int64
	if err := tx.Model(&models.TaskChatMessage{}).
		Where("chat_id = ? AND delivered = ? AND kind IN ? AND COALESCE(data->>'hold', '') <> 'true'", chat.ID, false, []string{models.TaskChatMessageUser, models.TaskChatMessageAnswer, models.TaskChatMessageNotice}).
		Count(&pending).Error; err != nil {
		return nil, nil, nil, err
	}
	if pending == 0 {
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
	events, err := wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
	if err != nil {
		return nil, nil, nil, err
	}
	return events, factoryModel, order, nil
}
