package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/blob"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const taskChatInstructionPrecedence = "Later explicit user instructions and user-approved revisions override earlier wording on the same point."

const legacyPlanningPromptPrefix = "Review and score this task"

// FinitePlanningInstructions is the planning run text without the task line.
// The saved prompt already includes the task. New templates insert that line.
func FinitePlanningInstructions() string {
	return "Read this task. Write a plan. Do not implement the task. Do not wait for a reply.\n\n" +
		"Call get_task. Write the plan with add_artifact. The artifact key is spec: followed by the task id. The file name is plan.md. Put the plan markdown in the body.\n" +
		"Publish three checks with add_checks. The keys are clarity, complexity, and verifiability. Each score is 1, 2, or 3. Each check has a one-sentence summary.\n" +
		"When the task has no owner, call assign_task_owner with only_if_unassigned set.\n" +
		"Ask at most two questions in one ask_user call. One option can start an automation. Call list_automations and set that option action type to start_automation. Set automation to an id from that list. Do not invent an automation id.\n" +
		"Then stop."
}

// TaskChatArtifactBodyLimit is the maximum artifact body in one turn.
const TaskChatArtifactBodyLimit = 2000

const taskChatRevisionLimit = 64 * 1024

type taskChatRevision struct {
	PullRequest string `json:"pull_request,omitempty"`
	Branch      string `json:"branch,omitempty"`
}

// FactoryAssistantConfig is the optional assistant block of a workspace manifest.
type FactoryAssistantConfig struct {
	Agent        string `json:"agent,omitempty"`
	Model        string `json:"model,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Confirm      string `json:"confirm,omitempty"`
}

// NormalizeTaskChatRevision accepts a pull request on this task and a branch.
// It returns the stored JSON and the text the run receives.
func NormalizeTaskChatRevision(tx *gorm.DB, order *FactoryWorkOrder, raw datatypes.JSON) (datatypes.JSON, string, error) {
	revision, err := parseTaskChatRevision(raw)
	if err != nil || (revision.PullRequest == "" && revision.Branch == "") {
		return nil, "", err
	}
	if revision.PullRequest != "" {
		if order == nil {
			return nil, "", ErrTaskChatRevision
		}
		requests, err := ListFactoryPullRequests(tx, order.FactoryID, FactoryPullRequestFilter{WorkOrderID: &order.ID})
		if err != nil {
			return nil, "", err
		}
		found := false
		for _, request := range requests {
			if request.URL == revision.PullRequest {
				found = true
				break
			}
		}
		if !found {
			return nil, "", ErrTaskChatRevision
		}
	}
	encoded, err := json.Marshal(revision)
	if err != nil {
		return nil, "", err
	}
	text, err := taskChatRevisionText(encoded)
	return encoded, text, err
}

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
	if request != nil {
		revisionText, revisionErr := taskChatRevisionText(request.Revision)
		if revisionErr != nil {
			return "", revisionErr
		}
		instructions := strings.TrimSpace(request.Instructions)
		if instructions != "" || revisionText != "" {
			var body strings.Builder
			body.WriteString("Instructions for this run\n")
			body.WriteString(taskChatInstructionPrecedence)
			if instructions != "" {
				body.WriteString("\n\n")
				body.WriteString(instructions)
			}
			if revisionText != "" {
				body.WriteString("\n\nUpdate this existing work:\n")
				body.WriteString(revisionText)
			}
			parts = append(parts, body.String())
		}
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
	legacy, err := legacyPlanningDispatchInstructions(tx, runID)
	if err != nil {
		return "", err
	}
	if legacy != "" {
		parts = append(parts, legacy)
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
	if chat.WaitMessageID != nil {
		var current TaskChatMessage
		if err := tx.First(&current, "id = ?", *chat.WaitMessageID).Error; err == nil && current.Kind == TaskChatMessageNotice {
			body.WriteString("This turn was caused by a notice. Do not start, stop, or move.\n")
		}
	}
	return body.String(), nil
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

func parseTaskChatRevision(raw datatypes.JSON) (taskChatRevision, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return taskChatRevision{}, nil
	}
	if len(raw) > taskChatRevisionLimit {
		return taskChatRevision{}, ErrTaskChatRevision
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var revision taskChatRevision
	if err := decoder.Decode(&revision); err != nil {
		return taskChatRevision{}, ErrTaskChatRevision
	}
	revision.PullRequest = strings.TrimSpace(revision.PullRequest)
	revision.Branch = strings.TrimSpace(revision.Branch)
	return revision, nil
}

func taskChatRevisionText(raw datatypes.JSON) (string, error) {
	revision, err := parseTaskChatRevision(raw)
	if err != nil || (revision.PullRequest == "" && revision.Branch == "") {
		return "", err
	}
	var lines []string
	if revision.PullRequest != "" {
		lines = append(lines, "Pull request: "+revision.PullRequest)
	}
	if revision.Branch != "" {
		lines = append(lines, "Branch: "+revision.Branch)
	}
	return strings.Join(lines, "\n"), nil
}

func legacyPlanningDispatchInstructions(tx *gorm.DB, runID uuid.UUID) (string, error) {
	run, err := FindUnscopedCanvasRun(tx, runID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	canvas, err := FindCanvasWithoutOrgScopeInTransaction(tx, run.WorkflowID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	// Ordinary canvases are not the Backlog automation. A canvas that already
	// belongs to another column is not either. A nil column can still be the
	// managed Backlog canvas, so that case loads the version.
	if canvas.FactoryID == nil || (canvas.ColumnKey != nil && *canvas.ColumnKey != CanvasColumnKeyBacklog) {
		return "", nil
	}
	version, err := FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	onBacklogColumn := canvas.ColumnKey != nil && *canvas.ColumnKey == CanvasColumnKeyBacklog
	if !onBacklogColumn && FactoryAppTemplateID(version.Nodes) != FactoryAppTemplateBacklogID {
		return "", nil
	}
	for _, node := range version.Nodes {
		if refineTaskPromptIsLegacy(node.Configuration) {
			return FinitePlanningInstructions(), nil
		}
	}
	return "", nil
}

func refineTaskPromptIsLegacy(config map[string]any) bool {
	if config == nil {
		return false
	}
	encoded, err := json.Marshal(config["steps"])
	if err != nil {
		return false
	}
	var steps []struct {
		Name   string `json:"name"`
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(encoded, &steps); err != nil {
		return false
	}
	for _, step := range steps {
		if step.Name == "Refine Task" && strings.HasPrefix(strings.TrimSpace(step.Prompt), legacyPlanningPromptPrefix) {
			return true
		}
	}
	return false
}

func buildTaskChatSnapshot(tx *gorm.DB, order *FactoryWorkOrder, chat *TaskChat) (string, error) {
	line, dispatch, err := order.placementLine(tx)
	if err != nil {
		return "", err
	}
	var body strings.Builder
	fmt.Fprintf(&body, "Task: %s\n", order.Title)
	fmt.Fprintf(&body, "State: %s\n", order.State)
	var stages []FactoryLineStage
	if line != nil {
		var stageErr error
		_, stages, stageErr = placementPlan(tx, line, dispatch)
		if stageErr != nil {
			return "", stageErr
		}
	}
	fmt.Fprintf(&body, "Stage: %s\n", placementCurrentStage(order, dispatch, stages))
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
		writeSmallTextAttachment(body, tx, attachment)
	}
	return nil
}

func writeSmallTextAttachment(body *strings.Builder, tx *gorm.DB, attachment TaskChatAttachment) {
	if !strings.HasPrefix(attachment.ContentType, "text/") {
		return
	}
	file, err := FindFile(tx, attachment.FileID)
	if err != nil || file.SizeBytes <= 0 || file.SizeBytes > 8000 || file.State != FileStateReady {
		return
	}
	provider := blob.Current()
	if provider == nil {
		return
	}
	reader, err := provider.Get(context.Background(), file.StorageKey)
	if err != nil {
		return
	}
	defer reader.Close()
	content, err := io.ReadAll(io.LimitReader(reader, 8001))
	if err != nil || len(content) > 8000 {
		return
	}
	fmt.Fprintf(body, "  content:\n%s\n", strings.TrimSpace(string(content)))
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
		text, truncated, runID, err := taskChatArtifactBody(tx, &artifact, version)
		if err != nil {
			return err
		}
		fmt.Fprintf(body, "- %s version %d", key, version)
		if runID != "" {
			fmt.Fprintf(body, " run %s", runID)
		}
		body.WriteString("\n")
		if text != "" {
			body.WriteString(text)
			body.WriteString("\n")
		}
		if truncated {
			body.WriteString("truncated\n")
		}
	}
	return nil
}

func taskChatArtifactBody(tx *gorm.DB, artifact *FactoryWorkOrderArtifact, version int64) (string, bool, string, error) {
	data := artifact.Data
	var runID string
	if version > 0 {
		var stored FactoryWorkOrderArtifactVersion
		err := tx.Where("artifact_id = ? AND version = ?", artifact.ID, version).First(&stored).Error
		if err != nil {
			return "", false, "", err
		}
		data = stored.Data
		if stored.RunID != nil {
			runID = stored.RunID.String()
		}
	}
	text, truncated := taskChatBoundedText(artifactDataBody(data))
	return text, truncated, runID, nil
}

func artifactDataBody(data datatypes.JSON) string {
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		return strings.TrimSpace(string(data))
	}
	for _, key := range []string{"body", "markdown", "text", "content", "name"} {
		value, ok := payload[key].(string)
		if ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func taskChatBoundedText(text string) (string, bool) {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= TaskChatArtifactBodyLimit {
		return text, false
	}
	return string(runes[:TaskChatArtifactBodyLimit]), true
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
	branch := ""
	if order.DefaultBranch != nil {
		branch = strings.TrimSpace(*order.DefaultBranch)
	}
	for _, request := range requests {
		fmt.Fprintf(body, "- #%d %s %s", request.Number, request.State, request.URL)
		if branch != "" {
			fmt.Fprintf(body, " branch %s", branch)
		}
		if request.CurrentRevisionID != nil {
			var revision FactoryPullRequestRevision
			if err := tx.Select("sha").First(&revision, "id = ?", *request.CurrentRevisionID).Error; err != nil {
				return err
			}
			if strings.TrimSpace(revision.SHA) != "" {
				fmt.Fprintf(body, " head %s", strings.TrimSpace(revision.SHA))
			}
		}
		body.WriteString("\n")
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
	body.WriteString("Runs:\nOpen runs:")
	if len(active) == 0 {
		body.WriteString(" none\n")
	} else {
		body.WriteString("\n")
		for _, run := range active {
			fmt.Fprintf(body, "- %s %s %s\n", run.ID, run.State, run.Result)
		}
	}
	if len(finished) > 0 {
		body.WriteString("Recent runs:\n")
		for _, run := range finished {
			fmt.Fprintf(body, "- %s %s %s\n", run.ID, run.State, run.Result)
		}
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
