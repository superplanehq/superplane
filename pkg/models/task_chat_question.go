package models

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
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
	var count int64
	err := tx.Model(&TaskChatMessage{}).
		Where("chat_id = ? AND author_run_id = ? AND kind = ?", c.ID, runID, TaskChatMessageAssistant).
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

// ChosenQuestionOption returns the option the user selected.
func ChosenQuestionOption(message *TaskChatMessage, label string) (TaskChatQuestionOption, error) {
	if message == nil || message.Kind != TaskChatMessageQuestion {
		return TaskChatQuestionOption{}, ErrTaskChatQuestionClosed
	}
	var payload struct {
		State     string                  `json:"state"`
		Questions []TaskChatQuestionInput `json:"questions"`
	}
	if len(message.Data) > 0 {
		if err := json.Unmarshal(message.Data, &payload); err != nil {
			return TaskChatQuestionOption{}, err
		}
	}
	if payload.State != TaskChatQuestionOpen {
		return TaskChatQuestionOption{}, ErrTaskChatQuestionClosed
	}
	wanted := strings.TrimSpace(label)
	for _, question := range payload.Questions {
		for _, option := range question.Options {
			if option.Label == wanted {
				return option, nil
			}
		}
	}
	return TaskChatQuestionOption{}, ErrTaskChatQuestionInvalid
}
