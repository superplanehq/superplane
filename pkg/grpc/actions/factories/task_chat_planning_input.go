package factories

import (
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const (
	planningAnswerInstructions  = "The user answered your questions. Update the plan and the scores with these answers."
	planningMessageInstructions = "The user sent a message in the task chat after your last turn. Read any attached files. Answer the message and, when it asks for a change, update the plan and the scores."
)

// lockPlanningQuestion reports whether a Planning run of this task asked the
// question. It locks the open Planning runs before the caller locks the chat.
func lockPlanningQuestion(tx *gorm.DB, order *models.FactoryWorkOrder, question *models.TaskChatMessage) (bool, error) {
	if question.AuthorRunID == nil {
		return false, nil
	}
	planning, err := models.IsTaskPlanningRun(tx, order.ID, *question.AuthorRunID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || !planning {
		return false, err
	}
	_, err = order.LockUnfinishedPlanningRuns(tx)
	return err == nil, err
}

// resumePlanningWithAnswers gives the answers to a new Planning run. Only
// Planning can change the plan and the scores of a draft. This applies to
// every workspace, with or without the task chat feature. handled is false
// when Planning cannot start and the assistant must read the answers.
func resumePlanningWithAnswers(
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	chat *models.TaskChat,
	question *models.TaskChatMessage,
	actor uuid.UUID,
) (*TaskChatEffects, bool, error) {
	if order.State != models.FactoryWorkOrderStateDraft || !factoryModel.PlanningEnabled || question.AuthorRunID == nil {
		return nil, false, nil
	}
	if err := assertTaskChatBilling(tx, order.OrganizationID); err != nil {
		if taskChatBillingBlocked(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	open, err := order.LockUnfinishedPlanningRuns(tx)
	if err != nil {
		return nil, false, err
	}
	if open {
		// The finalizer of that run calls ResumePlanningForHeldInput.
		return nil, true, models.HoldTaskChatAnswers(tx, chat.ID, question.ID)
	}
	asked, err := models.FindUnscopedCanvasRun(tx, *question.AuthorRunID)
	if err != nil {
		return nil, false, err
	}
	canvas, err := models.FindCanvasInTransaction(tx, order.OrganizationID, asked.WorkflowID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	answers, err := taskChatCollectedAnswers(tx, chat.ID, question.ID)
	if err != nil {
		return nil, false, err
	}
	instructions, err := optionRunInstructions(planningAnswerInstructions, answers)
	if err != nil {
		return nil, false, err
	}
	effects, err := startPlanningFromChat(tx, factoryModel, order, chat, canvas, taskChatStartInput{
		Instructions: instructions,
		RequestID:    "planning-answer:" + question.ID.String(),
		OriginID:     question.ID,
		Actor:        actor,
	})
	if err != nil || effects == nil {
		return nil, false, err
	}
	err = tx.Model(&models.TaskChatMessage{}).Where(
		"chat_id = ? AND source_message_id = ? AND kind = ?", chat.ID, question.ID, models.TaskChatMessageAnswer,
	).Update("delivered", true).Error
	return effects, err == nil, err
}

// startPlanningFromChat starts one Planning run with the instructions. It
// returns nil effects when the automation does not start.
func startPlanningFromChat(
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	chat *models.TaskChat,
	canvas *models.Canvas,
	input taskChatStartInput,
) (*TaskChatEffects, error) {
	events, err := startTaskChatCanvas(tx, factoryModel, order, canvas)
	if err != nil || len(events) == 0 {
		return nil, err
	}
	run, err := models.FindCanvasRunByRootEventInTransaction(tx, events[len(events)-1].ID)
	if err != nil {
		return nil, err
	}
	// The event router links the run later. Link it now so a later answer or
	// message waits for it.
	if err := order.RecordRefinementRun(tx, run.ID); err != nil {
		return nil, err
	}
	input.CanvasID = canvas.ID
	input.Intent = models.TaskChatActionIntentExplicit
	if _, _, _, err := prepareTaskChatStartRequest(tx, factoryModel, order, chat, input); err != nil {
		return nil, err
	}
	if err := bindTaskChatRequest(tx, chat, input, run.ID); err != nil {
		return nil, err
	}
	if err := models.RecordTaskChatRunEvent(tx, order, run, "started", canvas.Name, ""); err != nil {
		return nil, err
	}
	if err := models.MarkTaskChatRunStartedByChat(tx, run.ID); err != nil {
		return nil, err
	}
	return &TaskChatEffects{Events: events, Runs: []*models.CanvasRun{run}}, nil
}

// planningReadsTaskChat reports a draft in a workspace without the task chat
// feature. The assistant cannot start Planning there, and only Planning can
// change the plan and the scores.
func planningReadsTaskChat(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder) bool {
	return order.State == models.FactoryWorkOrderStateDraft && factoryModel.PlanningEnabled &&
		!models.TaskChatFeatureEnabled(tx, order.OrganizationID)
}

// resumePlanningWithMessages gives the unread user messages to a new Planning
// run. While a Planning run is open, the messages wait for its finalizer.
// handled is false when the assistant must read the messages.
func resumePlanningWithMessages(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat) (*TaskChatEffects, bool, error) {
	messages, err := chat.ListUnreadUserMessages(tx)
	if err != nil || len(messages) == 0 {
		return nil, false, err
	}
	toAssistant := func() (*TaskChatEffects, bool, error) {
		return nil, false, chat.ReleaseHeldUserMessages(tx)
	}
	last := messages[len(messages)-1]
	if !planningReadsTaskChat(tx, factoryModel, order) || last.AuthorUserID == nil {
		return toAssistant()
	}
	if err := assertTaskChatBilling(tx, order.OrganizationID); err != nil {
		if taskChatBillingBlocked(err) {
			return toAssistant()
		}
		return nil, false, err
	}
	open, err := order.LockUnfinishedPlanningRuns(tx)
	if err != nil {
		return nil, false, err
	}
	if open {
		return nil, true, chat.HoldUserMessages(tx)
	}
	previous, err := order.LatestPlanningRun(tx)
	if err != nil {
		return nil, false, err
	}
	if previous == nil {
		return toAssistant()
	}
	canvas, err := models.FindCanvasInTransaction(tx, order.OrganizationID, previous.WorkflowID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return toAssistant()
	}
	if err != nil {
		return nil, false, err
	}
	texts := make([]string, 0, len(messages))
	for _, message := range messages {
		if text := strings.TrimSpace(message.Text); text != "" {
			texts = append(texts, text)
		}
	}
	text := strings.Join(texts, "\n\n")
	if len(text) > models.TaskChatInstructionLimit {
		return toAssistant()
	}
	instructions, err := optionRunInstructions(planningMessageInstructions, text)
	if err != nil {
		return nil, false, err
	}
	effects, err := startPlanningFromChat(tx, factoryModel, order, chat, canvas, taskChatStartInput{
		Instructions: instructions,
		RequestID:    models.PlanningMessageRequestPrefix + last.ID.String(),
		OriginID:     last.ID,
		Actor:        *last.AuthorUserID,
	})
	if err != nil {
		return nil, false, err
	}
	if effects == nil {
		return toAssistant()
	}
	return effects, true, chat.MarkUserMessagesRead(tx, last.Sequence)
}

// ResumePlanningForHeldInput starts Planning again when the user answered or
// wrote before the open Planning run had finished.
func ResumePlanningForHeldInput(db *gorm.DB, finishedRunID uuid.UUID) error {
	order, err := models.FindRefinementWorkOrder(db, finishedRunID)
	if errors.Is(err, models.ErrFactoryWorkOrderNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var factoryModel *models.Factory
	var effects *TaskChatEffects
	err = db.Transaction(func(tx *gorm.DB) error {
		open, err := order.LockUnfinishedPlanningRuns(tx)
		if err != nil || open {
			return err
		}
		chat, err := models.FindTaskChatByWorkOrder(tx, order.ID)
		if errors.Is(err, models.ErrTaskChatNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		questions, err := chat.ListQuestionsWithHeldAnswers(tx)
		if err != nil {
			return err
		}
		held, err := chat.HasHeldUserMessages(tx)
		if err != nil || (len(questions) == 0 && !held) {
			return err
		}
		factoryModel, err = models.FindFactory(tx, order.OrganizationID, order.FactoryID)
		if err != nil {
			return err
		}
		for i := range questions {
			question := &questions[i]
			if err := models.ReleaseHeldTaskChatAnswers(tx, chat.ID, question.ID); err != nil {
				return err
			}
			var answer models.TaskChatMessage
			if err := tx.Where("chat_id = ? AND source_message_id = ? AND kind = ?", chat.ID, question.ID, models.TaskChatMessageAnswer).
				Order("sequence DESC").First(&answer).Error; err != nil {
				return err
			}
			if answer.AuthorUserID == nil {
				continue
			}
			// A second question waits for the run that the first one starts.
			// If Planning cannot start, the wake sweep gives the answers to the assistant.
			started, _, err := resumePlanningWithAnswers(tx, factoryModel, order, chat, question, *answer.AuthorUserID)
			if err != nil {
				return err
			}
			if started != nil {
				effects = started
			}
		}
		if !held {
			return nil
		}
		// The messages wait again when an answer has just started Planning.
		started, _, err := resumePlanningWithMessages(tx, factoryModel, order, chat)
		if started != nil {
			effects = started
		}
		return err
	})
	if err != nil {
		return err
	}
	if effects != nil {
		PublishTaskChatEffects(factoryModel, order, effects)
	}
	return nil
}
