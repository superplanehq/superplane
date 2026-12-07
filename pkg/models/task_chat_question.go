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
	for _, question := range questions {
		prompt := strings.TrimSpace(question.Prompt)
		if prompt == "" {
			return nil, ErrTaskChatQuestionInvalid
		}
		options := make([]TaskChatQuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			label := strings.TrimSpace(option.Label)
			if label == "" {
				continue
			}
			if len(options) == TaskChatMaxOptions {
				break
			}
			item := TaskChatQuestionOption{Label: label}
			if option.Action != nil {
				actionType := strings.TrimSpace(option.Action.Type)
				automation := strings.TrimSpace(option.Action.Automation)
				if actionType != TaskChatActionStartAutomation || automation == "" {
					return nil, ErrTaskChatQuestionInvalid
				}
				item.Action = &TaskChatOptionAction{Type: actionType, Automation: automation}
			}
			options = append(options, item)
		}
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
	var open int64
	err = tx.Model(&TaskChatMessage{}).
		Where("chat_id = ? AND author_run_id = ? AND kind = ?", c.ID, runID, TaskChatMessageQuestion).
		Where("data->>'state' = ?", TaskChatQuestionOpen).
		Count(&open).Error
	if err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, ErrTaskChatQuestionInvalid
	}
	payload, err := jsonData(map[string]any{
		"state":           TaskChatQuestionOpen,
		"automation_id":   automationID,
		"automation_name": automationName,
		"questions":       normalized,
	})
	if err != nil {
		return nil, err
	}
	return c.AppendMessage(tx, TaskChatMessageInput{
		Kind:        TaskChatMessageQuestion,
		Text:        normalized[0].Prompt,
		Data:        payload,
		AuthorRunID: &runID,
		Delivered:   true,
	})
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

// AnswerTaskChatQuestion records one answer. The card closes when every
// question has an answer.
func AnswerTaskChatQuestion(tx *gorm.DB, message *TaskChatMessage, index int, label string, userID uuid.UUID) error {
	if message == nil || message.ID == uuid.Nil {
		return ErrTaskChatQuestionInvalid
	}
	var locked TaskChatMessage
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "id = ?", message.ID).Error; err != nil {
		return err
	}
	payload, err := decodeTaskChatQuestions(&locked)
	if err != nil {
		return err
	}
	if index < 0 || index >= len(payload.Questions) {
		return ErrTaskChatQuestionInvalid
	}
	if strings.TrimSpace(payload.Questions[index].Answer) != "" {
		return ErrTaskChatQuestionClosed
	}
	wanted := strings.TrimSpace(label)
	matched := false
	for _, option := range payload.Questions[index].Options {
		if option.Label == wanted {
			matched = true
			break
		}
	}
	if !matched {
		return ErrTaskChatQuestionInvalid
	}
	payload.Questions[index].Answer = wanted
	payload.Questions[index].AnsweredBy = userID.String()
	payload.State = TaskChatQuestionAnswered
	for _, question := range payload.Questions {
		if strings.TrimSpace(question.Answer) == "" {
			payload.State = TaskChatQuestionOpen
			break
		}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.Model(&locked).Update("data", datatypes.JSON(encoded)).Error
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
	if payload.State != "" && payload.State != TaskChatQuestionOpen {
		return storedTaskChatQuestions{}, ErrTaskChatQuestionClosed
	}
	return payload, nil
}
