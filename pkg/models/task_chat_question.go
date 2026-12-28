package models

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	TaskChatMaxQuestions = 5
	TaskChatMaxOptions   = 6
)

var ErrTaskChatQuestionInvalid = errors.New("invalid task chat question")

// TaskChatOptionAction is an explicit action carried by a survey option.
type TaskChatOptionAction struct {
	Type       string `json:"type"`
	Automation string `json:"automation"`
	// Instructions and Revision go to the run that the option starts, as they
	// do for start_automation. Revision names an existing pull request or branch.
	Instructions string         `json:"instructions,omitempty"`
	Revision     datatypes.JSON `json:"revision,omitempty"`
}

// TaskChatQuestionOption is one choice on a question card.
type TaskChatQuestionOption struct {
	Label  string                `json:"label"`
	Action *TaskChatOptionAction `json:"action,omitempty"`
}

// TaskChatQuestionInput is one question an automation asks in the chat.
type TaskChatQuestionInput struct {
	Prompt            string                   `json:"prompt"`
	Options           []TaskChatQuestionOption `json:"options"`
	RecommendedOption string                   `json:"recommended_option,omitempty"`
}

// NormalizeTaskChatQuestions checks limits and option actions.
// An action must name a start_automation target. The caller checks that the
// automation exists.
func NormalizeTaskChatQuestions(questions []TaskChatQuestionInput) ([]TaskChatQuestionInput, error) {
	if len(questions) == 0 || len(questions) > TaskChatMaxQuestions {
		return nil, ErrTaskChatQuestionInvalid
	}
	normalized := make([]TaskChatQuestionInput, 0, len(questions))
	actionQuestionSeen := false
	for _, question := range questions {
		prompt := strings.TrimSpace(question.Prompt)
		if prompt == "" {
			return nil, ErrTaskChatQuestionInvalid
		}
		options := make([]TaskChatQuestionOption, 0, len(question.Options))
		hasAction := false
		for _, option := range question.Options {
			label := strings.TrimSpace(option.Label)
			if label == "" {
				continue
			}
			if len(options) == TaskChatMaxOptions {
				break
			}
			// An answer selects an option by its label.
			if questionOptionExists(options, label) {
				return nil, ErrTaskChatQuestionInvalid
			}
			item := TaskChatQuestionOption{Label: label}
			if option.Action != nil {
				hasAction = true
				actionType := strings.TrimSpace(option.Action.Type)
				automation := strings.TrimSpace(option.Action.Automation)
				instructions := strings.TrimSpace(option.Action.Instructions)
				if actionType != TaskChatActionStartAutomation || automation == "" || len(instructions) > TaskChatInstructionLimit {
					return nil, ErrTaskChatQuestionInvalid
				}
				item.Action = &TaskChatOptionAction{
					Type:         actionType,
					Automation:   automation,
					Instructions: instructions,
					Revision:     option.Action.Revision,
				}
			}
			options = append(options, item)
		}
		if hasAction && actionQuestionSeen {
			return nil, ErrTaskChatQuestionInvalid
		}
		actionQuestionSeen = actionQuestionSeen || hasAction
		if len(options) == 0 {
			return nil, ErrTaskChatQuestionInvalid
		}
		recommended := strings.TrimSpace(question.RecommendedOption)
		if recommended != "" && !questionOptionExists(options, recommended) {
			return nil, ErrTaskChatQuestionInvalid
		}
		normalized = append(normalized, TaskChatQuestionInput{
			Prompt:            prompt,
			Options:           options,
			RecommendedOption: recommended,
		})
	}
	return normalized, nil
}

func questionOptionExists(options []TaskChatQuestionOption, label string) bool {
	for _, option := range options {
		if option.Label == label {
			return true
		}
	}
	return false
}

// OpenQuestionCount is the number of question cards that are still open.
func (c *TaskChat) OpenQuestionCount(tx *gorm.DB) (int64, error) {
	var count int64
	err := tx.Model(&TaskChatMessage{}).
		Where("chat_id = ? AND kind = ?", c.ID, TaskChatMessageQuestion).
		Where("data->>'state' = ?", TaskChatQuestionOpen).
		Count(&count).Error
	return count, err
}

// CountRunPosts counts progress notes one run has already posted.
func (c *TaskChat) CountRunPosts(tx *gorm.DB, runID uuid.UUID) (int64, error) {
	since := int64(0)
	if c.WaitMessageID != nil {
		var origin TaskChatMessage
		if err := tx.Select("sequence").First(&origin, "id = ?", *c.WaitMessageID).Error; err == nil {
			since = origin.Sequence
		}
	}
	var count int64
	err := tx.Model(&TaskChatMessage{}).
		Where("chat_id = ? AND author_run_id = ? AND kind = ? AND sequence > ?", c.ID, runID, TaskChatMessageAssistant, since).
		Count(&count).Error
	return count, err
}

func (c *TaskChat) PostRunMessage(tx *gorm.DB, runID uuid.UUID, text string) (*TaskChatMessage, error) {
	count, err := c.CountRunPosts(tx, runID)
	if err != nil {
		return nil, err
	}
	if count >= TaskChatPostsPerRunLimit {
		return nil, ErrTaskChatPostLimit
	}
	return c.AppendMessage(tx, TaskChatMessageInput{
		Kind:        TaskChatMessageAssistant,
		Text:        strings.TrimSpace(text),
		AuthorRunID: &runID,
		Delivered:   true,
	})
}

func (c *TaskChat) AskQuestions(tx *gorm.DB, runID uuid.UUID, automationID, automationName string, questions []TaskChatQuestionInput) (*TaskChatMessage, error) {
	normalized, err := NormalizeTaskChatQuestions(questions)
	if err != nil {
		return nil, err
	}
	var message *TaskChatMessage
	err = tx.Transaction(func(inner *gorm.DB) error {
		if err := c.LockForUpdate(inner); err != nil {
			return err
		}
		var open int64
		err := inner.Model(&TaskChatMessage{}).
			Where("chat_id = ? AND author_run_id = ? AND kind = ?", c.ID, runID, TaskChatMessageQuestion).
			Where("data->>'state' = ?", TaskChatQuestionOpen).
			Count(&open).Error
		if err != nil {
			return err
		}
		if open > 0 {
			return ErrTaskChatQuestionInvalid
		}
		if err := ExpireOpenTaskChatQuestionsForAutomation(inner, c.ID, strings.TrimSpace(automationID)); err != nil {
			return err
		}
		payload, err := jsonData(map[string]any{
			"state":           TaskChatQuestionOpen,
			"automation_id":   automationID,
			"automation_name": automationName,
			"questions":       normalized,
		})
		if err != nil {
			return err
		}
		message, err = c.AppendMessage(inner, TaskChatMessageInput{
			Kind:        TaskChatMessageQuestion,
			Text:        normalized[0].Prompt,
			Data:        payload,
			AuthorRunID: &runID,
			Delivered:   true,
		})
		return err
	})
	return message, err
}

func jsonData(value any) (datatypes.JSON, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return datatypes.JSON(encoded), nil
}

type storedTaskChatQuestion struct {
	Prompt     string                   `json:"prompt"`
	Options    []TaskChatQuestionOption `json:"options"`
	Answer     string                   `json:"answer,omitempty"`
	AnsweredBy string                   `json:"answered_by,omitempty"`
}

type storedTaskChatQuestions struct {
	State     string                   `json:"state"`
	Questions []storedTaskChatQuestion `json:"questions"`
}

// ChosenQuestionOption returns one unanswered option on a question card.
func ChosenQuestionOption(message *TaskChatMessage, index int, label string) (TaskChatQuestionOption, error) {
	payload, err := decodeTaskChatQuestions(message)
	if err != nil {
		return TaskChatQuestionOption{}, err
	}
	if payload.State != "" && payload.State != TaskChatQuestionOpen {
		return TaskChatQuestionOption{}, ErrTaskChatQuestionClosed
	}
	if index < 0 || index >= len(payload.Questions) {
		return TaskChatQuestionOption{}, ErrTaskChatQuestionInvalid
	}
	question := payload.Questions[index]
	if strings.TrimSpace(question.Answer) != "" {
		return TaskChatQuestionOption{}, ErrTaskChatQuestionClosed
	}
	wanted := strings.TrimSpace(label)
	for _, option := range question.Options {
		if option.Label == wanted {
			return option, nil
		}
	}
	return TaskChatQuestionOption{}, ErrTaskChatQuestionInvalid
}

// QuestionPrompt returns the prompt at index. The caller uses it before the
// answer is stored.
func QuestionPrompt(message *TaskChatMessage, index int) string {
	payload, err := decodeTaskChatQuestions(message)
	if err != nil || index < 0 || index >= len(payload.Questions) {
		if message == nil {
			return ""
		}
		return message.Text
	}
	return payload.Questions[index].Prompt
}

func TaskChatQuestionHasActions(message *TaskChatMessage) bool {
	payload, err := decodeTaskChatQuestions(message)
	if err != nil {
		return false
	}
	for _, question := range payload.Questions {
		for _, option := range question.Options {
			if option.Action != nil {
				return true
			}
		}
	}
	return false
}

type TaskChatSelectedQuestionAction struct {
	Action *TaskChatOptionAction
	Index  int
	Label  string
	Actor  uuid.UUID
}

func SelectedTaskChatQuestionAction(message *TaskChatMessage) (*TaskChatSelectedQuestionAction, error) {
	payload, err := decodeTaskChatQuestions(message)
	if err != nil {
		return nil, err
	}
	var selected *TaskChatSelectedQuestionAction
	for i, question := range payload.Questions {
		for _, option := range question.Options {
			if option.Action == nil || option.Label != question.Answer {
				continue
			}
			actor, err := uuid.Parse(question.AnsweredBy)
			if err != nil || selected != nil {
				return nil, ErrTaskChatQuestionInvalid
			}
			selected = &TaskChatSelectedQuestionAction{Action: option.Action, Index: i, Label: option.Label, Actor: actor}
			break
		}
	}
	return selected, nil
}

// AnswerTaskChatQuestion records one answer and keeps every other field in
// the stored JSON. The bool is true when every question on the card has an
// answer.
func AnswerTaskChatQuestion(tx *gorm.DB, message *TaskChatMessage, index int, label string, userID uuid.UUID) (bool, error) {
	if message == nil || message.ID == uuid.Nil {
		return false, ErrTaskChatQuestionInvalid
	}
	var locked TaskChatMessage
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "id = ?", message.ID).Error; err != nil {
		return false, err
	}
	var payload map[string]any
	if len(locked.Data) > 0 {
		if err := json.Unmarshal(locked.Data, &payload); err != nil {
			return false, err
		}
	}
	if payload == nil {
		return false, ErrTaskChatQuestionClosed
	}
	if state, _ := payload["state"].(string); state != "" && state != TaskChatQuestionOpen {
		return false, ErrTaskChatQuestionClosed
	}
	questions, _ := payload["questions"].([]any)
	if index < 0 || index >= len(questions) {
		return false, ErrTaskChatQuestionInvalid
	}
	question, _ := questions[index].(map[string]any)
	if question == nil {
		return false, ErrTaskChatQuestionInvalid
	}
	if strings.TrimSpace(jsonString(question["answer"])) != "" {
		return false, ErrTaskChatQuestionClosed
	}
	wanted := strings.TrimSpace(label)
	if !questionHasOption(question, wanted) {
		return false, ErrTaskChatQuestionInvalid
	}
	question["answer"] = wanted
	question["answered_by"] = userID.String()
	questions[index] = question
	closed := true
	for _, item := range questions {
		next, _ := item.(map[string]any)
		if next == nil || strings.TrimSpace(jsonString(next["answer"])) == "" {
			closed = false
			break
		}
	}
	payload["questions"] = questions
	payload["state"] = TaskChatQuestionOpen
	if closed {
		payload["state"] = TaskChatQuestionAnswered
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	if err := tx.Model(&locked).Update("data", datatypes.JSON(encoded)).Error; err != nil {
		return false, err
	}
	message.Data = datatypes.JSON(encoded)
	return closed, nil
}

func questionHasOption(question map[string]any, label string) bool {
	options, _ := question["options"].([]any)
	for _, item := range options {
		option, _ := item.(map[string]any)
		if option != nil && jsonString(option["label"]) == label {
			return true
		}
	}
	return false
}

func jsonString(value any) string {
	text, _ := value.(string)
	return text
}

// ExpireOpenTaskChatQuestionsForAutomation closes open questions from the
// same automation when it asks again. A finished run does not close them.
func ExpireOpenTaskChatQuestionsForAutomation(tx *gorm.DB, chatID uuid.UUID, automationID string) error {
	if tx == nil || chatID == uuid.Nil || strings.TrimSpace(automationID) == "" {
		return nil
	}
	automationID = strings.TrimSpace(automationID)
	if err := releaseHeldAnswersForQuestions(tx,
		"chat_id = ? AND kind = ? AND data->>'state' = ? AND data->>'automation_id' = ?",
		chatID, TaskChatMessageQuestion, TaskChatQuestionOpen, automationID,
	); err != nil {
		return err
	}
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = jsonb_set(data, '{state}', to_jsonb(?::text))
		 WHERE chat_id = ? AND kind = ? AND data->>'state' = ? AND data->>'automation_id' = ?`,
		TaskChatQuestionExpired,
		chatID,
		TaskChatMessageQuestion,
		TaskChatQuestionOpen,
		automationID,
	).Error
}

// ExpireOpenTaskChatQuestionsForTask closes open questions when the task
// closes or is archived.
func ExpireOpenTaskChatQuestionsForTask(tx *gorm.DB, workOrderID uuid.UUID) error {
	if tx == nil || workOrderID == uuid.Nil {
		return nil
	}
	if err := releaseHeldAnswersForQuestions(tx,
		"chat_id IN (SELECT id FROM task_chats WHERE work_order_id = ?) AND kind = ? AND data->>'state' = ?",
		workOrderID, TaskChatMessageQuestion, TaskChatQuestionOpen,
	); err != nil {
		return err
	}
	if err := deliverAnswersForQuestions(tx,
		"chat_id IN (SELECT id FROM task_chats WHERE work_order_id = ?) AND kind = ? AND data->>'state' = ?",
		workOrderID, TaskChatMessageQuestion, TaskChatQuestionOpen,
	); err != nil {
		return err
	}
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = jsonb_set(data, '{state}', to_jsonb(?::text))
		 WHERE chat_id IN (SELECT id FROM task_chats WHERE work_order_id = ?)
		   AND kind = ? AND data->>'state' = ?`,
		TaskChatQuestionExpired,
		workOrderID,
		TaskChatMessageQuestion,
		TaskChatQuestionOpen,
	).Error
}

func deliverAnswersForQuestions(tx *gorm.DB, questionWhere string, args ...any) error {
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET delivered = true
		 WHERE kind = ? AND source_message_id IN (
		   SELECT id FROM task_chat_messages WHERE `+questionWhere+`
		 )`,
		append([]any{TaskChatMessageAnswer}, args...)...,
	).Error
}

func releaseHeldAnswersForQuestions(tx *gorm.DB, questionWhere string, args ...any) error {
	return tx.Exec(
		`UPDATE task_chat_messages
		 SET data = COALESCE(data, '{}'::jsonb) - 'hold'
		 WHERE kind = ? AND source_message_id IN (
		   SELECT id FROM task_chat_messages WHERE `+questionWhere+`
		 )`,
		append([]any{TaskChatMessageAnswer}, args...)...,
	).Error
}

func decodeTaskChatQuestions(message *TaskChatMessage) (storedTaskChatQuestions, error) {
	if message == nil || message.Kind != TaskChatMessageQuestion {
		return storedTaskChatQuestions{}, ErrTaskChatQuestionClosed
	}
	var payload storedTaskChatQuestions
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &payload); err != nil {
			return storedTaskChatQuestions{}, err
		}
	}
	return payload, nil
}
