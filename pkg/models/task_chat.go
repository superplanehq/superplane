package models

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	TaskChatStateIdle    = "idle"
	TaskChatStateRunning = "running"

	TaskChatWaitIdle     = ""
	TaskChatWaitPending  = "pending"
	TaskChatWaitResolved = "resolved"

	TaskChatWaitKindMessage  = "message"
	TaskChatWaitKindEnded    = "ended"
	TaskChatWaitKindQuestion = "question"

	TaskChatMessageUser      = "user"
	TaskChatMessageAssistant = "assistant"
	TaskChatMessageRunEvent  = "run_event"
	TaskChatMessageQuestion  = "question"
	TaskChatMessageAnswer    = "answer"
	TaskChatMessageAction    = "action"
	// TaskChatMessageDecision is a removed pinned decision. Old rows are hidden.
	TaskChatMessageDecision = "decision"
	TaskChatMessageNotice   = "notice"

	TaskChatQuestionOpen     = "open"
	TaskChatQuestionAnswered = "answered"
	TaskChatQuestionExpired  = "expired"

	TaskChatActionProposed  = "proposed"
	TaskChatActionQueued    = "queued"
	TaskChatActionConfirmed = "confirmed"
	TaskChatActionRejected  = "rejected"
	TaskChatActionRunning   = "running"

	// TaskChatAssistantFailureCap is the number of failed assistant runs for
	// one origin before the sweep stops waking that origin.
	TaskChatAssistantFailureCap = 2
	TaskChatActionDone          = "done"
	TaskChatActionFailed        = "failed"
	TaskChatActionCancelled     = "cancelled"
	TaskChatActionExpired       = "expired"

	TaskChatHeartbeatStale     = 5 * time.Minute
	TaskChatPostsPerRunLimit   = 20
	TaskChatInstructionLimit   = 16_000
	TaskChatMessageLimit       = 16_000
	TaskChatAttachmentLimit    = 10
	TaskChatDefaultWindowRunes = 24_000
)

var (
	ErrTaskChatNotFound          = errors.New("task chat not found")
	ErrTaskChatReadOnly          = errors.New("this task chat is read only")
	ErrTaskChatActionsDisabled   = errors.New("actions are disabled for this task")
	ErrTaskChatRequestConflict   = errors.New("request id was already used with a different payload")
	ErrTaskChatRequestBusy       = errors.New("use a new request id because this id is still queued or running")
	ErrTaskChatAutomationActive  = errors.New("this automation is already running on the task")
	ErrTaskChatQuestionClosed    = errors.New("this question is not open")
	ErrTaskChatActionClosed      = errors.New("this action is not waiting for confirmation")
	ErrTaskChatActionExpired     = errors.New("this action expired because the task changed")
	ErrTaskChatChoiceRequired    = errors.New("choose queue, stop and start, or cancel")
	ErrTaskChatPostLimit         = errors.New("this run posted too many chat messages")
	ErrArtifactVersionConflict   = errors.New("artifact version conflict")
	ErrArtifactBaseVersionNeeded = errors.New("base_version is required to update an existing artifact")
	ErrTaskChatWaitIdle          = errors.New("task chat wait is idle")
	ErrTaskChatOrigin            = errors.New("the origin message is not from this turn")
	ErrTaskChatRevision          = errors.New("the revision is not a pull request or branch on this task")
)

type TaskChat struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	WorkOrderID    uuid.UUID
	State          string
	CanvasID       *uuid.UUID
	CanvasRunID    *uuid.UUID
	WaitState      string
	WaitKind       string
	WaitMessageID  *uuid.UUID
	HeartbeatAt    *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (TaskChat) TableName() string { return "task_chats" }

type TaskChatMessage struct {
	ID              uuid.UUID
	ChatID          uuid.UUID
	Sequence        int64
	Kind            string
	AuthorUserID    *uuid.UUID
	AuthorRunID     *uuid.UUID
	Text            string
	Data            datatypes.JSON
	Delivered       bool
	SourceMessageID *uuid.UUID
	CreatedAt       time.Time
}

func (TaskChatMessage) TableName() string { return "task_chat_messages" }

// ReleaseStaleRunningTaskChats returns a chat to idle when its assistant run
// is finished or gone. A run that is still active stays, even when the
// heartbeat is old, so a long turn is not interrupted.
func ReleaseStaleRunningTaskChats(tx *gorm.DB, now time.Time, limit int) error {
	if limit <= 0 {
		limit = 50
	}
	return tx.Exec(
		`UPDATE task_chats AS chat
		 SET state = ?, canvas_run_id = NULL, updated_at = ?
		 FROM (
		   SELECT task_chats.id, task_chats.canvas_run_id
		   FROM task_chats
		   LEFT JOIN workflow_runs ON workflow_runs.id = task_chats.canvas_run_id
		   WHERE task_chats.state = ?
		     AND (
		       task_chats.canvas_run_id IS NULL
		       OR workflow_runs.id IS NULL
		       OR workflow_runs.state = ?
		     )
		   LIMIT ?
		 ) AS stale
		 WHERE chat.id = stale.id
		   AND chat.canvas_run_id IS NOT DISTINCT FROM stale.canvas_run_id`,
		TaskChatStateIdle, now, TaskChatStateRunning, CanvasRunStateFinished, limit,
	).Error
}

// TouchTaskChatHeartbeat records that the assistant run is still calling.
func TouchTaskChatHeartbeat(tx *gorm.DB, chatID uuid.UUID) error {
	if chatID == uuid.Nil {
		return nil
	}
	return tx.Model(&TaskChat{}).Where("id = ? AND state = ?", chatID, TaskChatStateRunning).Update("heartbeat_at", time.Now()).Error
}

// Match the guarded UUID expression in the partial action-run index.
const taskChatActionRunID = `CASE
	WHEN message.data->>'run_id' ~ '^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$'
	THEN (message.data->>'run_id')::uuid
END`

// FinishTaskChatCardsForFinishedRuns updates running action cards whose
// runs have already finished. The finalizer also does this per run. The
// sweep covers a finalizer that stopped before the card update.
func FinishTaskChatCardsForFinishedRuns(tx *gorm.DB) error {
	if tx == nil {
		return nil
	}
	return tx.Exec(
		`UPDATE task_chat_messages AS message
		 SET data = jsonb_set(message.data, '{state}', to_jsonb(
		   CASE workflow_runs.result
		     WHEN 'failed' THEN 'failed'
		     WHEN 'cancelled' THEN 'cancelled'
		     ELSE 'done'
		   END::text))
		 FROM workflow_runs
		 WHERE message.kind = 'action'
		   AND message.data->>'state' = 'running'
		   AND (` + taskChatActionRunID + `) = workflow_runs.id
		   AND workflow_runs.state = 'finished'`,
	).Error
}

// FinishedRunsWithQueuedTaskChatCards lists writer runs that finished while
// a start card is still queued. The finalizer retries those cards.
func FinishedRunsWithQueuedTaskChatCards(tx *gorm.DB, limit int) ([]uuid.UUID, error) {
	if tx == nil || limit <= 0 {
		return nil, nil
	}
	var ids []string
	err := tx.Raw(
		`SELECT DISTINCT workflow_runs.id
		 FROM task_chat_messages AS message
		 JOIN workflow_runs ON (`+taskChatActionRunID+`) = workflow_runs.id
		 WHERE message.kind = 'action'
		   AND message.data->>'state' = 'queued'
		   AND workflow_runs.state = 'finished'
		 LIMIT ?`,
		limit,
	).Scan(&ids).Error
	if err != nil {
		return nil, err
	}
	runs := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		parsed, err := uuid.Parse(id)
		if err != nil {
			continue
		}
		runs = append(runs, parsed)
	}
	return runs, nil
}

// IdleTaskChatsWithPendingMessages lists chats that still have a user
// message or an answer the assistant has not read.
func IdleTaskChatsWithPendingMessages(tx *gorm.DB, limit int) ([]uuid.UUID, error) {
	if tx == nil || limit <= 0 {
		return nil, nil
	}
	var ids []uuid.UUID
	err := tx.Raw(
		`SELECT chat.id
		 FROM task_chats AS chat
		 WHERE chat.state = ?
		   AND NOT EXISTS (
		     SELECT 1 FROM factory_work_orders AS task
		     WHERE task.id = chat.work_order_id
		       AND task.state = ?
		       AND task.result IN (?, ?)
		   )
		   AND EXISTS (
		     SELECT 1 FROM task_chat_messages AS message
		     WHERE message.chat_id = chat.id
		       AND message.delivered = false
		       AND message.kind IN (?, ?, ?)
		       AND COALESCE(message.data->>'wake_failed', '') <> 'true'
		       AND COALESCE(message.data->>'hold', '') <> 'true'
		   )
		 ORDER BY chat.updated_at ASC
		 LIMIT ?`,
		TaskChatStateIdle,
		FactoryWorkOrderStateClosed,
		FactoryWorkOrderResultArchived,
		FactoryWorkOrderResultRejected,
		TaskChatMessageUser,
		TaskChatMessageAnswer,
		TaskChatMessageNotice,
		limit,
	).Scan(&ids).Error
	return ids, err
}

// RecordAssistantRunFailure counts a failed assistant run for this origin.
// The second failure also records wake_failed so a later sweep does not retry it.
func RecordAssistantRunFailure(tx *gorm.DB, messageID uuid.UUID) (int, error) {
	if tx == nil || messageID == uuid.Nil {
		return 0, nil
	}
	var message TaskChatMessage
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&message, "id = ?", messageID).Error; err != nil {
		return 0, err
	}
	payload := map[string]any{}
	if len(message.Data) > 0 {
		_ = json.Unmarshal(message.Data, &payload)
	}
	count := 0
	switch value := payload["assistant_failures"].(type) {
	case float64:
		count = int(value)
	}
	count++
	payload["assistant_failures"] = count
	if count >= TaskChatAssistantFailureCap {
		payload["wake_failed"] = true
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	return count, tx.Model(&message).Update("data", datatypes.JSON(encoded)).Error
}

// ReleaseHeldTaskChatAnswers lets the answers of a closed question card be
// delivered together.
func ReleaseHeldTaskChatAnswers(tx *gorm.DB, chatID, questionID uuid.UUID) error {
	if tx == nil || chatID == uuid.Nil || questionID == uuid.Nil {
		return nil
	}
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = COALESCE(data, '{}'::jsonb) - 'hold'
		 WHERE chat_id = ? AND source_message_id = ? AND kind = ?`,
		chatID, questionID, TaskChatMessageAnswer,
	).Error
}

// HoldTaskChatAnswers keeps the answers to one question out of the assistant's
// turns until ReleaseHeldTaskChatAnswers.
func HoldTaskChatAnswers(tx *gorm.DB, chatID, questionID uuid.UUID) error {
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = COALESCE(data, '{}'::jsonb) || '{"hold":true}'::jsonb
		 WHERE chat_id = ? AND source_message_id = ? AND kind = ?`,
		chatID, questionID, TaskChatMessageAnswer,
	).Error
}

// ListQuestionsWithHeldAnswers returns the answered questions that wait for a
// run to finish. A partly answered question is still open and is not listed.
func (c *TaskChat) ListQuestionsWithHeldAnswers(tx *gorm.DB) ([]TaskChatMessage, error) {
	var questions []TaskChatMessage
	err := tx.Where("chat_id = ? AND kind = ? AND data->>'state' = ?", c.ID, TaskChatMessageQuestion, TaskChatQuestionAnswered).
		Where(`EXISTS (
			SELECT 1 FROM task_chat_messages AS answer
			WHERE answer.chat_id = task_chat_messages.chat_id AND answer.source_message_id = task_chat_messages.id
			  AND answer.kind = ? AND answer.delivered = false AND answer.data->>'hold' = 'true'
		)`, TaskChatMessageAnswer).
		Order("sequence").Find(&questions).Error
	return questions, err
}

// unreadUserMessages selects the messages that no run has read.
func (c *TaskChat) unreadUserMessages(tx *gorm.DB) *gorm.DB {
	return tx.Model(&TaskChatMessage{}).Where("chat_id = ? AND kind = ? AND delivered = false", c.ID, TaskChatMessageUser)
}

func (c *TaskChat) ListUnreadUserMessages(tx *gorm.DB) ([]TaskChatMessage, error) {
	var messages []TaskChatMessage
	err := c.unreadUserMessages(tx).Order("sequence").Find(&messages).Error
	return messages, err
}

// HoldUserMessages keeps the unread messages out of the assistant's turns
// while a Planning run is open.
func (c *TaskChat) HoldUserMessages(tx *gorm.DB) error {
	return c.unreadUserMessages(tx).Update("data", gorm.Expr(`COALESCE(data, '{}'::jsonb) || '{"hold":true}'::jsonb`)).Error
}

func (c *TaskChat) ReleaseHeldUserMessages(tx *gorm.DB) error {
	return c.unreadUserMessages(tx).Where("data->>'hold' = 'true'").Update("data", gorm.Expr(`data - 'hold'`)).Error
}

func (c *TaskChat) HasHeldUserMessages(tx *gorm.DB) (bool, error) {
	var count int64
	err := c.unreadUserMessages(tx).Where("data->>'hold' = 'true'").Count(&count).Error
	return count > 0, err
}

// MarkUserMessagesRead records that a run received the messages up to through.
func (c *TaskChat) MarkUserMessagesRead(tx *gorm.DB, through int64) error {
	return c.unreadUserMessages(tx).Where("sequence <= ?", through).Update("delivered", true).Error
}

// MarkTaskChatWakeFailedThrough records a failed wake for rows up to the
// origin. A user message sent after that origin is tried again. Notices
// stay marked so a failure notice does not start another run.
func MarkTaskChatWakeFailedThrough(tx *gorm.DB, chatID uuid.UUID, through int64) error {
	if tx == nil || chatID == uuid.Nil {
		return nil
	}
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = COALESCE(data, '{}'::jsonb) || '{"wake_failed":true}'::jsonb
		 WHERE chat_id = ?
		   AND delivered = false
		   AND kind IN (?, ?, ?)
		   AND (sequence <= ? OR kind = ?)`,
		chatID,
		TaskChatMessageUser,
		TaskChatMessageAnswer,
		TaskChatMessageNotice,
		through,
		TaskChatMessageNotice,
	).Error
}

// RecordTaskChatWakeAttempt counts a failed idle wake. The second failure
// marks the pending rows so the sweep does not retry them. A later message
// is tried again.
func RecordTaskChatWakeAttempt(tx *gorm.DB, chatID uuid.UUID) (bool, error) {
	if tx == nil || chatID == uuid.Nil {
		return false, nil
	}
	var messages []TaskChatMessage
	err := tx.Where(
		"chat_id = ? AND delivered = false AND kind IN ? AND COALESCE(data->>'wake_failed', '') <> 'true' AND COALESCE(data->>'hold', '') <> 'true'",
		chatID,
		[]string{TaskChatMessageUser, TaskChatMessageAnswer, TaskChatMessageNotice},
	).Find(&messages).Error
	if err != nil {
		return false, err
	}
	gaveUp := false
	for i := range messages {
		payload := map[string]any{}
		if len(messages[i].Data) > 0 {
			_ = json.Unmarshal(messages[i].Data, &payload)
		}
		count := 0
		switch value := payload["wake_attempts"].(type) {
		case float64:
			count = int(value)
		}
		count++
		payload["wake_attempts"] = count
		if count >= TaskChatAssistantFailureCap {
			payload["wake_failed"] = true
			gaveUp = true
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return false, err
		}
		if err := tx.Model(&messages[i]).Update("data", datatypes.JSON(encoded)).Error; err != nil {
			return false, err
		}
	}
	return gaveUp, nil
}

// MarkTaskChatWakeFailed records that the assistant could not start for the
// pending messages. A later message is tried again.
func MarkTaskChatWakeFailed(tx *gorm.DB, chatID uuid.UUID) error {
	if tx == nil || chatID == uuid.Nil {
		return nil
	}
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = COALESCE(data, '{}'::jsonb) || '{"wake_failed":true}'::jsonb
		 WHERE chat_id = ?
		   AND delivered = false
		   AND kind IN (?, ?, ?)`,
		chatID,
		TaskChatMessageUser,
		TaskChatMessageAnswer,
		TaskChatMessageNotice,
	).Error
}

// FinishRunningTaskChatAction sets the action card for a finished run.
func FinishRunningTaskChatAction(tx *gorm.DB, runID uuid.UUID, state string) error {
	if tx == nil || runID == uuid.Nil {
		return nil
	}
	next := "done"
	if state == "failed" || state == "cancelled" {
		next = state
	}
	if err := tx.Exec(
		`UPDATE task_chat_messages
		 SET data = jsonb_set(data, '{state}', to_jsonb(?::text))
		 WHERE kind = ? AND data->>'run_id' = ? AND data->>'state' = ?`,
		next,
		TaskChatMessageAction,
		runID.String(),
		TaskChatActionRunning,
	).Error; err != nil {
		return err
	}
	if next != TaskChatActionFailed && next != TaskChatActionCancelled {
		return nil
	}
	return tx.Model(&TaskChatRunRequest{}).Where("run_id = ?", runID).Update("status", next).Error
}

// StopRunningTaskChatAction records that the run for a running action card stopped.
func StopRunningTaskChatAction(tx *gorm.DB, runID uuid.UUID) error {
	if tx == nil || runID == uuid.Nil {
		return nil
	}
	if err := tx.Exec(
		`UPDATE task_chat_messages
		 SET data = jsonb_set(data, '{state}', '"cancelled"'::jsonb)
		 WHERE kind = ? AND data->>'run_id' = ? AND data->>'state' = ?`,
		TaskChatMessageAction,
		runID.String(),
		TaskChatActionRunning,
	).Error; err != nil {
		return err
	}
	return tx.Model(&TaskChatRunRequest{}).Where("run_id = ?", runID).Update("status", TaskChatActionCancelled).Error
}

type TaskChatAttachment struct {
	ID          uuid.UUID
	MessageID   uuid.UUID
	FileID      uuid.UUID
	Filename    string
	ContentType string
	CreatedAt   time.Time
}

func (TaskChatAttachment) TableName() string { return "task_chat_attachments" }

type TaskChatRunRequest struct {
	ID              uuid.UUID
	ChatID          uuid.UUID
	RequestID       string
	PayloadHash     string
	AutomationID    string
	CanvasID        *uuid.UUID
	RunID           *uuid.UUID
	Instructions    string
	Revision        datatypes.JSON
	ActingUserID    *uuid.UUID
	OriginMessageID *uuid.UUID
	ActionMessageID *uuid.UUID
	Status          string
	Result          datatypes.JSON
	CreatedAt       time.Time
	InitialResult   datatypes.JSON
}

func (TaskChatRunRequest) TableName() string { return "task_chat_run_requests" }

// EnsureTaskChat returns the chat for a task and creates it when missing.
// Opening a task does not start a run.
func EnsureTaskChat(tx *gorm.DB, order *FactoryWorkOrder) (*TaskChat, error) {
	if order == nil {
		return nil, ErrTaskChatNotFound
	}
	chat, err := FindTaskChatByWorkOrder(tx, order.ID)
	if err == nil {
		return chat, nil
	}
	if !errors.Is(err, ErrTaskChatNotFound) {
		return nil, err
	}
	now := time.Now()
	chat = &TaskChat{
		ID:             uuid.New(),
		OrganizationID: order.OrganizationID,
		FactoryID:      order.FactoryID,
		WorkOrderID:    order.ID,
		State:          TaskChatStateIdle,
		WaitState:      TaskChatWaitIdle,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	// A failed insert aborts the Postgres transaction, so a later select in
	// the same transaction cannot recover the first row.
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "work_order_id"}},
		DoNothing: true,
	}).Create(chat).Error; err != nil {
		return nil, err
	}
	return FindTaskChatByWorkOrder(tx, order.ID)
}

func FindTaskChatByWorkOrder(tx *gorm.DB, workOrderID uuid.UUID) (*TaskChat, error) {
	var chat TaskChat
	err := tx.Where("work_order_id = ?", workOrderID).First(&chat).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTaskChatNotFound
	}
	if err != nil {
		return nil, err
	}
	return &chat, nil
}

// WorkOrderIDsWithOpenTaskChatQuestions reports tasks whose chat has an
// open question. The board uses this instead of a planning session survey.
func WorkOrderIDsWithOpenTaskChatQuestions(tx *gorm.DB, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	open := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return open, nil
	}
	var rows []struct {
		WorkOrderID uuid.UUID
	}
	err := tx.Table("task_chats").
		Select("DISTINCT task_chats.work_order_id").
		Joins("JOIN task_chat_messages ON task_chat_messages.chat_id = task_chats.id").
		Where("task_chats.work_order_id IN ?", ids).
		Where("task_chat_messages.kind = ? AND task_chat_messages.data->>'state' = ?", TaskChatMessageQuestion, TaskChatQuestionOpen).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		open[row.WorkOrderID] = true
	}
	return open, nil
}

// WorkOrderIDsWithWorkingTaskChat returns the tasks whose chat assistant
// works on its turn. A pending wait means the turn ended and the assistant
// waits for the user, so it does not count. A finished run does not count
// either: the finalizer clears the chat's run reference after it finishes the
// run. It reads all tasks in one query.
func WorkOrderIDsWithWorkingTaskChat(tx *gorm.DB, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	working := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return working, nil
	}
	var orderIDs []uuid.UUID
	err := tx.Table("task_chats").
		Joins("JOIN workflow_runs ON workflow_runs.id = task_chats.canvas_run_id").
		Where("task_chats.work_order_id IN ? AND task_chats.state = ? AND task_chats.wait_state <> ?", ids, TaskChatStateRunning, TaskChatWaitPending).
		Where("workflow_runs.state IN ?", []string{CanvasRunStatePending, CanvasRunStateStarted}).
		Pluck("task_chats.work_order_id", &orderIDs).Error
	if err != nil {
		return nil, err
	}
	for _, id := range orderIDs {
		working[id] = true
	}
	return working, nil
}

func FindTaskChat(tx *gorm.DB, id uuid.UUID) (*TaskChat, error) {
	var chat TaskChat
	err := tx.Where("id = ?", id).First(&chat).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTaskChatNotFound
	}
	if err != nil {
		return nil, err
	}
	return &chat, nil
}

// TaskChatFeatureEnabled reports whether the organization has the task chat
// feature. A lookup failure counts as off.
func TaskChatFeatureEnabled(tx *gorm.DB, organizationID uuid.UUID) bool {
	organization, err := FindOrganizationByIDInTransaction(tx, organizationID.String())
	return err == nil && organization.HasExperimentalFeature(features.FeatureTaskChat)
}

// TaskChatDiscussionAllowed reports whether users and the assistant can
// write to the chat. Without the task chat feature, only a Backlog task has
// a chat.
func (o *FactoryWorkOrder) TaskChatDiscussionAllowed(tx *gorm.DB) error {
	if o == nil || o.IsArchived() {
		return ErrTaskChatReadOnly
	}
	if o.State != FactoryWorkOrderStateDraft && !TaskChatFeatureEnabled(tx, o.OrganizationID) {
		return ErrTaskChatReadOnly
	}
	return nil
}

// TaskChatActionsAllowed reports whether the chat can start, stop, or move
// work. Only the task chat feature turns actions on.
func (o *FactoryWorkOrder) TaskChatActionsAllowed(tx *gorm.DB) error {
	if err := o.TaskChatDiscussionAllowed(tx); err != nil {
		return err
	}
	if o.State == FactoryWorkOrderStateClosed || !TaskChatFeatureEnabled(tx, o.OrganizationID) {
		return ErrTaskChatActionsDisabled
	}
	return nil
}

func (c *TaskChat) lock(tx *gorm.DB) error {
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", c.ID).First(c).Error
}

// LockForUpdate holds the chat row until the caller's transaction ends.
func (c *TaskChat) LockForUpdate(tx *gorm.DB) error {
	return c.lock(tx)
}

type TaskChatMessageInput struct {
	Kind         string
	Text         string
	Data         datatypes.JSON
	AuthorUserID *uuid.UUID
	AuthorRunID  *uuid.UUID
	Delivered    bool
	SourceID     *uuid.UUID
}

func (c *TaskChat) AppendMessage(tx *gorm.DB, input TaskChatMessageInput) (*TaskChatMessage, error) {
	var message *TaskChatMessage
	err := tx.Transaction(func(inner *gorm.DB) error {
		if err := c.lock(inner); err != nil {
			return err
		}
		var sequence int64
		if err := inner.Model(&TaskChatMessage{}).Where("chat_id = ?", c.ID).Select("COALESCE(MAX(sequence), 0)").Scan(&sequence).Error; err != nil {
			return err
		}
		data := input.Data
		if len(data) == 0 {
			data = datatypes.JSON([]byte("{}"))
		}
		now := time.Now()
		message = &TaskChatMessage{
			ID:              uuid.New(),
			ChatID:          c.ID,
			Sequence:        sequence + 1,
			Kind:            input.Kind,
			AuthorUserID:    input.AuthorUserID,
			AuthorRunID:     input.AuthorRunID,
			Text:            input.Text,
			Data:            data,
			Delivered:       input.Delivered,
			SourceMessageID: input.SourceID,
			CreatedAt:       now,
		}
		if err := inner.Create(message).Error; err != nil {
			return err
		}
		c.UpdatedAt = now
		return inner.Model(c).Update("updated_at", now).Error
	})
	return message, err
}

func (c *TaskChat) ListMessages(tx *gorm.DB, limit int) ([]TaskChatMessage, error) {
	return c.ListMessagesBeforeSequence(tx, 0, limit)
}

// ListMessagesBeforeSequence returns the newest messages before a sequence,
// oldest first. before <= 0 means the newest page.
func (c *TaskChat) ListMessagesBeforeSequence(tx *gorm.DB, before int64, limit int) ([]TaskChatMessage, error) {
	if limit <= 0 {
		limit = 200
	}
	query := tx.Where("chat_id = ?", c.ID)
	if before > 0 {
		query = query.Where("sequence < ?", before)
	}
	var messages []TaskChatMessage
	err := query.Order("sequence DESC").Limit(limit).Find(&messages).Error
	if err != nil {
		return nil, err
	}
	slices.Reverse(messages)
	return messages, nil
}

// ListVisibleMessagesBeforeSequence pages the messages that the chat shows.
// It leaves out decisions and assistant run events before it applies the
// limit, so a page of hidden rows cannot end the history. When
// includeRunEvents is false, it also leaves out all run events.
func (c *TaskChat) ListVisibleMessagesBeforeSequence(tx *gorm.DB, before int64, limit int, includeRunEvents bool) ([]TaskChatMessage, error) {
	query := tx.Where("kind <> ?", TaskChatMessageDecision).
		Where("NOT (kind = ? AND COALESCE(data->>'assistant', '') = 'true')", TaskChatMessageRunEvent)
	if !includeRunEvents {
		query = query.Where("kind <> ?", TaskChatMessageRunEvent)
	}
	return c.ListMessagesBeforeSequence(query, before, limit)
}

func (c *TaskChat) ListMessagesByKind(tx *gorm.DB, kind string) ([]TaskChatMessage, error) {
	var messages []TaskChatMessage
	err := tx.Where("chat_id = ? AND kind = ?", c.ID, kind).Order("sequence ASC").Find(&messages).Error
	return messages, err
}

func (c *TaskChat) ListCardsByID(tx *gorm.DB, ids []uuid.UUID) ([]TaskChatMessage, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var messages []TaskChatMessage
	err := tx.Where("chat_id = ? AND id IN ? AND kind IN ?", c.ID, ids, []string{TaskChatMessageAction, TaskChatMessageQuestion}).Find(&messages).Error
	return messages, err
}

// ActingUserForOrigin is the author of the user message this assistant turn
// received. An older message, or a message the assistant wrote, is refused.
func (c *TaskChat) ActingUserForOrigin(message *TaskChatMessage) (uuid.UUID, error) {
	if message == nil || message.AuthorUserID == nil {
		return uuid.Nil, ErrTaskChatOrigin
	}
	if message.Kind != TaskChatMessageUser && message.Kind != TaskChatMessageAnswer {
		return uuid.Nil, ErrTaskChatOrigin
	}
	if c.WaitState != TaskChatWaitResolved || c.WaitMessageID == nil || *c.WaitMessageID != message.ID {
		return uuid.Nil, ErrTaskChatOrigin
	}
	return *message.AuthorUserID, nil
}

func (c *TaskChat) ListMessagesBefore(tx *gorm.DB, before, after time.Time, query string, limit int) ([]TaskChatMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	db := tx.Where("chat_id = ?", c.ID)
	if !before.IsZero() {
		db = db.Where("created_at < ?", before)
	}
	if !after.IsZero() {
		db = db.Where("created_at > ?", after)
	}
	db = db.Where("NOT (kind = ? AND COALESCE(data->>'assistant', '') = 'true')", TaskChatMessageRunEvent)
	needle := strings.TrimSpace(query)
	if needle != "" {
		db = db.Where("text ILIKE ?", "%"+needle+"%")
	}
	var messages []TaskChatMessage
	err := db.Order("sequence DESC").Limit(limit).Find(&messages).Error
	return messages, err
}

func (c *TaskChat) FindMessage(tx *gorm.DB, id uuid.UUID) (*TaskChatMessage, error) {
	var message TaskChatMessage
	err := tx.Where("chat_id = ? AND id = ?", c.ID, id).First(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTaskChatNotFound
	}
	if err != nil {
		return nil, err
	}
	return &message, nil
}

func (c *TaskChat) AttachmentsForMessages(tx *gorm.DB, messageIDs []uuid.UUID) ([]TaskChatAttachment, error) {
	if len(messageIDs) == 0 {
		return nil, nil
	}
	var attachments []TaskChatAttachment
	err := tx.Where("message_id IN ?", messageIDs).Order("created_at ASC").Find(&attachments).Error
	return attachments, err
}

// TurnAttachmentIDs returns ready task files up to the current turn. A new
// runner needs earlier files too; a runner in wait already has those files.
func (c *TaskChat) TurnAttachmentIDs(tx *gorm.DB, originID uuid.UUID, opening bool) ([]uuid.UUID, error) {
	query := tx.Model(&TaskChatAttachment{}).
		Joins("JOIN task_chat_messages m ON m.id = task_chat_attachments.message_id").
		Joins("JOIN task_chat_messages origin ON origin.chat_id = m.chat_id AND origin.id = ? AND m.sequence <= origin.sequence", originID).
		Joins("JOIN files f ON f.id = task_chat_attachments.file_id").
		Where("m.chat_id = ? AND m.kind = ?", c.ID, TaskChatMessageUser).
		Where("f.organization_id = ? AND f.factory_id = ? AND f.work_order_id = ? AND f.scope = ? AND f.purpose = ? AND f.state = ?",
			c.OrganizationID, c.FactoryID, c.WorkOrderID, blob.ScopeTask, FilePurposeAttachment, FileStateReady)
	if !opening {
		query = query.Where("m.delivered = false")
	}
	var ids []uuid.UUID
	err := query.Order("m.sequence, task_chat_attachments.created_at").Pluck("task_chat_attachments.file_id", &ids).Error
	return ids, err
}

func (c *TaskChat) AddAttachment(tx *gorm.DB, messageID, fileID uuid.UUID, filename, contentType string) error {
	return tx.Create(&TaskChatAttachment{
		ID:          uuid.New(),
		MessageID:   messageID,
		FileID:      fileID,
		Filename:    filename,
		ContentType: contentType,
		CreatedAt:   time.Now(),
	}).Error
}

// RecentWindow returns the newest messages that fit the rune budget and how
// many older messages were left out.
func (c *TaskChat) RecentWindow(tx *gorm.DB, hardLimit int) (ConversationWindow, error) {
	messages, err := c.ListMessages(tx, 1000)
	if err != nil {
		return ConversationWindow{}, err
	}
	turns := make([]ConversationTurn, 0, len(messages))
	for _, message := range messages {
		if message.Kind != TaskChatMessageUser && message.Kind != TaskChatMessageAssistant && message.Kind != TaskChatMessageAnswer && message.Kind != TaskChatMessageNotice {
			continue
		}
		role := "User"
		if message.Kind != TaskChatMessageUser && message.Kind != TaskChatMessageAnswer {
			role = "Agent"
		}
		current := c.WaitState == TaskChatWaitResolved && c.WaitMessageID != nil && *c.WaitMessageID == message.ID
		turns = append(turns, ConversationTurn{Role: role, Text: message.Text, ID: message.ID.String(), Current: current})
	}
	if hardLimit <= 0 {
		hardLimit = TaskChatDefaultWindowRunes
	}
	return WindowConversation(turns, hardLimit, ConversationWindowRetentionPercent), nil
}

// FindTaskChatByRun returns the chat whose assistant run is this canvas run.
func FindTaskChatByRun(tx *gorm.DB, runID uuid.UUID) (*TaskChat, error) {
	var chat TaskChat
	err := tx.Where("canvas_run_id = ?", runID).First(&chat).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTaskChatNotFound
	}
	if err != nil {
		return nil, err
	}
	return &chat, nil
}

// BeginWait returns the next turn and leaves it undelivered. The caller marks
// the batch delivered with AcknowledgeWait after the response is written. A
// failed write therefore returns the same origin on the next call.
// Pending notices are a turn when no user message or answer is waiting.
func (c *TaskChat) BeginWait(tx *gorm.DB) (*TaskChatMessage, error) {
	var message *TaskChatMessage
	err := tx.Transaction(func(inner *gorm.DB) error {
		if err := c.lock(inner); err != nil {
			return err
		}
		var pending []TaskChatMessage
		err := inner.Where(
			"chat_id = ? AND delivered = ? AND kind IN ? AND COALESCE(data->>'hold', '') <> 'true'",
			c.ID,
			false,
			[]string{TaskChatMessageUser, TaskChatMessageAnswer, TaskChatMessageNotice},
		).Order("sequence ASC").Find(&pending).Error
		if err != nil {
			return err
		}
		origin := taskChatWaitOrigin(pending)
		if origin == nil {
			return c.saveWait(inner, TaskChatWaitPending, "", nil)
		}
		composed := *origin
		composed.Text = taskChatWaitBatchText(pending, origin.Sequence)
		composed.Delivered = false
		message = &composed
		return c.saveWait(inner, TaskChatWaitResolved, TaskChatWaitKindMessage, &origin.ID)
	})
	return message, err
}

func taskChatWaitOrigin(pending []TaskChatMessage) *TaskChatMessage {
	var user *TaskChatMessage
	var notice *TaskChatMessage
	for i := range pending {
		switch pending[i].Kind {
		case TaskChatMessageUser, TaskChatMessageAnswer:
			user = &pending[i]
		case TaskChatMessageNotice:
			notice = &pending[i]
		}
	}
	if user != nil {
		return user
	}
	return notice
}

func taskChatWaitBatchText(pending []TaskChatMessage, originSequence int64) string {
	parts := make([]string, 0, len(pending))
	for i := range pending {
		if pending[i].Sequence > originSequence {
			continue
		}
		text := strings.TrimSpace(pending[i].Text)
		if text == "" {
			continue
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n\n")
}

// AcknowledgeWait marks the origin and the earlier pending rows delivered.
func (c *TaskChat) AcknowledgeWait(tx *gorm.DB, messageID uuid.UUID) error {
	if c == nil || messageID == uuid.Nil {
		return nil
	}
	var origin TaskChatMessage
	err := tx.Where("id = ? AND chat_id = ?", messageID, c.ID).First(&origin).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return tx.Model(&TaskChatMessage{}).Where(
		"chat_id = ? AND delivered = ? AND sequence <= ? AND kind IN ? AND COALESCE(data->>'hold', '') <> 'true'",
		c.ID,
		false,
		origin.Sequence,
		[]string{TaskChatMessageUser, TaskChatMessageAnswer, TaskChatMessageNotice},
	).Update("delivered", true).Error
}

// DeliverPendingTurns marks the rows that were waiting when the user stopped
// the assistant. A message sent after this call can wake the assistant again.
func (c *TaskChat) DeliverPendingTurns(tx *gorm.DB) error {
	if c == nil || tx == nil {
		return nil
	}
	return tx.Model(&TaskChatMessage{}).Where(
		"chat_id = ? AND delivered = ? AND kind IN ? AND COALESCE(data->>'hold', '') <> 'true'",
		c.ID,
		false,
		[]string{TaskChatMessageUser, TaskChatMessageAnswer, TaskChatMessageNotice},
	).Update("delivered", true).Error
}

func (c *TaskChat) saveWait(tx *gorm.DB, state, kind string, messageID *uuid.UUID) error {
	c.WaitState = state
	c.WaitKind = kind
	c.WaitMessageID = messageID
	now := time.Now()
	c.UpdatedAt = now
	c.HeartbeatAt = &now
	return tx.Model(c).Updates(map[string]any{
		"wait_state":      c.WaitState,
		"wait_kind":       c.WaitKind,
		"wait_message_id": c.WaitMessageID,
		"heartbeat_at":    c.HeartbeatAt,
		"updated_at":      c.UpdatedAt,
	}).Error
}
