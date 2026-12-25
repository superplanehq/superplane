package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const PlanningSessionMessageRoleSurvey = "survey"

type PlanningSessionMessage struct {
	ID                 uuid.UUID
	SessionID          uuid.UUID
	Role               string
	Text               string
	Delivered          bool
	UserID             *uuid.UUID
	ActivityID         *uuid.UUID
	InReplyToMessageID *uuid.UUID
	CreatedAt          time.Time
}

func (PlanningSessionMessage) TableName() string {
	return "factory_planning_session_messages"
}

func sessionWaitText(tx *gorm.DB, session *FactoryPlanningSession, text string, refined bool) string {
	return planningWaitTextForKind(text, refined, session.Draft(), session.IsAnalysisSession())
}

func (s *FactoryPlanningSession) usesAnalysisFollowUp(_ *gorm.DB) bool {
	return s.IsAnalysisSession()
}

func CountPlanningSessionUserMessages(tx *gorm.DB, sessionID uuid.UUID) (int64, error) {
	var count int64
	err := tx.Model(&PlanningSessionMessage{}).
		Where("session_id = ? AND role = ?", sessionID, PlanningSessionMessageRoleUser).
		Count(&count).Error
	return count, err
}

func ListPlanningSessionMessages(tx *gorm.DB, sessionID uuid.UUID) ([]PlanningSessionMessage, error) {
	return listPlanningSessionMessages(tx.Where("role <> ?", PlanningSessionMessageRoleSurvey), sessionID)
}

func (s *FactoryPlanningSession) ListConversation(tx *gorm.DB) ([]PlanningSessionMessage, error) {
	return listPlanningSessionMessages(tx, s.ID)
}

func listPlanningSessionMessages(tx *gorm.DB, sessionID uuid.UUID) ([]PlanningSessionMessage, error) {
	var messages []PlanningSessionMessage
	err := tx.Where("session_id = ?", sessionID).Order("created_at ASC, id ASC").Find(&messages).Error
	return messages, err
}

func (s *FactoryPlanningSession) ProposeSurvey(tx *gorm.DB, survey PlanningSessionSurvey) error {
	return s.withLockedPlanningRun(tx, func(inner *gorm.DB) error {
		if err := s.guardOpen(); err != nil {
			return err
		}
		normalized, err := normalizePlanningSurvey(survey)
		if err != nil {
			return err
		}
		id := uuid.New()
		s.SurveyID = &id
		normalized.InReplyToMessageID = s.TurnMessageID
		s.Survey = datatypes.NewJSONType(normalized)
		if s.IsAnalysisSession() {
			body, err := json.Marshal(normalized)
			if err != nil {
				return err
			}
			if err := inner.Create(&PlanningSessionMessage{
				ID: id, SessionID: s.ID, Role: PlanningSessionMessageRoleSurvey, Text: string(body),
				Delivered: true, InReplyToMessageID: s.TurnMessageID, CreatedAt: time.Now(),
			}).Error; err != nil {
				return err
			}
		}
		return s.saveSurvey(inner)
	})
}

func (s *FactoryPlanningSession) SendUserMessage(tx *gorm.DB, text string, userID uuid.UUID) error {
	_, err := s.StoreUserMessage(tx, text, userID)
	return err
}

func (s *FactoryPlanningSession) StoreUserMessage(tx *gorm.DB, text string, userID uuid.UUID) (uuid.UUID, error) {
	return s.storeUserMessage(tx, text, userID, nil)
}

func (s *FactoryPlanningSession) StoreSurveyAnswer(tx *gorm.DB, text string, userID uuid.UUID, surveyID *uuid.UUID) (uuid.UUID, error) {
	return s.storeUserMessage(tx, text, userID, surveyID)
}

func (s *FactoryPlanningSession) storeUserMessage(tx *gorm.DB, text string, userID uuid.UUID, replyTo *uuid.UUID) (uuid.UUID, error) {
	messageID := uuid.New()
	err := tx.Transaction(func(inner *gorm.DB) error {
		if err := s.lockAndReload(inner); err != nil {
			return err
		}
		if err := s.guardOpen(); err != nil {
			return err
		}
		body := strings.TrimSpace(text)
		if body == "" {
			return fmt.Errorf("%w: message is required", ErrFactoryPlanningSessionInvalid)
		}
		message := PlanningSessionMessage{
			ID:                 messageID,
			SessionID:          s.ID,
			Role:               PlanningSessionMessageRoleUser,
			Text:               body,
			CreatedAt:          time.Now(),
			InReplyToMessageID: replyTo,
		}
		if userID != uuid.Nil {
			message.UserID = &userID
		}
		s.clearSurvey()
		refined, err := s.applyRefineNote(inner, body)
		if err != nil {
			return err
		}
		if s.WaitState == PlanningWaitPending {
			message.Delivered = true
			s.resolveWait(PlanningWaitResult{Kind: PlanningWaitKindMessage, Text: sessionWaitText(inner, s, body, refined), MessageID: &message.ID})
		}
		if err := inner.Create(&message).Error; err != nil {
			return err
		}
		if err := s.saveSessionMutation(inner); err != nil {
			return err
		}
		return s.reloadMessages(inner)
	})
	return messageID, err
}

func (s *FactoryPlanningSession) RecordAgentMessage(tx *gorm.DB, text string) error {
	return s.RecordAgentMessageForActivity(tx, text, uuid.Nil)
}

func (s *FactoryPlanningSession) RecordAgentMessageForActivity(tx *gorm.DB, text string, activityID uuid.UUID) error {
	return s.withLockedPlanningRun(tx, func(inner *gorm.DB) error {
		if err := s.guardOpen(); err != nil {
			return err
		}
		body := strings.TrimSpace(text)
		if body == "" {
			return fmt.Errorf("%w: message is required", ErrFactoryPlanningSessionInvalid)
		}
		message := PlanningSessionMessage{
			ID:                 uuid.New(),
			SessionID:          s.ID,
			Role:               PlanningSessionMessageRoleAgent,
			InReplyToMessageID: s.TurnMessageID,
			Text:               body,
			Delivered:          true,
			CreatedAt:          time.Now(),
		}
		if activityID != uuid.Nil {
			var activity PlanningSessionActivity
			err := inner.Select("id", "session_id").Where("id = ?", activityID).First(&activity).Error
			if err == nil && activity.SessionID != s.ID {
				return fmt.Errorf("%w: activity belongs to a different session", ErrFactoryPlanningSessionInvalid)
			}
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				message.ActivityID = &activityID
			}
		}
		if err := inner.Create(&message).Error; err != nil {
			return err
		}
		return s.reloadMessages(inner)
	})
}

func (s *FactoryPlanningSession) reloadMessages(tx *gorm.DB) error {
	messages, err := ListPlanningSessionMessages(tx, s.ID)
	if err != nil {
		return err
	}
	s.Messages = messages
	return nil
}

// StartAnalysisRewind gives the oldest queued message the first turn and links
// the run before routing so its finalizer can close the session on rejection.
func (s *FactoryPlanningSession) StartAnalysisRewind(tx *gorm.DB, runID uuid.UUID) error {
	message, found, err := s.nextUndeliveredUserMessage(tx)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: no queued message to restart analysis", ErrFactoryPlanningSessionInvalid)
	}
	if err := tx.Model(&message).Update("delivered", true).Error; err != nil {
		return err
	}
	s.CanvasRunID = &runID
	s.TurnMessageID = &message.ID
	if err := tx.Model(s).Updates(map[string]any{
		"canvas_run_id":   s.CanvasRunID,
		"turn_message_id": s.TurnMessageID,
	}).Error; err != nil {
		return err
	}
	return s.reloadMessages(tx)
}

func (s *FactoryPlanningSession) requeueIncompleteAnalysisTurn(tx *gorm.DB) error {
	if !s.IsAnalysisSession() || s.TurnMessageID == nil || s.CanvasID == nil {
		return nil
	}
	if survey := s.CurrentSurvey(); survey.InReplyToMessageID != nil && *survey.InReplyToMessageID == *s.TurnMessageID {
		return nil
	}
	// A reserved message still needs its first turn. DetachAgentRun puts it back in the queue.
	if s.WaitKind == PlanningWaitKindMessage && s.WaitMessageID != nil && *s.WaitMessageID != *s.TurnMessageID {
		return nil
	}
	// The follow-up loop can exit successfully after an unanswered turn fails.
	output := tx.Model(&PlanningSessionMessage{}).Select("1").
		Where("session_id = ? AND in_reply_to_message_id = ?", s.ID, *s.TurnMessageID).
		Where("role IN ?", []string{PlanningSessionMessageRoleAgent, PlanningSessionMessageRolePlan, PlanningSessionMessageRoleSurvey})
	// Preserve the interrupted turn on cancellation. After other exits, let queued messages advance.
	cancelledRun := tx.Model(&CanvasRun{}).Select("1").
		Where("workflow_id = ? AND id = ?", *s.CanvasID, s.CanvasRunID).
		Where("state = ? OR result = ?", CanvasRunStateCancelling, CanvasRunResultCancelled)
	queued := tx.Model(&PlanningSessionMessage{}).Select("1").
		Where("session_id = ? AND role = ? AND delivered = ? AND id <> ?", s.ID, PlanningSessionMessageRoleUser, false, *s.TurnMessageID)
	return tx.Model(&PlanningSessionMessage{}).
		Where("session_id = ? AND id = ? AND role = ?", s.ID, *s.TurnMessageID, PlanningSessionMessageRoleUser).
		Where("NOT EXISTS (?)", output).
		Where("NOT EXISTS (?) OR EXISTS (?)", queued, cancelledRun).
		Update("delivered", false).Error
}

func (s *FactoryPlanningSession) nextUndeliveredUserMessage(tx *gorm.DB) (PlanningSessionMessage, bool, error) {
	var message PlanningSessionMessage
	err := tx.
		Where("session_id = ? AND role = ? AND delivered = ?", s.ID, PlanningSessionMessageRoleUser, false).
		Order("created_at ASC, id ASC").
		First(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PlanningSessionMessage{}, false, nil
	}
	if err != nil {
		return PlanningSessionMessage{}, false, err
	}
	return message, true, nil
}

func (s *FactoryPlanningSession) deliverUserMessage(tx *gorm.DB, message PlanningSessionMessage, refined bool) error {
	if err := tx.Model(&message).Select("Delivered").Updates(PlanningSessionMessage{Delivered: true}).Error; err != nil {
		return err
	}
	s.resolveWait(PlanningWaitResult{Kind: PlanningWaitKindMessage, Text: sessionWaitText(tx, s, message.Text, refined), MessageID: &message.ID})
	return nil
}

func normalizePlanningSurvey(survey PlanningSessionSurvey) (PlanningSessionSurvey, error) {
	if len(survey.Questions) == 0 {
		return PlanningSessionSurvey{}, fmt.Errorf("%w: survey needs a question", ErrFactoryPlanningSessionInvalid)
	}
	if len(survey.Questions) > maxPlanningSurveyQuestions {
		return PlanningSessionSurvey{}, fmt.Errorf("%w: survey has too many questions", ErrFactoryPlanningSessionInvalid)
	}
	questions := make([]PlanningSessionSurveyQuestion, 0, len(survey.Questions))
	for _, question := range survey.Questions {
		prompt := strings.TrimSpace(question.Prompt)
		if prompt == "" {
			return PlanningSessionSurvey{}, fmt.Errorf("%w: survey question is required", ErrFactoryPlanningSessionInvalid)
		}
		options := make([]string, 0, len(question.Options))
		for _, option := range question.Options {
			option = strings.TrimSpace(option)
			if option == "" {
				continue
			}
			options = append(options, option)
			if len(options) == maxPlanningSurveyOptions {
				break
			}
		}
		if len(options) == 0 {
			return PlanningSessionSurvey{}, fmt.Errorf("%w: survey question needs an option", ErrFactoryPlanningSessionInvalid)
		}
		if question.RecommendedOption != "" && !slices.Contains(options, question.RecommendedOption) {
			return PlanningSessionSurvey{}, fmt.Errorf("%w: recommended option must match an option exactly", ErrFactoryPlanningSessionInvalid)
		}
		questions = append(questions, PlanningSessionSurveyQuestion{
			Prompt: prompt, Options: options, RecommendedOption: question.RecommendedOption,
		})
	}
	return PlanningSessionSurvey{Questions: questions}, nil
}
