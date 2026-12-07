package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const taskChatInstructionPrecedence = "Later explicit user instructions and user-approved revisions override earlier wording on the same point."

// TaskChatDispatchInstructions is the text added to one run's dispatch copy.
// Saved automation instructions stay unchanged.
func TaskChatDispatchInstructions(tx *gorm.DB, runID uuid.UUID) (string, error) {
	if runID == uuid.Nil {
		return "", nil
	}
	parts := []string{}
	request, err := FindTaskChatRunRequestByRun(tx, runID)
	if err != nil && !errors.Is(err, ErrTaskChatNotFound) {
		return "", err
	}
	if request != nil && strings.TrimSpace(request.Instructions) != "" {
		var body strings.Builder
		body.WriteString("Instructions for this run\n")
		body.WriteString(taskChatInstructionPrecedence)
		body.WriteString("\n\n")
		body.WriteString(strings.TrimSpace(request.Instructions))
		if revision := strings.TrimSpace(string(request.Revision)); revision != "" && revision != "null" && revision != "{}" {
			body.WriteString("\n\nUpdate this existing work:\n")
			body.WriteString(revision)
		}
		parts = append(parts, body.String())
	}
	chat, err := FindTaskChatByRun(tx, runID)
	if err != nil && !errors.Is(err, ErrTaskChatNotFound) {
		return "", err
	}
	if chat != nil {
		order := &FactoryWorkOrder{ID: chat.WorkOrderID, OrganizationID: chat.OrganizationID, FactoryID: chat.FactoryID}
		if err := tx.First(order).Error; err != nil {
			return "", err
		}
		context, err := BuildTaskChatTurnContext(tx, order, chat)
		if err != nil {
			return "", err
		}
		if context != "" {
			parts = append(parts, context)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// BuildTaskChatTurnContext is the server-built context for one assistant turn.
func BuildTaskChatTurnContext(tx *gorm.DB, order *FactoryWorkOrder, chat *TaskChat) (string, error) {
	if order == nil || chat == nil {
		return "", nil
	}
	snapshot, err := buildTaskChatSnapshot(tx, order, chat)
	if err != nil {
		return "", err
	}
	window, err := chat.RecentWindow(tx, TaskChatDefaultWindowRunes)
	if err != nil {
		return "", err
	}
	var body strings.Builder
	body.WriteString("You are the task assistant. Nothing that happens on the task should surprise the user. When an action is evident, do it and show it. When it is not, explain it and ask for confirmation.\n")
	body.WriteString("Starting an automation moves the task to the stage that owns that automation. Only that automation starts. Say what will also happen, including cancelled runs and later stage changes.\n")
	body.WriteString("Use list_automations for the workspace configuration. Do not assume stage names or automation ids.\n\n")
	body.WriteString(snapshot)
	body.WriteString("\n\nRecent messages:\n")
	if window.Omitted > 0 {
		fmt.Fprintf(&body, "%d older messages are omitted. Use search_chat_history to read them.\n", window.Omitted)
	}
	var origin string
	for _, turn := range window.Messages {
		if turn.ID == "" {
			fmt.Fprintf(&body, "%s: %s\n", turn.Role, turn.Text)
			continue
		}
		marker := ""
		if turn.Current {
			marker = " current"
			origin = turn.ID
		}
		fmt.Fprintf(&body, "%s %s%s: %s\n", turn.Role, turn.ID, marker, turn.Text)
	}
	if origin != "" {
		fmt.Fprintf(&body, "Use origin_message_id %s for actions in this turn.\n", origin)
	}
	return body.String(), nil
}

func buildTaskChatSnapshot(tx *gorm.DB, order *FactoryWorkOrder, chat *TaskChat) (string, error) {
	line, dispatch, err := order.placementLine(tx)
	if err != nil {
		return "", err
	}
	var body strings.Builder
	fmt.Fprintf(&body, "Task: %s\n", order.Title)
	fmt.Fprintf(&body, "State: %s\n", order.State)
	fmt.Fprintf(&body, "Stage: %s\n", placementCurrentStage(order, dispatch))
	if strings.TrimSpace(order.Description) != "" {
		fmt.Fprintf(&body, "Description:\n%s\n", strings.TrimSpace(order.Description))
	}
	if err := writeTaskChatAttachments(&body, tx, chat); err != nil {
		return "", err
	}
	if err := writeTaskChatArtifacts(&body, tx, order); err != nil {
		return "", err
	}
	if err := writeTaskChatChecks(&body, tx, order); err != nil {
		return "", err
	}
	if err := writeTaskChatPullRequests(&body, tx, order); err != nil {
		return "", err
	}
	if err := writeTaskChatRuns(&body, tx, order); err != nil {
		return "", err
	}
	if line != nil {
		_, stages, err := placementPlan(tx, line, dispatch)
		if err != nil {
			return "", err
		}
		body.WriteString("Stages:")
		for _, stage := range stages {
			fmt.Fprintf(&body, " %s (%s)", stage.Name, stage.ConfigurationID)
		}
		body.WriteString("\n")
	}
	questions, err := chat.messagesByKind(tx, TaskChatMessageQuestion, TaskChatQuestionOpen)
	if err != nil {
		return "", err
	}
	if len(questions) > 0 {
		body.WriteString("Open questions:\n")
		for _, message := range questions {
			fmt.Fprintf(&body, "- %s\n", message.Text)
		}
	}
	cards, err := chat.messagesByKind(tx, TaskChatMessageAction, TaskChatActionProposed)
	if err != nil {
		return "", err
	}
	if len(cards) > 0 {
		body.WriteString("Pending cards:\n")
		for _, message := range cards {
			fmt.Fprintf(&body, "- %s\n", message.Text)
		}
	}
	decisions, err := chat.messagesByKind(tx, TaskChatMessageDecision, "pinned")
	if err != nil {
		return "", err
	}
	if len(decisions) > 0 {
		body.WriteString("Pinned decisions:\n")
		for _, message := range decisions {
			fmt.Fprintf(&body, "- %s\n", message.Text)
		}
	}
	return body.String(), nil
}

func writeTaskChatAttachments(body *strings.Builder, tx *gorm.DB, chat *TaskChat) error {
	var attachments []TaskChatAttachment
	err := tx.Where("message_id IN (SELECT id FROM task_chat_messages WHERE chat_id = ?)", chat.ID).
		Order("created_at ASC").Find(&attachments).Error
	if err != nil {
		return err
	}
	body.WriteString("Attachments:")
	if len(attachments) == 0 {
		body.WriteString(" none\n")
		return nil
	}
	body.WriteString("\n")
	for _, attachment := range attachments {
		fmt.Fprintf(body, "- %s (%s)\n", attachment.Filename, attachment.ContentType)
	}
	return nil
}

func writeTaskChatArtifacts(body *strings.Builder, tx *gorm.DB, order *FactoryWorkOrder) error {
	artifacts, err := order.ListArtifacts(tx)
	if err != nil {
		return err
	}
	body.WriteString("Artifacts:")
	if len(artifacts) == 0 {
		body.WriteString(" none\n")
		return nil
	}
	body.WriteString("\n")
	for _, artifact := range artifacts {
		key := ""
		if artifact.Key != nil {
			key = *artifact.Key
		}
		version, err := artifact.LatestVersion(tx)
		if err != nil {
			return err
		}
		fmt.Fprintf(body, "- %s version %d\n", key, version)
	}
	return nil
}

func writeTaskChatChecks(body *strings.Builder, tx *gorm.DB, order *FactoryWorkOrder) error {
	checks, err := order.ListChecks(tx)
	if err != nil {
		return err
	}
	body.WriteString("Checks:")
	if len(checks) == 0 {
		body.WriteString(" none\n")
		return nil
	}
	body.WriteString("\n")
	for _, check := range checks {
		fmt.Fprintf(body, "- %s %g/%g %s\n", check.Key, check.Score, check.MaxScore, strings.TrimSpace(check.Summary))
	}
	return nil
}

func writeTaskChatPullRequests(body *strings.Builder, tx *gorm.DB, order *FactoryWorkOrder) error {
	requests, err := ListFactoryPullRequests(tx, order.FactoryID, FactoryPullRequestFilter{WorkOrderID: &order.ID})
	if err != nil {
		return err
	}
	body.WriteString("Pull requests:")
	if order.DefaultBranch != nil && strings.TrimSpace(*order.DefaultBranch) != "" {
		fmt.Fprintf(body, " default branch %s", strings.TrimSpace(*order.DefaultBranch))
	}
	body.WriteString("\n")
	if len(requests) == 0 {
		body.WriteString("none\n")
		return nil
	}
	for _, request := range requests {
		fmt.Fprintf(body, "- #%d %s %s\n", request.Number, request.State, request.URL)
	}
	return nil
}

func writeTaskChatRuns(body *strings.Builder, tx *gorm.DB, order *FactoryWorkOrder) error {
	runs, err := order.ListRuns(tx)
	if err != nil {
		return err
	}
	var active []CanvasRun
	var finished []CanvasRun
	for _, run := range runs {
		switch run.State {
		case CanvasRunStateStarted, CanvasRunStatePending, CanvasRunStateCancelling:
			active = append(active, run)
		case CanvasRunStateFinished:
			finished = append(finished, run)
		}
	}
	if len(finished) > 5 {
		finished = finished[len(finished)-5:]
	}
	body.WriteString("Runs:")
	if len(active) == 0 && len(finished) == 0 {
		body.WriteString(" none\n")
		return nil
	}
	body.WriteString("\n")
	for _, run := range active {
		fmt.Fprintf(body, "- %s %s %s\n", run.ID, run.State, run.Result)
	}
	for _, run := range finished {
		fmt.Fprintf(body, "- %s %s %s\n", run.ID, run.State, run.Result)
	}
	return nil
}

func (c *TaskChat) messagesByKind(tx *gorm.DB, kind, state string) ([]TaskChatMessage, error) {
	var messages []TaskChatMessage
	query := tx.Where("chat_id = ? AND kind = ?", c.ID, kind)
	if state != "" {
		query = query.Where("data->>'state' = ?", state)
	}
	err := query.Order("sequence ASC").Find(&messages).Error
	return messages, err
}

// FactoryAssistantConfig is the optional assistant block of a workspace manifest.
type FactoryAssistantConfig struct {
	Agent        string `json:"agent,omitempty"`
	Model        string `json:"model,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Confirm      string `json:"confirm,omitempty"`
}

// AssistantConfig reads the stored assistant block. An empty block uses the
// workspace default agent and the inferred confirmation mode.
func (f *Factory) AssistantConfig() FactoryAssistantConfig {
	var config FactoryAssistantConfig
	if f == nil || len(f.Assistant) == 0 {
		return config
	}
	_ = json.Unmarshal(f.Assistant, &config)
	return config
}

// AssistantConfirmMode returns a valid confirmation mode. Invalid stored
// values fall back to inferred.
func (f *Factory) AssistantConfirmMode() string {
	mode := f.AssistantConfig().Confirm
	if !ValidTaskChatConfirm(mode) {
		return TaskChatConfirmInferred
	}
	return mode
}
