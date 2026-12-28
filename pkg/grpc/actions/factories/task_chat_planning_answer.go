package factories

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const planningAnswerInstructions = "The user answered your questions. Update the plan and the scores with these answers."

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
		// The finalizer of that run calls ResumePlanningForHeldAnswers.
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
	events, err := startTaskChatCanvas(tx, factoryModel, order, canvas)
	if err != nil || len(events) == 0 {
		return nil, false, err
	}
	run, err := models.FindCanvasRunByRootEventInTransaction(tx, events[len(events)-1].ID)
	if err != nil {
		return nil, false, err
	}
	// The event router links the run later. Link it now so a second answer
	// waits for it.
	if err := order.RecordRefinementRun(tx, run.ID); err != nil {
		return nil, false, err
	}
	input := taskChatStartInput{
		CanvasID:     canvas.ID,
		Instructions: instructions,
		RequestID:    "planning-answer:" + question.ID.String(),
		Intent:       models.TaskChatActionIntentExplicit,
		OriginID:     question.ID,
		Actor:        actor,
	}
	if _, _, _, err := prepareTaskChatStartRequest(tx, factoryModel, order, chat, input); err != nil {
		return nil, false, err
	}
	if err := bindTaskChatRequest(tx, chat, input, run.ID); err != nil {
		return nil, false, err
	}
	if err := models.RecordTaskChatRunEvent(tx, order, run, "started", canvas.Name, ""); err != nil {
		return nil, false, err
	}
	if err := models.MarkTaskChatRunStartedByChat(tx, run.ID); err != nil {
		return nil, false, err
	}
	err = tx.Model(&models.TaskChatMessage{}).Where(
		"chat_id = ? AND source_message_id = ? AND kind = ?", chat.ID, question.ID, models.TaskChatMessageAnswer,
	).Update("delivered", true).Error
	if err != nil {
		return nil, false, err
	}
	return &TaskChatEffects{Events: events, Runs: []*models.CanvasRun{run}}, true, nil
}

// ResumePlanningForHeldAnswers starts Planning again when the user answered
// before the run that asked had finished.
func ResumePlanningForHeldAnswers(db *gorm.DB, finishedRunID uuid.UUID) error {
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
		if err != nil || len(questions) == 0 {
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
		return nil
	})
	if err != nil {
		return err
	}
	if effects != nil {
		PublishTaskChatEffects(factoryModel, order, effects)
	}
	return nil
}
