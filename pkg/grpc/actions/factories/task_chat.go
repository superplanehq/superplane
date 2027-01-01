package factories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func GetTaskChat(ctx context.Context, organizationID string, req *pb.GetTaskChatRequest) (*pb.GetTaskChatResponse, error) {
	_, factoryModel, order, _, err := loadTaskChatOrder(ctx, organizationID, req.GetFactoryId(), req.GetWorkOrderId())
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	chat, err := models.EnsureTaskChat(db, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task chat")
	}
	if err := expireStaleTaskChatCards(db, factoryModel, order, chat); err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task chat")
	}
	refreshIDs := make([]uuid.UUID, 0, len(req.GetRefreshMessageIds()))
	for _, raw := range req.GetRefreshMessageIds() {
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, grpcerrors.InvalidArgument(err, "Invalid chat message ID.")
		}
		refreshIDs = append(refreshIDs, id)
	}
	body, err := taskChatResponse(db, factoryModel, order, chat, req.GetBeforeSequence(), refreshIDs...)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task chat")
	}
	return &pb.GetTaskChatResponse{Chat: body}, nil
}

// expireStaleTaskChatCards expires a proposed action when its effects changed
// since it was proposed, as a confirm does, or when a later action or question
// replaced it. The chat then does not ask the user to confirm an action that
// no longer applies.
func expireStaleTaskChatCards(db *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat) error {
	stale, err := staleTaskChatCardIDs(db, factoryModel, order, chat.ID)
	if err != nil || len(stale) == 0 {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		// Read the cards again under the lock. A confirm can finish first.
		again, err := staleTaskChatCardIDs(tx, factoryModel, order, chat.ID)
		if err != nil {
			return err
		}
		for _, id := range again {
			var message models.TaskChatMessage
			if err := tx.First(&message, "id = ?", id).Error; err != nil {
				return err
			}
			var card taskChatCard
			if err := json.Unmarshal(message.Data, &card); err != nil {
				continue
			}
			card.State = models.TaskChatActionExpired
			if err := saveTaskChatCard(tx, &message, &card); err != nil {
				return err
			}
		}
		return nil
	})
}

func staleTaskChatCardIDs(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chatID uuid.UUID) ([]uuid.UUID, error) {
	var proposed []models.TaskChatMessage
	if err := tx.Where("chat_id = ? AND kind = ? AND data->>'state' = ?", chatID, models.TaskChatMessageAction, models.TaskChatActionProposed).
		Find(&proposed).Error; err != nil {
		return nil, err
	}
	if len(proposed) == 0 {
		return nil, nil
	}
	latest, err := latestTaskChatCardSequence(tx, chatID)
	if err != nil {
		return nil, err
	}
	stale := []uuid.UUID{}
	for i := range proposed {
		if proposed[i].Sequence < latest {
			stale = append(stale, proposed[i].ID)
			continue
		}
		var card taskChatCard
		if err := json.Unmarshal(proposed[i].Data, &card); err != nil {
			continue
		}
		fresh, err := recomputeTaskChatCard(tx, factoryModel, order, &card)
		switch {
		case err == nil && fresh == card.Fingerprint:
			continue
		case err == nil, errors.Is(err, models.ErrFactoryTaskMoveInvalid), errors.Is(err, gorm.ErrRecordNotFound):
			stale = append(stale, proposed[i].ID)
		}
	}
	return stale, nil
}

func latestTaskChatCardSequence(tx *gorm.DB, chatID uuid.UUID) (int64, error) {
	var latest int64
	err := tx.Model(&models.TaskChatMessage{}).
		Where("chat_id = ? AND kind IN ?", chatID, []string{models.TaskChatMessageAction, models.TaskChatMessageQuestion}).
		Select("COALESCE(MAX(sequence), 0)").Scan(&latest).Error
	return latest, err
}

func SendTaskChatMessage(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.SendTaskChatMessageRequest) (*pb.SendTaskChatMessageResponse, error) {
	orgID, factoryModel, order, userID, err := loadTaskChatOrder(ctx, organizationID, req.GetFactoryId(), req.GetWorkOrderId())
	if err != nil {
		return nil, err
	}
	if err := order.TaskChatDiscussionAllowed(database.DB(ctx)); err != nil {
		return nil, factoryErrorToStatus(err, "failed to send task chat message")
	}
	if req.GetRetryRunId() != "" {
		if req.GetText() != "" || len(req.GetFileIds()) != 0 {
			return nil, grpcerrors.InvalidArgument(nil, "Retry a run without a message or attachments.")
		}
		return retryTaskChatRun(ctx, deps, factoryModel, order, userID, req.GetRetryRunId(), req.GetRetryAttemptId())
	}
	text := strings.TrimSpace(req.GetText())
	if text == "" && len(req.GetFileIds()) == 0 {
		return nil, grpcerrors.InvalidArgument(nil, "Write a message or attach a file.")
	}
	if len(text) > models.TaskChatMessageLimit {
		return nil, grpcerrors.InvalidArgument(nil, "The message is too long.")
	}
	if len(req.GetFileIds()) > models.TaskChatAttachmentLimit {
		return nil, grpcerrors.InvalidArgument(nil, "Too many attachments.")
	}
	db := database.DB(ctx)
	if err := assertTaskChatBilling(db, orgID); err != nil {
		return nil, err
	}
	var effects *TaskChatEffects
	var chat *models.TaskChat
	err = db.Transaction(func(tx *gorm.DB) error {
		toPlanning := planningReadsTaskChat(tx, factoryModel, order)
		if toPlanning {
			// The finalizer locks a run before the chat. Use the same order.
			if _, err := order.LockUnfinishedPlanningRuns(tx); err != nil {
				return err
			}
		}
		var ensureErr error
		chat, ensureErr = models.EnsureTaskChat(tx, order)
		if ensureErr != nil {
			return ensureErr
		}
		message, appendErr := chat.AppendMessage(tx, models.TaskChatMessageInput{
			Kind:         models.TaskChatMessageUser,
			Text:         text,
			AuthorUserID: &userID,
		})
		if appendErr != nil {
			return appendErr
		}
		if err := attachTaskChatFiles(tx, chat, message.ID, orgID, req.GetFileIds()); err != nil {
			return err
		}
		if toPlanning {
			resumed, handled, err := resumePlanningWithMessages(tx, factoryModel, order, chat)
			if err != nil {
				return err
			}
			if handled {
				effects = resumed
				return nil
			}
		}
		events, wakeErr := wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
		if wakeErr != nil {
			return wakeErr
		}
		effects = &TaskChatEffects{Events: events}
		return nil
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to send task chat message")
	}
	PublishTaskChatEffects(factoryModel, order, effects)
	body, err := taskChatResponse(db, factoryModel, order, chat, 0)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to send task chat message")
	}
	return &pb.SendTaskChatMessageResponse{Chat: body}, nil
}

func retryTaskChatRun(ctx context.Context, deps IntakeDependencies, factoryModel *models.Factory, order *models.FactoryWorkOrder, actor uuid.UUID, rawRunID, rawAttemptID string) (*pb.SendTaskChatMessageResponse, error) {
	runID, err := uuid.Parse(rawRunID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "Invalid run.")
	}
	attemptID := uuid.New()
	if rawAttemptID != "" {
		attemptID, err = uuid.Parse(rawAttemptID)
		if err != nil || attemptID == uuid.Nil {
			return nil, grpcerrors.InvalidArgument(err, "Invalid retry attempt ID.")
		}
	}
	requestID := fmt.Sprintf("retry:%s:%s:%s", actor, runID, attemptID)
	db := database.DB(ctx)
	var chat *models.TaskChat
	var effects *TaskChatEffects
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := authorizeTaskChatExecution(ctx, deps, tx, order, order.OrganizationID, actor, true); err != nil {
			return err
		}
		if rawAttemptID != "" {
			var findErr error
			chat, findErr = models.FindTaskChatByWorkOrder(tx, order.ID)
			if findErr == nil {
				if exists, err := taskChatRetryAttemptExists(tx, chat.ID, requestID); exists || err != nil {
					return err
				}
			} else if !errors.Is(findErr, models.ErrTaskChatNotFound) {
				return findErr
			}
		}
		if err := order.LockTaskChatExecution(tx); err != nil {
			return err
		}
		var err error
		chat, err = models.EnsureTaskChat(tx, order)
		if err != nil {
			return err
		}
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		if exists, err := taskChatRetryAttemptExists(tx, chat.ID, requestID); exists || err != nil {
			return err
		}
		run, err := taskChatRunOnOrder(tx, order, nil, runID)
		if err != nil {
			return err
		}
		if run.State != models.CanvasRunStateFinished || run.Result != models.CanvasRunResultFailed {
			return grpcerrors.FailedPrecondition(nil, "Only failed runs can be retried.")
		}
		canvas, err := models.FindCanvasInTransaction(tx, order.OrganizationID, run.WorkflowID)
		if err != nil {
			return err
		}
		if canvas.FactoryID == nil || *canvas.FactoryID != factoryModel.ID ||
			(factoryModel.AssistantCanvasID != nil && *factoryModel.AssistantCanvasID == canvas.ID) {
			return grpcerrors.FailedPrecondition(nil, "This automation can no longer run on the task.")
		}
		message, err := chat.AppendMessage(tx, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageUser, Text: "Run " + canvas.Name + " again.", AuthorUserID: &actor, Delivered: true,
		})
		if err != nil {
			return err
		}
		instructions, revision, err := taskChatRunRetryInput(tx, chat.ID, run)
		if err != nil {
			return err
		}
		_, effects, err = StartTaskChatAutomationFromRunner(ctx, deps, tx, factoryModel, order, RunnerTaskChatStart{
			Automation: canvas.ID.String(), CanvasID: canvas.ID, Instructions: instructions, Revision: revision,
			RequestID: requestID, OriginID: message.ID, Actor: actor, Intent: models.TaskChatActionIntentExplicit,
		})
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to retry task chat run")
	}
	PublishTaskChatEffects(factoryModel, order, effects)
	body, err := taskChatResponse(db, factoryModel, order, chat, 0)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task chat")
	}
	return &pb.SendTaskChatMessageResponse{Chat: body}, nil
}

// taskChatRunRetryInput returns the instructions and revision that started
// the run from the chat. A run the chat did not start has neither.
func taskChatRunRetryInput(tx *gorm.DB, chatID uuid.UUID, run *models.CanvasRun) (string, datatypes.JSON, error) {
	if run.FactoryContext != nil {
		if input := run.FactoryContext.Data().TaskChatInput; input != nil {
			return input.Instructions, input.Revision, nil
		}
	}
	runID := run.ID
	var request models.TaskChatRunRequest
	result := tx.Where("chat_id = ? AND run_id = ?", chatID, runID).Order("created_at DESC").Limit(1).Find(&request)
	if result.Error != nil {
		return "", nil, result.Error
	}
	if result.RowsAffected > 0 {
		return request.Instructions, request.Revision, nil
	}
	var message models.TaskChatMessage
	result = tx.Where("chat_id = ? AND kind = ? AND data->>'type' = ? AND data->>'run_id' = ?", chatID, models.TaskChatMessageAction, models.TaskChatActionStartAutomation, runID.String()).
		Order("sequence DESC").Limit(1).Find(&message)
	if result.Error != nil || result.RowsAffected == 0 {
		return "", nil, result.Error
	}
	var card taskChatCard
	if err := json.Unmarshal(message.Data, &card); err != nil {
		return "", nil, err
	}
	return card.Instructions, nil, nil
}

func taskChatRetryAttemptExists(tx *gorm.DB, chatID uuid.UUID, requestID string) (bool, error) {
	var request models.TaskChatRunRequest
	result := tx.Select("id").Where("chat_id = ? AND request_id = ?", chatID, requestID).Limit(1).Find(&request)
	return result.RowsAffected > 0, result.Error
}

func AnswerTaskChatQuestion(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.AnswerTaskChatQuestionRequest) (*pb.AnswerTaskChatQuestionResponse, error) {
	orgID, factoryModel, order, userID, err := loadTaskChatOrder(ctx, organizationID, req.GetFactoryId(), req.GetWorkOrderId())
	if err != nil {
		return nil, err
	}
	if err := order.TaskChatDiscussionAllowed(database.DB(ctx)); err != nil {
		return nil, factoryErrorToStatus(err, "failed to answer task chat question")
	}
	messageID, err := uuid.Parse(req.GetMessageId())
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "Invalid question.")
	}
	db := database.DB(ctx)
	var effects *TaskChatEffects
	var chat *models.TaskChat
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		chat, err = models.FindTaskChatByWorkOrder(tx, order.ID)
		if err != nil {
			return err
		}
		message, findErr := chat.FindMessage(tx, messageID)
		if findErr != nil {
			return findErr
		}
		questionIndex := int(req.GetQuestionIndex())
		option, optionErr := models.ChosenQuestionOption(message, questionIndex, req.GetOption())
		if optionErr != nil {
			return optionErr
		}
		if models.TaskChatQuestionHasActions(message) {
			if err := order.LockTaskChatExecution(tx); err != nil {
				return err
			}
		}
		// The finalizer locks a run before the chat. Use the same order.
		planningQuestion, err := lockPlanningQuestion(tx, order, message)
		if err != nil {
			return err
		}
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		if option.Action != nil {
			if err := requireTaskChatPermission(ctx, deps, userID, orgID, "work_orders", "update"); err != nil {
				return err
			}
		}
		prompt := models.QuestionPrompt(message, questionIndex)
		answerText := "Question: " + prompt + "\nAnswer: " + option.Label
		closed, err := models.AnswerTaskChatQuestion(tx, message, questionIndex, option.Label, userID)
		if err != nil {
			return err
		}
		var data datatypes.JSON
		if !closed {
			data = datatypes.JSON(`{"hold":true}`)
		}
		if _, err := chat.AppendMessage(tx, models.TaskChatMessageInput{
			Kind: models.TaskChatMessageAnswer, Text: answerText, Data: data,
			AuthorUserID: &userID, SourceID: &message.ID,
		}); err != nil || !closed {
			return err
		}
		if err := models.ReleaseHeldTaskChatAnswers(tx, chat.ID, message.ID); err != nil {
			return err
		}
		selected, err := models.SelectedTaskChatQuestionAction(message)
		if err != nil {
			return err
		}
		if selected == nil && planningQuestion {
			resumed, handled, resumeErr := resumePlanningWithAnswers(tx, factoryModel, order, chat, message, userID)
			if resumeErr != nil {
				return resumeErr
			}
			if handled {
				effects = resumed
				return nil
			}
		}
		if selected == nil {
			woke, wakeErr := wakeTaskChatAssistant(ctx, deps, tx, factoryModel, order, chat)
			if wakeErr != nil && !taskChatBillingBlocked(wakeErr) {
				return wakeErr
			}
			if taskChatBillingBlocked(wakeErr) {
				_, _ = chat.AppendMessage(tx, models.TaskChatMessageInput{
					Kind: models.TaskChatMessageNotice, Text: "The assistant did not start.", Delivered: true,
				})
			}
			effects = &TaskChatEffects{Events: woke}
			return nil
		}
		if err := requireTaskChatPermission(ctx, deps, selected.Actor, orgID, "work_orders", "update"); err != nil {
			return err
		}
		if err := assertTaskChatBilling(tx, orgID); err != nil {
			return err
		}
		if err := tx.Model(&models.TaskChatMessage{}).Where(
			"chat_id = ? AND source_message_id = ? AND kind = ?",
			chat.ID, message.ID, models.TaskChatMessageAnswer,
		).Update("delivered", true).Error; err != nil {
			return err
		}
		answers, err := taskChatCollectedAnswers(tx, chat.ID, message.ID)
		if err != nil {
			return err
		}
		instructions, err := optionRunInstructions(selected.Action.Instructions, answers)
		if err != nil {
			return err
		}
		requestID := fmt.Sprintf("question:%s:%d:%s", message.ID, selected.Index, selected.Label)
		card, startEffects, startErr := prepareTaskChatStart(ctx, deps, tx, factoryModel, order, chat, taskChatStartInput{
			Automation:   selected.Action.Automation,
			Instructions: instructions,
			Revision:     selected.Action.Revision,
			RequestID:    requestID,
			Intent:       models.TaskChatActionIntentExplicit,
			OriginID:     message.ID,
			Actor:        selected.Actor,
			NamedByUser:  true,
		})
		if startErr != nil {
			return startErr
		}
		if _, _, err := storeTaskChatStartCard(tx, chat, card, selected.Actor, requestID); err != nil {
			return err
		}
		effects = startEffects
		return nil
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to answer task chat question")
	}
	PublishTaskChatEffects(factoryModel, order, effects)
	body, err := taskChatResponse(db, factoryModel, order, chat, 0, messageID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to answer task chat question")
	}
	return &pb.AnswerTaskChatQuestionResponse{Chat: body}, nil
}

func taskChatCollectedAnswers(tx *gorm.DB, chatID, questionID uuid.UUID) (string, error) {
	var earlier []models.TaskChatMessage
	if err := tx.Where("chat_id = ? AND source_message_id = ? AND kind = ?", chatID, questionID, models.TaskChatMessageAnswer).
		Order("sequence ASC").Find(&earlier).Error; err != nil {
		return "", err
	}
	lines := make([]string, 0, len(earlier))
	for _, answer := range earlier {
		if text := strings.TrimSpace(answer.Text); text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func ConfirmTaskChatAction(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ConfirmTaskChatActionRequest) (*pb.ConfirmTaskChatActionResponse, error) {
	return decideTaskChatAction(ctx, deps, organizationID, req.GetFactoryId(), req.GetWorkOrderId(), req.GetMessageId(), req.GetChoice(), true)
}

func RejectTaskChatAction(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.RejectTaskChatActionRequest) (*pb.RejectTaskChatActionResponse, error) {
	response, err := decideTaskChatAction(ctx, deps, organizationID, req.GetFactoryId(), req.GetWorkOrderId(), req.GetMessageId(), "", false)
	if err != nil {
		return nil, err
	}
	return &pb.RejectTaskChatActionResponse{Chat: response.Chat}, nil
}

func decideTaskChatAction(ctx context.Context, deps IntakeDependencies, organizationID, factoryID, workOrderID, messageID, choice string, confirm bool) (*pb.ConfirmTaskChatActionResponse, error) {
	orgID, factoryModel, order, userID, err := loadTaskChatOrder(ctx, organizationID, factoryID, workOrderID)
	if err != nil {
		return nil, err
	}
	resource, actionName := "work_orders", "update"
	parsedID, err := uuid.Parse(messageID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, "Invalid action.")
	}
	db := database.DB(ctx)
	var chat *models.TaskChat
	var started *TaskChatEffects
	expiredCard := false
	err = db.Transaction(func(tx *gorm.DB) error {
		if confirm && choice != "cancel" {
			if err := order.LockTaskChatExecution(tx); err != nil {
				return err
			}
			if err := order.LockForUpdate(tx); err != nil {
				return err
			}
		}
		var ensureErr error
		chat, ensureErr = models.EnsureTaskChat(tx, order)
		if ensureErr != nil {
			return ensureErr
		}
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		var message models.TaskChatMessage
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND chat_id = ?", parsedID, chat.ID).
			First(&message).Error; err != nil {
			return err
		}
		var card taskChatCard
		if err := json.Unmarshal(message.Data, &card); err != nil {
			return err
		}
		if card.State != models.TaskChatActionProposed {
			return models.ErrTaskChatActionClosed
		}
		if card.Type == models.TaskChatActionStopRun {
			resource, actionName = "canvases", "update"
		}
		if err := requireTaskChatPermission(ctx, deps, userID, orgID, resource, actionName); err != nil {
			return err
		}
		if !confirm || choice == "cancel" {
			card.State = models.TaskChatActionRejected
			if err := saveTaskChatCard(tx, &message, &card); err != nil {
				return err
			}
			woke, err := noteTaskChatWake(ctx, deps, tx, factoryModel, order, chat, "The action was rejected.")
			if err != nil {
				return err
			}
			started = &TaskChatEffects{Events: woke}
			return nil
		}
		latest, err := latestTaskChatCardSequence(tx, chat.ID)
		if err != nil {
			return err
		}
		stale := message.Sequence < latest
		if !stale {
			if len(card.Choices) > 0 && !slices.Contains(card.Choices, choice) {
				return models.ErrTaskChatChoiceRequired
			}
			fresh, err := recomputeTaskChatCard(tx, factoryModel, order, &card)
			if err != nil {
				return err
			}
			stale = fresh != card.Fingerprint
		}
		if stale {
			card.State = models.TaskChatActionExpired
			if err := saveTaskChatCard(tx, &message, &card); err != nil {
				return err
			}
			expiredCard = true
			return nil
		}
		if card.RequestID != "" {
			request, findErr := findTaskChatRequest(tx, chat.ID, card.RequestID)
			if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
			if findErr == nil && !requestOwnedByCard(request, message.ID) {
				card.State = models.TaskChatActionExpired
				if err := saveTaskChatCard(tx, &message, &card); err != nil {
					return err
				}
				expiredCard = true
				return nil
			}
		}
		if card.Type == models.TaskChatActionStartAutomation && choice != "queue" && choice != "cancel" {
			canvasID, _ := uuid.Parse(firstNonEmpty(card.CanvasID, card.Automation))
			if canvasWritesPullRequest(tx, canvasID) {
				if err := order.LockOpenTaskChatRuns(tx); err != nil {
					return err
				}
				if writerRun, writer := activeExclusivePullRequestRun(tx, order.ID); writer &&
					(!slices.Contains(card.Choices, "queue") || card.RunID != writerRun.String()) {
					card.Choices = []string{"queue", "stop_and_start", "cancel"}
					card.RunID = writerRun.String()
					card.State = models.TaskChatActionProposed
					return saveTaskChatCard(tx, &message, &card)
				}
			}
		}
		if choice == "queue" {
			if writerRun, writer := activeExclusivePullRequestRun(tx, order.ID); writer {
				if err := authorizeTaskChatExecution(ctx, deps, tx, order, orgID, userID, false); err != nil {
					return err
				}
				card.State = models.TaskChatActionQueued
				card.ActingUserID = userID.String()
				card.RunID = writerRun.String()
				if err := rememberTaskChatRequest(tx, chat, card.RequestID, message.ID, &card); err != nil {
					return err
				}
				return saveTaskChatCard(tx, &message, &card)
			}
			choice = "start"
		}
		cancels := card.Type == models.TaskChatActionStopRun || choice == "stop_and_start" || card.SideEffects.CancelsWork()
		if card.Type == models.TaskChatActionStopRun {
			if err := order.TaskChatActionsAllowed(tx); err != nil {
				return err
			}
			if err := authorizeTaskChatChange(ctx, deps, userID, orgID, cancels); err != nil {
				return err
			}
		} else if err := authorizeTaskChatExecution(ctx, deps, tx, order, orgID, userID, cancels); err != nil {
			return err
		}
		effects, queued, err := executeConfirmedCard(ctx, deps, tx, factoryModel, order, chat, &card, &message, userID, choice)
		if err != nil {
			return err
		}
		if queued {
			card.State = models.TaskChatActionQueued
			card.ActingUserID = userID.String()
			if err := saveTaskChatCard(tx, &message, &card); err != nil {
				return err
			}
			started = effects
			return nil
		}
		if card.Type == models.TaskChatActionMoveTask && strings.TrimSpace(card.AutomationName) == "" {
			if preview, previewErr := order.PreviewTaskChatMove(tx, card.Stage); previewErr == nil && preview != nil {
				card.AutomationName = preview.SideEffects.ToStageName
			}
		}
		card.State = models.TaskChatActionRunning
		if card.Type == models.TaskChatActionMoveTask || card.Type == models.TaskChatActionStopRun {
			card.State = models.TaskChatActionDone
		}
		card.ActingUserID = userID.String()
		if err := saveTaskChatCard(tx, &message, &card); err != nil {
			return err
		}
		started = effects
		woke, err := noteTaskChatWake(ctx, deps, tx, factoryModel, order, chat, "The action was confirmed.")
		if err != nil {
			return err
		}
		if started == nil {
			started = &TaskChatEffects{}
		}
		started.Events = append(started.Events, woke...)
		return nil
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update task chat action")
	}
	if expiredCard {
		return nil, factoryErrorToStatus(models.ErrTaskChatActionExpired, "failed to update task chat action")
	}
	PublishTaskChatEffects(factoryModel, order, started)
	body, err := taskChatResponse(db, factoryModel, order, chat, 0, parsedID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update task chat action")
	}
	return &pb.ConfirmTaskChatActionResponse{Chat: body}, nil
}

func StopTaskChatAssistant(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.StopTaskChatAssistantRequest) (*pb.StopTaskChatAssistantResponse, error) {
	orgID, factoryModel, order, userID, err := loadTaskChatOrder(ctx, organizationID, req.GetFactoryId(), req.GetWorkOrderId())
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	var chat *models.TaskChat
	var stopped *TaskChatEffects
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := requireTaskChatPermission(ctx, deps, userID, orgID, "work_orders", "update"); err != nil {
			return err
		}
		var ensureErr error
		chat, ensureErr = models.EnsureTaskChat(tx, order)
		if ensureErr != nil {
			return ensureErr
		}
		if chat.CanvasRunID != nil {
			if err := order.LockOpenTaskChatRuns(tx); err != nil {
				return err
			}
		}
		if err := chat.LockForUpdate(tx); err != nil {
			return err
		}
		if chat.CanvasRunID == nil {
			return chat.DeliverPendingTurns(tx)
		}
		run, findErr := models.FindUnscopedCanvasRun(tx, *chat.CanvasRunID)
		if findErr == nil {
			cancelled, err := run.RequestCancellation(tx, &userID)
			if err != nil {
				return err
			}
			stopped = &TaskChatEffects{Cancellations: []*models.RunCancellationResult{cancelled}}
		}
		if stopped == nil {
			stopped = &TaskChatEffects{}
		}
		stopped.AssistantStopped = true
		if err := tx.Model(chat).Updates(map[string]any{
			"state":         models.TaskChatStateIdle,
			"canvas_run_id": nil,
		}).Error; err != nil {
			return err
		}
		chat.State = models.TaskChatStateIdle
		chat.CanvasRunID = nil
		return chat.DeliverPendingTurns(tx)
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to stop task assistant")
	}
	PublishTaskChatEffects(factoryModel, order, stopped)
	body, err := taskChatResponse(db, factoryModel, order, chat, 0)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to stop task assistant")
	}
	return &pb.StopTaskChatAssistantResponse{Chat: body}, nil
}

func loadTaskChatOrder(ctx context.Context, organizationID, factoryID, workOrderID string) (uuid.UUID, *models.Factory, *models.FactoryWorkOrder, uuid.UUID, error) {
	orgID, parsedFactoryID, userID, err := planningSessionActor(ctx, organizationID, factoryID)
	if err != nil {
		return uuid.Nil, nil, nil, uuid.Nil, err
	}
	_ = parsedFactoryID
	orderID, err := uuid.Parse(workOrderID)
	if err != nil {
		return uuid.Nil, nil, nil, uuid.Nil, grpcerrors.InvalidArgument(err, "Invalid task.")
	}
	db := database.DB(ctx)
	factoryModel, err := findFactory(db, orgID, factoryID)
	if err != nil {
		return uuid.Nil, nil, nil, uuid.Nil, factoryErrorToStatus(err, "failed to load task chat")
	}
	order, err := factoryModel.FindWorkOrder(db, orderID)
	if err != nil {
		return uuid.Nil, nil, nil, uuid.Nil, factoryErrorToStatus(err, "failed to load task chat")
	}
	return orgID, factoryModel, order, userID, nil
}

func authorizeTaskChatExecution(ctx context.Context, deps IntakeDependencies, db *gorm.DB, order *models.FactoryWorkOrder, orgID, actor uuid.UUID, cancels bool) error {
	if err := order.TaskChatActionsAllowed(db); err != nil {
		return err
	}
	if err := authorizeTaskChatChange(ctx, deps, actor, orgID, cancels); err != nil {
		return err
	}
	return assertTaskChatBilling(db, orgID)
}

// authorizeTaskChatChange checks the task permissions and skips billing.
// Confirming a stop card uses this path so a lapsed workspace can still stop a run.
func authorizeTaskChatChange(ctx context.Context, deps IntakeDependencies, actor, orgID uuid.UUID, cancels bool) error {
	if err := requireTaskChatPermission(ctx, deps, actor, orgID, "work_orders", "update"); err != nil {
		return err
	}
	if !cancels {
		return nil
	}
	return requireTaskChatPermission(ctx, deps, actor, orgID, "canvases", "update")
}

func requireTaskChatPermission(ctx context.Context, deps IntakeDependencies, userID, orgID uuid.UUID, resource, action string) error {
	if deps.AuthService == nil {
		return grpcerrors.PermissionDenied(nil, "You cannot do that on this task.")
	}
	allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, userID.String(), orgID.String(), resource, action)
	if err != nil {
		return err
	}
	if !allowed {
		return grpcerrors.PermissionDenied(nil, "You cannot do that on this task.")
	}
	return nil
}

func assertTaskChatBilling(db *gorm.DB, orgID uuid.UUID) error {
	if err := billing.AssertOrganizationPaymentMethod(db, orgID); err != nil {
		if errors.Is(err, billing.ErrPaymentMethodRequired) {
			return grpcerrors.FailedPrecondition(err, err.Error())
		}
		return grpcerrors.Internal(err, "Could not verify the payment method.")
	}
	if err := billing.AssertOrganizationPlanAllowsRuns(db, orgID); err != nil {
		if errors.Is(err, billing.ErrHostedSubscriptionRequired) {
			return grpcerrors.FailedPrecondition(err, models.SuperPlaneRunnerReadinessMessage(err))
		}
		return grpcerrors.Internal(err, "Could not verify the organization plan.")
	}
	return nil
}

func attachTaskChatFiles(tx *gorm.DB, chat *models.TaskChat, messageID, orgID uuid.UUID, fileIDs []string) error {
	for _, raw := range fileIDs {
		fileID, err := uuid.Parse(raw)
		if err != nil {
			return grpcerrors.InvalidArgument(err, "Invalid attachment.")
		}
		file, err := models.FindFile(tx, fileID)
		if err != nil || file.OrganizationID == nil || *file.OrganizationID != orgID {
			return grpcerrors.InvalidArgument(err, "Invalid attachment.")
		}
		if err := chat.AddAttachment(tx, messageID, file.ID, file.Filename, file.ContentType); err != nil {
			return err
		}
	}
	return nil
}

func saveTaskChatCard(tx *gorm.DB, message *models.TaskChatMessage, card *taskChatCard) error {
	encoded, err := json.Marshal(card)
	if err != nil {
		return err
	}
	if err := tx.Model(message).Updates(map[string]any{"data": datatypes.JSON(encoded), "text": card.State}).Error; err != nil {
		return err
	}
	if !terminalTaskChatCardState(card.State) {
		return nil
	}
	return models.SetTaskChatRequestStatus(tx, message.ChatID, card.RequestID, card.State, message.ID)
}

func terminalTaskChatCardState(state string) bool {
	switch state {
	case models.TaskChatActionFailed, models.TaskChatActionRejected, models.TaskChatActionExpired, models.TaskChatActionCancelled:
		return true
	default:
		return false
	}
}

func recomputeTaskChatCard(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, card *taskChatCard) (string, error) {
	if card.Type == models.TaskChatActionMoveTask {
		preview, err := previewTaskChatMove(tx, factoryModel, order, card.Stage)
		if err != nil {
			return "", err
		}
		effects := models.TaskChatSideEffects{}
		if preview != nil {
			effects = preview.SideEffects
		}
		return models.TaskChatSideEffectFingerprint(effects), nil
	}
	if card.Type != models.TaskChatActionStartAutomation || card.CanvasID == "" {
		return card.Fingerprint, nil
	}
	canvasID, err := uuid.Parse(card.CanvasID)
	if err != nil {
		return "", err
	}
	preview, err := order.PreviewTaskChatStart(tx, canvasID)
	if err != nil {
		return "", err
	}
	effects := models.TaskChatSideEffects{}
	if preview != nil {
		effects = preview.SideEffects
	}
	return models.TaskChatSideEffectFingerprint(effects), nil
}

func executeConfirmedCard(
	ctx context.Context,
	deps IntakeDependencies,
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	chat *models.TaskChat,
	card *taskChatCard,
	message *models.TaskChatMessage,
	actor uuid.UUID,
	choice string,
) (*TaskChatEffects, bool, error) {
	switch card.Type {
	case models.TaskChatActionStartAutomation:
		canvasID, err := uuid.Parse(card.CanvasID)
		if err != nil {
			return nil, false, err
		}
		canvas, err := models.FindCanvasInTransaction(tx, factoryModel.OrganizationID, canvasID)
		if err != nil {
			return nil, false, err
		}
		originID, _ := uuid.Parse(card.OriginMessageID)
		writerRun, _ := uuid.Parse(card.RunID)
		started, err := runTaskChatStart(ctx, deps, tx, factoryModel, order, chat, canvas, taskChatStartInput{
			Automation:    card.Automation,
			Instructions:  card.Instructions,
			RequestID:     card.RequestID,
			Intent:        card.Intent,
			OriginID:      originID,
			Actor:         actor,
			NamedByUser:   card.NamedByUser,
			Choice:        choice,
			CardMessageID: message.ID,
		}, writerRun, choice)
		if err != nil {
			return nil, false, err
		}
		if started.queued {
			card.RunID = ""
			return &started.effects, true, nil
		}
		if started.runID != uuid.Nil {
			card.RunID = started.runID.String()
		}
		return &started.effects, false, nil
	case models.TaskChatActionMoveTask:
		effects, err := moveTaskFromChat(tx, factoryModel, order, card.Stage, actor)
		return effects, false, err
	case models.TaskChatActionStopRun:
		runID, err := uuid.Parse(card.RunID)
		if err != nil {
			return nil, false, err
		}
		run, err := models.FindUnscopedCanvasRun(tx, runID)
		if err != nil {
			return nil, false, err
		}
		cancelled, err := run.RequestCancellation(tx, &actor)
		if err != nil {
			return nil, false, err
		}
		if err := models.StopRunningTaskChatAction(tx, run.ID); err != nil {
			return nil, false, err
		}
		return &TaskChatEffects{Cancellations: []*models.RunCancellationResult{cancelled}}, false, nil
	default:
		return nil, false, models.ErrTaskChatActionClosed
	}
}

// PublishTaskChatEffects starts runs and cancellation drains after the
// database transaction commits, then tells the UI to refresh the chat.
func PublishTaskChatEffects(factoryModel *models.Factory, order *models.FactoryWorkOrder, effects *TaskChatEffects) {
	if factoryModel == nil || order == nil {
		return
	}
	reason := "task_chat"
	if effects != nil {
		if effects.AssistantStopped || (factoryModel.AssistantCanvasID != nil && slices.ContainsFunc(effects.Events, func(event models.CanvasEvent) bool {
			return event.WorkflowID == *factoryModel.AssistantCanvasID
		})) {
			reason = "task_chat_assistant"
		}
		workersctx.PublishWorkOrderCreatedEvents(factoryModel.OrganizationID, effects.Events)
		for _, stop := range effects.Cancellations {
			if stop == nil || stop.Run == nil {
				continue
			}
			messages.PublishRunCancellationDrain(stop.Run.WorkflowID, stop.Drain)
			if stop.NewlyCancelling {
				_ = messages.NewCanvasRunMessage(stop.Run.WorkflowID.String(), stop.Run.ID.String()).Publish()
			}
		}
		for _, run := range effects.Runs {
			if run == nil {
				continue
			}
			_ = messages.NewCanvasRunMessage(run.WorkflowID.String(), run.ID.String()).PublishPending()
		}
	}
	if effects != nil {
		publishTaskChatMove(factoryModel, order, effects.move)
	}
	_ = messages.PublishFactoryWorkOrderUpdated(factoryModel.ID.String(), order.ID.String(), reason)
}

func taskChatResponse(db *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, chat *models.TaskChat, beforeSequence int64, refreshIDs ...uuid.UUID) (*pb.TaskChat, error) {
	// Run events are part of the task chat feature. Without it, the Backlog
	// chat shows the conversation only.
	showRuns := models.TaskChatFeatureEnabled(db, order.OrganizationID)
	messages, err := chat.ListVisibleMessagesBeforeSequence(db, beforeSequence, 200, showRuns)
	if err != nil {
		return nil, err
	}
	questions, err := chat.ListMessagesByKind(db, models.TaskChatMessageQuestion)
	if err != nil {
		return nil, err
	}
	refreshed, err := chat.ListCardsByID(db, refreshIDs)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(messages)+len(questions)+len(refreshed))
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	for _, message := range questions {
		ids = append(ids, message.ID)
	}
	for _, message := range refreshed {
		ids = append(ids, message.ID)
	}
	attachments, err := chat.AttachmentsForMessages(db, ids)
	if err != nil {
		return nil, err
	}
	byMessage := map[uuid.UUID][]*pb.TaskChatAttachment{}
	for _, attachment := range attachments {
		byMessage[attachment.MessageID] = append(byMessage[attachment.MessageID], &pb.TaskChatAttachment{
			Id:          attachment.ID.String(),
			FileId:      attachment.FileID.String(),
			Filename:    attachment.Filename,
			ContentType: attachment.ContentType,
		})
	}
	body := &pb.TaskChat{
		Id:             chat.ID.String(),
		WorkOrderId:    chat.WorkOrderID.String(),
		State:          chat.State,
		WaitState:      chat.WaitState,
		ActionsEnabled: order.TaskChatActionsAllowed(db) == nil,
		ReadOnly:       order.TaskChatDiscussionAllowed(db) != nil,
	}
	if chat.CanvasRunID != nil {
		body.CanvasRunId = chat.CanvasRunID.String()
	}
	executionID, err := taskChatAssistantExecution(db, chat)
	if err != nil {
		return nil, err
	}
	if executionID != uuid.Nil {
		body.AssistantCanvasId = chat.CanvasID.String()
		body.AssistantExecutionId = executionID.String()
	}
	for _, message := range messages {
		body.Messages = append(body.Messages, taskChatMessageProto(message, byMessage[message.ID]))
	}
	for _, message := range questions {
		if messageState(message) == models.TaskChatQuestionOpen {
			body.OpenQuestions = append(body.OpenQuestions, taskChatMessageProto(message, byMessage[message.ID]))
		}
	}
	for _, message := range refreshed {
		body.RefreshedMessages = append(body.RefreshedMessages, taskChatMessageProto(message, byMessage[message.ID]))
	}
	_ = factoryModel
	return body, nil
}

// taskChatAssistantExecution finds the latest node execution of the
// assistant run that has a runner task. The run starts one agent at a time,
// so it is the one that works now. It returns uuid.Nil when the assistant does
// not run. The chat polls this, so it reads one id and not the run.
func taskChatAssistantExecution(db *gorm.DB, chat *models.TaskChat) (uuid.UUID, error) {
	if chat.State != models.TaskChatStateRunning || chat.CanvasID == nil || chat.CanvasRunID == nil {
		return uuid.Nil, nil
	}
	var ids []uuid.UUID
	err := db.Table("workflow_node_executions AS execution").
		Select("execution.id").
		Joins("JOIN workflow_node_execution_kvs AS kv ON kv.execution_id = execution.id AND kv.key = ?", "task_id").
		Where("execution.workflow_id = ? AND execution.run_id = ?", *chat.CanvasID, *chat.CanvasRunID).
		Order("execution.created_at DESC").
		Limit(1).
		Pluck("execution.id", &ids).Error
	if err != nil || len(ids) == 0 {
		return uuid.Nil, err
	}
	return ids[0], nil
}

func taskChatMessageProto(message models.TaskChatMessage, attachments []*pb.TaskChatAttachment) *pb.TaskChatMessage {
	item := &pb.TaskChatMessage{
		Id:          message.ID.String(),
		Sequence:    message.Sequence,
		Kind:        message.Kind,
		Text:        message.Text,
		DataJson:    string(message.Data),
		Delivered:   message.Delivered,
		CreatedAt:   timestamppb.New(message.CreatedAt),
		Attachments: attachments,
	}
	if message.AuthorUserID != nil {
		item.AuthorUserId = message.AuthorUserID.String()
	}
	if message.AuthorRunID != nil {
		item.AuthorRunId = message.AuthorRunID.String()
	}
	return item
}

func messageState(message models.TaskChatMessage) string {
	var payload struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(message.Data, &payload)
	return payload.State
}

// optionRunInstructions puts the option's own instructions before the
// user's answers, so the run gets the context the assistant prepared.
func optionRunInstructions(instructions, answers string) (string, error) {
	if len(answers) > models.TaskChatInstructionLimit {
		return "", grpcerrors.InvalidArgument(nil, "The collected answers are too long to start this automation.")
	}
	instructions = strings.TrimSpace(instructions)
	if answers == "" {
		return instructions, nil
	}
	const separator = "\n\n"
	limit := models.TaskChatInstructionLimit - len(answers) - len(separator)
	if limit <= 0 || instructions == "" {
		return answers, nil
	}
	if len(instructions) > limit {
		for limit > 0 && !utf8.RuneStart(instructions[limit]) {
			limit--
		}
		instructions = strings.TrimSpace(instructions[:limit])
	}
	if instructions == "" {
		return answers, nil
	}
	return instructions + separator + answers, nil
}
