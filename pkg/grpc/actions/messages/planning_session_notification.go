package messages

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

var publishWorkOrderNotification = func(message FactoryWorkOrderNotificationMessage) error {
	return message.Publish()
}

func SetWorkOrderNotificationPublisherForTest(fn func(FactoryWorkOrderNotificationMessage) error) func() {
	previous := publishWorkOrderNotification
	publishWorkOrderNotification = fn
	return func() { publishWorkOrderNotification = previous }
}

var publishFactoryWorkOrderUpdated = PublishFactoryWorkOrderUpdated

func SetFactoryWorkOrderUpdatedPublisherForTest(fn func(factoryID, orderID, reason string) error) func() {
	previous := publishFactoryWorkOrderUpdated
	publishFactoryWorkOrderUpdated = fn
	return func() { publishFactoryWorkOrderUpdated = previous }
}

// PublishPlanningBoardStatus tells open lines boards to reload the work
// order list. The list carries the working flag and the question flag.
func PublishPlanningBoardStatus(session *models.FactoryPlanningSession) {
	if session == nil || !session.IsAnalysisSession() || session.DraftWorkOrderID == nil || *session.DraftWorkOrderID == uuid.Nil {
		return
	}
	reason := factory.EventTypeOrderUpdated
	if len(session.CurrentSurvey().Questions) > 0 {
		reason = factory.EventTypeOrderAgentQuestion
	}
	if err := publishFactoryWorkOrderUpdated(session.FactoryID.String(), session.DraftWorkOrderID.String(), reason); err != nil {
		log.WithError(err).Warnf("Failed to publish planning board status for session %s", session.ID)
	}
}

// PublishPlanningBoardStatusForRun refreshes planning state after committed
// runner task changes, including the first queued task and its admission.
func PublishPlanningBoardStatusForRun(tx *gorm.DB, runID uuid.UUID) {
	if runID == uuid.Nil {
		return
	}
	session, err := models.FindPlanningSessionByRun(tx, runID)
	if errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return
	}
	if err != nil {
		log.WithError(err).Warnf("Failed to find planning session for run %s", runID)
		return
	}
	PublishPlanningBoardStatus(session)
}

// PublishPlanningBoardStatusForTask refreshes only the planning task that changed.
// Starting an existing reservation does not change organization capacity.
func PublishPlanningBoardStatusForTask(tx *gorm.DB, task *models.RunnerTask) {
	execution, err := task.FindExecution(tx)
	if err == nil {
		PublishPlanningBoardStatusForRun(tx, execution.RunID)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		log.WithError(err).Warnf("Failed to find execution for runner task %s", task.ID)
	}
}

// PublishPlanningRunnerStatus refreshes a task after reservation or capacity
// release, and sends one list refresh per factory with queued planning tasks.
func PublishPlanningRunnerStatus(tx *gorm.DB, task *models.RunnerTask) {
	PublishPlanningBoardStatusForTask(tx, task)
	factoryIDs, err := models.ListQueuedRunnerPlanningFactoryIDs(tx, task.OrganizationID)
	if err != nil {
		log.WithError(err).Warnf("Failed to find queued planning factories for organization %s", task.OrganizationID)
		return
	}
	for _, factoryID := range factoryIDs {
		if err := publishFactoryWorkOrderUpdated(factoryID.String(), "", "runner_capacity"); err != nil {
			log.WithError(err).Warnf("Failed to publish runner capacity status for factory %s", factoryID)
		}
	}
}

func PublishTaskChatAgentQuestion(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID, questions []models.TaskChatQuestionInput) {
	if order == nil || len(questions) == 0 {
		return
	}
	prompt := strings.TrimSpace(questions[0].Prompt)
	if prompt == "" {
		return
	}
	message := FactoryWorkOrderNotificationMessage{
		OrganizationID: order.OrganizationID.String(),
		FactoryID:      order.FactoryID.String(),
		OrderID:        order.ID.String(),
		EventType:      factory.EventTypeOrderAgentQuestion,
		QuestionPrompt: prompt,
		ActorName:      "Task chat",
	}
	message.SessionStarterUserID = taskChatNotificationActor(tx, order, runID)
	if err := publishWorkOrderNotification(message); err != nil {
		log.WithError(err).Warnf("Failed to publish agent question notification for task %s", order.ID)
	}
}

func PublishTaskChatPlanReady(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID) {
	if order == nil {
		return
	}
	message := FactoryWorkOrderNotificationMessage{
		OrganizationID: order.OrganizationID.String(),
		FactoryID:      order.FactoryID.String(),
		OrderID:        order.ID.String(),
		EventType:      factory.EventTypeOrderPlanReady,
		ActorName:      "Task chat",
	}
	message.SessionStarterUserID = taskChatNotificationActor(tx, order, runID)
	if err := publishWorkOrderNotification(message); err != nil {
		log.WithError(err).Warnf("Failed to publish plan-ready notification for task %s", order.ID)
	}
}

// taskChatNotificationActor is the user who started this run from the chat.
// A line-started Planning run has no acting user, so the first assignee is used.
func taskChatNotificationActor(tx *gorm.DB, order *models.FactoryWorkOrder, runID uuid.UUID) string {
	if tx != nil && runID != uuid.Nil {
		request, err := models.FindTaskChatRunRequestByRun(tx, runID)
		if err == nil && request != nil && request.ActingUserID != nil {
			return request.ActingUserID.String()
		}
	}
	if tx == nil || order == nil {
		return ""
	}
	assignees, err := order.ListAssignees(tx)
	if err != nil || len(assignees) == 0 {
		return ""
	}
	return assignees[0].UserID.String()
}

func PublishPlanningAgentQuestion(session *models.FactoryPlanningSession) {
	message, ok := planningAgentQuestionMessage(session)
	if !ok {
		return
	}
	if err := publishWorkOrderNotification(message); err != nil {
		log.WithError(err).Warnf("Failed to publish agent question notification for session %s", session.ID)
	}
}

func PublishPlanningPlanReady(tx *gorm.DB, session *models.FactoryPlanningSession) {
	publishPlanningPlanReady(tx, session)
}

func HasPlanningReadyPlan(tx *gorm.DB, session *models.FactoryPlanningSession) bool {
	artifact, ok, err := planningReadyPlanArtifact(tx, session)
	if err != nil || !ok {
		return false
	}
	if session.CanvasRunID == nil || *session.CanvasRunID == uuid.Nil {
		return true
	}
	runID, ok := planningSpecArtifactRunID(artifact)
	return ok && runID == *session.CanvasRunID
}

func publishPlanningPlanReady(tx *gorm.DB, session *models.FactoryPlanningSession) {
	message, ok, err := planningPlanReadyMessage(tx, session)
	if err != nil {
		log.WithError(err).Warnf("Failed to build plan-ready notification for session %s", session.ID)
		return
	}
	if !ok {
		return
	}
	if err := publishWorkOrderNotification(message); err != nil {
		log.WithError(err).Warnf("Failed to publish plan-ready notification for session %s", session.ID)
	}
}

func planningAgentQuestionMessage(session *models.FactoryPlanningSession) (FactoryWorkOrderNotificationMessage, bool) {
	orderID, ok := planningSessionTaskID(session)
	if !ok {
		return FactoryWorkOrderNotificationMessage{}, false
	}
	return planningSessionNotificationMessage(session, orderID, factory.EventTypeOrderAgentQuestion, planningAgentQuestionDetail(session)), true
}

func planningPlanReadyMessage(tx *gorm.DB, session *models.FactoryPlanningSession) (FactoryWorkOrderNotificationMessage, bool, error) {
	orderID, ok := planningSessionTaskID(session)
	if !ok {
		return FactoryWorkOrderNotificationMessage{}, false, nil
	}
	_, ok, err := planningReadyPlanArtifact(tx, session)
	if err != nil {
		return FactoryWorkOrderNotificationMessage{}, false, err
	}
	if !ok {
		return FactoryWorkOrderNotificationMessage{}, false, nil
	}
	return planningSessionNotificationMessage(session, orderID, factory.EventTypeOrderPlanReady, ""), true, nil
}

func planningReadyPlanArtifact(
	tx *gorm.DB,
	session *models.FactoryPlanningSession,
) (*models.FactoryWorkOrderArtifact, bool, error) {
	orderID, ok := planningSessionTaskID(session)
	if !ok {
		return nil, false, nil
	}
	order, err := models.FindPlanningWorkOrder(tx, session.OrganizationID, session.FactoryID, orderID)
	if err != nil {
		if errors.Is(err, models.ErrFactoryWorkOrderNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	artifact, err := order.FindArtifactByKey(tx, planningSpecArtifactKey(orderID))
	if err != nil {
		if errors.Is(err, models.ErrFactoryWorkOrderArtifactNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return artifact, true, nil
}

func planningSpecArtifactRunID(artifact *models.FactoryWorkOrderArtifact) (uuid.UUID, bool) {
	var data map[string]any
	if err := json.Unmarshal(artifact.Data, &data); err != nil {
		return uuid.Nil, false
	}
	raw, _ := data[models.PlanningSpecArtifactCanvasRunID].(string)
	runID, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, false
	}
	return runID, true
}

func planningSessionNotificationMessage(
	session *models.FactoryPlanningSession,
	orderID uuid.UUID,
	eventType string,
	questionPrompt string,
) FactoryWorkOrderNotificationMessage {
	message := FactoryWorkOrderNotificationMessage{
		OrganizationID: session.OrganizationID.String(),
		FactoryID:      session.FactoryID.String(),
		OrderID:        orderID.String(),
		EventType:      eventType,
		QuestionPrompt: questionPrompt,
	}
	if session.CreatedByUserID != nil {
		message.SessionStarterUserID = session.CreatedByUserID.String()
	}
	return message
}

func planningSessionTaskID(session *models.FactoryPlanningSession) (uuid.UUID, bool) {
	if session.DraftWorkOrderID != nil && *session.DraftWorkOrderID != uuid.Nil {
		return *session.DraftWorkOrderID, true
	}
	if session.WaitWorkOrderID != nil && *session.WaitWorkOrderID != uuid.Nil {
		return *session.WaitWorkOrderID, true
	}
	return uuid.Nil, false
}

func planningAgentQuestionDetail(session *models.FactoryPlanningSession) string {
	survey := session.CurrentSurvey()
	if len(survey.Questions) > 0 {
		return strings.TrimSpace(survey.Questions[0].Prompt)
	}
	return strings.TrimSpace(session.WaitText)
}

func planningSpecArtifactKey(orderID uuid.UUID) string {
	return models.PlanningSpecArtifactKey + ":" + orderID.String()
}

// PublishRunnerTaskRejections sends committed admission failures: one status
// refresh per failed task and one ChatGPT connection refresh per organization.
func PublishRunnerTaskRejections(tx *gorm.DB, result models.RunnerTaskReservationResult) {
	for _, failedTask := range result.FailedTasks {
		PublishPlanningRunnerStatus(tx, failedTask)
	}
	published := map[uuid.UUID]bool{}
	for _, connection := range result.LoginConnections {
		if published[connection.OrganizationID] {
			continue
		}
		if err := PublishOrganizationCodexConnectionUpdated(tx, connection.OrganizationID); err != nil {
			log.WithError(err).Warn("Failed to publish ChatGPT connection change")
		}
		published[connection.OrganizationID] = true
	}
}
