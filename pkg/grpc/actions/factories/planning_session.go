package factories

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func FindPlanningSessionByWorkOrder(ctx context.Context, organizationID string, req *pb.FindPlanningSessionByWorkOrderRequest) (*pb.FindPlanningSessionByWorkOrderResponse, error) {
	return findPlanningSessionByWorkOrder(ctx, organizationID, req, true)
}

// ReadPlanningSessionByWorkOrder skips the heartbeat. Stale-session cleanup only
// applies to task creation sessions, not to work order analysis sessions.
func ReadPlanningSessionByWorkOrder(ctx context.Context, organizationID string, req *pb.FindPlanningSessionByWorkOrderRequest) (*pb.FindPlanningSessionByWorkOrderResponse, error) {
	return findPlanningSessionByWorkOrder(ctx, organizationID, req, false)
}

func findPlanningSessionByWorkOrder(ctx context.Context, organizationID string, req *pb.FindPlanningSessionByWorkOrderRequest, recordHeartbeat bool) (*pb.FindPlanningSessionByWorkOrderResponse, error) {
	orgID, factoryID, _, err := planningSessionActor(ctx, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, err
	}
	workOrderID, err := parseOptionalPlanningWorkOrderID(req.GetWorkOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to find planning session")
	}
	if workOrderID == uuid.Nil {
		return nil, factoryErrorToStatus(invalidArgument("work order id is required"), "failed to find planning session")
	}
	db := database.DB(ctx)
	factoryModel, err := models.FindFactory(db, orgID, factoryID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to find planning session")
	}
	session, err := models.FindPlanningSessionByDraftWorkOrder(db, orgID, factoryID, workOrderID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to find planning session")
	}
	if recordHeartbeat && shouldHeartbeatPlanningSession(ctx, session) {
		if err := session.Heartbeat(db); err != nil {
			return nil, factoryErrorToStatus(err, "failed to find planning session")
		}
	}
	serialized, err := serializePlanningSession(db, factoryModel, session)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to find planning session")
	}
	return &pb.FindPlanningSessionByWorkOrderResponse{Session: serialized}, nil
}

func DescribePlanningSession(ctx context.Context, organizationID string, req *pb.DescribePlanningSessionRequest) (*pb.DescribePlanningSessionResponse, error) {
	session, factoryModel, _, err := loadPlanningSession(ctx, organizationID, req.GetFactoryId(), req.GetSessionId())
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	if shouldHeartbeatPlanningSession(ctx, session) {
		if err := session.Heartbeat(db); err != nil {
			return nil, factoryErrorToStatus(err, "failed to describe planning session")
		}
	}
	serialized, err := serializePlanningSession(db, factoryModel, session)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe planning session")
	}
	return &pb.DescribePlanningSessionResponse{Session: serialized}, nil
}

// A read-only support session must not keep the planning session alive.
func shouldHeartbeatPlanningSession(ctx context.Context, session *models.FactoryPlanningSession) bool {
	return session.State != models.PlanningSessionStateEnded && !authentication.IsSupportSessionFromMetadata(ctx)
}

func EndPlanningSession(ctx context.Context, organizationID string, req *pb.EndPlanningSessionRequest) (*pb.EndPlanningSessionResponse, error) {
	session, factoryModel, _, err := loadPlanningSession(ctx, organizationID, req.GetFactoryId(), req.GetSessionId())
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	if err := session.End(db); err != nil {
		return nil, factoryErrorToStatus(err, "failed to end planning session")
	}
	messages.PublishPlanningBoardStatus(session)
	cancelPlanningSessionRun(ctx, db, session)
	serialized, err := serializePlanningSession(db, factoryModel, session)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to end planning session")
	}
	return &pb.EndPlanningSessionResponse{Session: serialized}, nil
}

func SendPlanningSessionMessage(ctx context.Context, organizationID string, req *pb.SendPlanningSessionMessageRequest) (*pb.SendPlanningSessionMessageResponse, error) {
	return sendPlanningSessionMessage(ctx, organizationID, req, "message", nil)
}

func sendPlanningSessionMessage(
	ctx context.Context,
	organizationID string,
	req *pb.SendPlanningSessionMessageRequest,
	interaction string,
	surveyID *string,
) (*pb.SendPlanningSessionMessageResponse, error) {
	session, factoryModel, userID, err := loadPlanningSession(ctx, organizationID, req.GetFactoryId(), req.GetSessionId())
	if err != nil {
		return nil, err
	}
	if err := requireAnalysisPlanningSession(session); err != nil {
		return nil, factoryErrorToStatus(err, "failed to send planning session message")
	}
	db := database.DB(ctx)
	if err := billing.AssertOrganizationPaymentMethod(db, session.OrganizationID); err != nil {
		if errors.Is(err, billing.ErrPaymentMethodRequired) {
			return nil, grpcerrors.FailedPrecondition(err, err.Error())
		}
		return nil, grpcerrors.Internal(err, "Could not verify the payment method.")
	}
	if err := billing.AssertOrganizationPlanAllowsRuns(db, session.OrganizationID); err != nil {
		if errors.Is(err, billing.ErrHostedSubscriptionRequired) {
			return nil, grpcerrors.FailedPrecondition(err, models.SuperPlaneRunnerReadinessMessage(err))
		}
		return nil, grpcerrors.Internal(err, "Could not verify the organization plan.")
	}
	assigned := false
	firstRefinement := false
	var newEvents []models.CanvasEvent
	var messageID uuid.UUID
	if err := db.Transaction(func(tx *gorm.DB) error {
		draft, err := lockAnalysisSessionAndDraft(tx, session)
		if err != nil {
			return err
		}
		if surveyID != nil && (session.SurveyID == nil || session.SurveyID.String() != *surveyID) {
			return grpcerrors.FailedPrecondition(nil, "The survey is no longer open. Read the planning session for current questions.")
		}
		var answeredSurveyID *uuid.UUID
		if interaction == "survey_answer" {
			answeredSurveyID = session.SurveyID
		}
		restartAnalysis := session.NeedsAnalysisRestart(tx)
		if restartAnalysis {
			if err := session.DetachAgentRun(tx); err != nil {
				return err
			}
			if err := session.Reopen(tx); err != nil {
				return err
			}
		}
		if interaction == "survey_answer" {
			messageID, err = session.StoreSurveyAnswer(tx, req.GetText(), userID, answeredSurveyID)
		} else {
			messageID, err = session.StoreUserMessage(tx, req.GetText(), userID)
		}
		if err != nil {
			return err
		}
		firstRefinement = isFirstPlanningUserMessage(tx, session.ID)
		// Taking part in the refinement makes the sender an owner of the draft.
		if assigned, err = draft.AddAssignee(tx, userID, userID); err != nil {
			return err
		}
		if !restartAnalysis {
			return nil
		}
		newEvents, err = restartAnalysisCanvasRun(tx, factoryModel, session)
		if err != nil {
			return err
		}
		if len(newEvents) == 0 {
			return grpcerrors.FailedPrecondition(nil, "SuperPlane could not restart planning. Check the task owner and Backlog automation, then try again.")
		}
		return session.StartAnalysisRewind(tx, newEvents[0].RunID)
	}); err != nil {
		return nil, factoryErrorToStatus(err, "failed to send planning session message")
	}
	for i := range newEvents {
		event := &newEvents[i]
		if err := messages.NewCanvasEventCreatedMessage(event.WorkflowID.String(), session.OrganizationID.String(), event).Publish(); err != nil {
			log.WithError(err).Warnf("failed to publish analysis event %s", event.ID)
		}
	}
	if assigned {
		publishDraftAssigneesUpdated(session)
	}
	messages.PublishPlanningBoardStatus(session)
	if firstRefinement {
		capturePlanningRefinement(ctx, db, factoryModel, session, interaction)
	}
	serialized, err := serializePlanningSession(db, factoryModel, session)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to send planning session message")
	}
	return &pb.SendPlanningSessionMessageResponse{Session: serialized, MessageId: messageID.String()}, nil
}

func isFirstPlanningUserMessage(tx *gorm.DB, sessionID uuid.UUID) bool {
	userMessages, err := models.CountPlanningSessionUserMessages(tx, sessionID)
	if err != nil {
		log.WithError(err).Warn("Skipped factory task refined analytics")
		return false
	}
	return userMessages == 1
}

func capturePlanningRefinement(
	ctx context.Context,
	db *gorm.DB,
	factory *models.Factory,
	session *models.FactoryPlanningSession,
	interaction string,
) {
	if session == nil {
		return
	}

	taskID := uuid.Nil
	if session.DraftWorkOrderID != nil {
		taskID = *session.DraftWorkOrderID
	}
	captureFactoryProductEvent(
		ctx,
		db,
		factory,
		taskID,
		productanalytics.EventFactoryTaskRefined,
		productanalytics.StableEventID(productanalytics.EventFactoryTaskRefined, session.ID.String()),
		productanalytics.Properties{"interaction": interaction},
	)
}

func AnswerPlanningSessionSurvey(ctx context.Context, organizationID string, req *pb.AnswerPlanningSessionSurveyRequest) (*pb.AnswerPlanningSessionSurveyResponse, error) {
	response, err := sendPlanningSessionMessage(ctx, organizationID, &pb.SendPlanningSessionMessageRequest{
		FactoryId: req.GetFactoryId(),
		SessionId: req.GetSessionId(),
		Text:      req.GetText(),
	}, "survey_answer", req.SurveyId)
	if err != nil {
		return nil, err
	}
	return &pb.AnswerPlanningSessionSurveyResponse{Session: response.Session}, nil
}

// publishDraftAssigneesUpdated tells open boards that the draft has a new owner.
func publishDraftAssigneesUpdated(session *models.FactoryPlanningSession) {
	if session.DraftWorkOrderID == nil {
		return
	}
	if err := messages.PublishFactoryWorkOrderUpdated(
		session.FactoryID.String(),
		session.DraftWorkOrderID.String(),
		factoryevents.EventTypeOrderAssigneesUpdated,
	); err != nil {
		log.WithError(err).Warnf("Failed to publish factory work order updated for draft %s", *session.DraftWorkOrderID)
	}
}

// lockAnalysisSessionAndDraft takes the draft lock first, as task transitions do.
func lockAnalysisSessionAndDraft(tx *gorm.DB, session *models.FactoryPlanningSession) (*models.FactoryWorkOrder, error) {
	if session.DraftWorkOrderID == nil {
		return nil, models.ErrFactoryPlanningSessionInvalid
	}
	order, err := models.FindPlanningWorkOrder(tx.Clauses(clause.Locking{Strength: "UPDATE"}), session.OrganizationID, session.FactoryID, *session.DraftWorkOrderID)
	if err != nil {
		return nil, err
	}
	if err := session.LockForUpdate(tx); err != nil {
		return nil, err
	}
	if err := requireAnalysisPlanningSession(session); err != nil {
		return nil, err
	}
	if order.State != models.FactoryWorkOrderStateDraft || session.DraftWorkOrderID == nil || *session.DraftWorkOrderID != order.ID {
		return nil, models.ErrFactoryPlanningSessionInvalid
	}
	return order, nil
}

func restartAnalysisCanvasRun(tx *gorm.DB, factoryModel *models.Factory, session *models.FactoryPlanningSession) ([]models.CanvasEvent, error) {
	if session.DraftWorkOrderID == nil || session.CanvasID == nil {
		return nil, models.ErrFactoryPlanningSessionInvalid
	}
	order, err := factoryModel.FindWorkOrder(tx, *session.DraftWorkOrderID)
	if err != nil {
		return nil, err
	}
	events, err := workersctx.CreateWorkOrderEventsOnCanvas(tx, factoryModel, order, *session.CanvasID)
	if err != nil {
		log.WithError(err).Warnf("failed to restart analysis run for session %s", session.ID)
	}
	return events, err
}

func planningSessionActor(ctx context.Context, organizationID, factoryID string) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, factoryErrorToStatus(err, "failed to load planning session")
	}
	userIDStr, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return uuid.Nil, uuid.Nil, uuid.Nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}
	userID, err := uuid.Parse(userIDStr)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, factoryErrorToStatus(invalidArgument("invalid user id"), "failed to load planning session")
	}
	factory, err := findFactory(database.DB(ctx), orgID, factoryID)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, factoryErrorToStatus(err, "failed to load planning session")
	}
	return orgID, factory.ID, userID, nil
}

func parseSessionID(sessionID string) (uuid.UUID, error) {
	id, err := uuid.Parse(sessionID)
	if err != nil {
		return uuid.Nil, invalidArgument("invalid planning session id")
	}
	return id, nil
}

func parseOptionalPlanningWorkOrderID(workOrderID string) (uuid.UUID, error) {
	raw := strings.TrimSpace(workOrderID)
	if raw == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, invalidArgument("invalid work order id")
	}
	return id, nil
}

func loadPlanningSession(
	ctx context.Context,
	organizationID, factoryID, sessionID string,
) (*models.FactoryPlanningSession, *models.Factory, uuid.UUID, error) {
	orgID, parsedFactoryID, userID, err := planningSessionActor(ctx, organizationID, factoryID)
	if err != nil {
		return nil, nil, uuid.Nil, err
	}
	parsedSessionID, err := parseSessionID(sessionID)
	if err != nil {
		return nil, nil, uuid.Nil, factoryErrorToStatus(err, "failed to load planning session")
	}
	db := database.DB(ctx)
	factoryModel, err := models.FindFactory(db, orgID, parsedFactoryID)
	if err != nil {
		return nil, nil, uuid.Nil, factoryErrorToStatus(err, "failed to load planning session")
	}
	session, err := models.FindPlanningSession(db, orgID, parsedFactoryID, parsedSessionID)
	if err != nil {
		return nil, nil, uuid.Nil, factoryErrorToStatus(err, "failed to load planning session")
	}
	return session, factoryModel, userID, nil
}

func requireAnalysisPlanningSession(session *models.FactoryPlanningSession) error {
	if session == nil || !session.IsAnalysisSession() {
		return models.ErrFactoryPlanningSessionInvalid
	}
	return nil
}

func cancelPlanningSessionRun(ctx context.Context, db *gorm.DB, session *models.FactoryPlanningSession) {
	if session.CanvasID == nil || session.CanvasRunID == nil {
		return
	}
	cancelPlanningSessionRunByID(ctx, db, session.OrganizationID, *session.CanvasID, *session.CanvasRunID)
}

func cancelPlanningSessionRunByID(ctx context.Context, db *gorm.DB, organizationID, canvasID, runID uuid.UUID) {
	canvas, err := models.FindCanvasInTransaction(db, organizationID, canvasID)
	if err != nil {
		log.WithError(err).Warnf("Failed to load planning session canvas %s", canvasID)
		return
	}
	if _, err := canvases.CancelRun(ctx, db, canvas, runID); err != nil {
		log.WithError(err).Warnf("Failed to cancel planning session run %s", runID)
	}
}

func serializePlanningSession(tx *gorm.DB, factoryModel *models.Factory, session *models.FactoryPlanningSession) (*pb.PlanningSession, error) {
	orders, err := session.CreatedOrders(tx)
	if err != nil {
		return nil, err
	}
	created := make([]*pb.PlanningSessionCreatedOrder, 0, len(orders))
	for _, order := range orders {
		created = append(created, &pb.PlanningSessionCreatedOrder{
			Id:          order.ID.String(),
			Key:         factoryModel.WorkOrderKey(order.Number),
			Title:       order.Title,
			Description: order.Description,
			Number:      order.Number,
		})
	}

	messages, err := models.ListPlanningSessionMessages(tx, session.ID)
	if err != nil {
		return nil, err
	}
	messagesOut := make([]*pb.PlanningSessionMessage, 0, len(messages))
	for _, message := range messages {
		messagesOut = append(messagesOut, serializePlanningSessionMessage(message))
	}
	activities, err := models.ListPlanningSessionActivities(tx, session.ID)
	if err != nil {
		return nil, err
	}
	activitiesOut := make([]*pb.PlanningSessionActivity, 0, len(activities))
	for _, activity := range activities {
		activitiesOut = append(activitiesOut, serializePlanningSessionActivity(activity))
	}

	out := &pb.PlanningSession{
		Id:         session.ID.String(),
		FactoryId:  session.FactoryID.String(),
		Repository: session.Repository,
		State:      session.State,
		Messages:   messagesOut,
		Created:    created,
		WaitState:  session.WaitState,
		Kind:       planningSessionKindToProto(session.Kind),
		Activities: activitiesOut,
	}
	if session.CanvasID != nil {
		out.CanvasId = session.CanvasID.String()
	}
	if session.CanvasRunID != nil {
		out.CanvasRunId = session.CanvasRunID.String()
	}
	runtimeBySession, err := planningSessionRuntimes(tx, []*models.FactoryPlanningSession{session})
	if err != nil {
		return nil, err
	}
	runtime := runtimeBySession[session.ID]
	out.ExecutionId = runtime.executionID
	out.RunnerState = runtime.runnerState
	out.BlockedByParallelismLimit = runtime.blockedByParallelismLimit
	out.SelectableModelKey = session.SelectableModelKey
	if draft := session.Draft(); strings.TrimSpace(draft.Title) != "" {
		out.Draft = &pb.PlanningSessionDraft{
			Title:       draft.Title,
			Description: draft.Description,
			WorkOrderId: draft.WorkOrderID,
		}
	}
	if survey := serializePlanningSurvey(session); survey != nil {
		if session.IsAnalysisSession() && session.DraftWorkOrderID != nil {
			order, err := models.FindPlanningWorkOrder(tx, session.OrganizationID, session.FactoryID, *session.DraftWorkOrderID)
			if err != nil && !errors.Is(err, models.ErrFactoryWorkOrderNotFound) {
				return nil, err
			}
			if order == nil || order.State != models.FactoryWorkOrderStateDraft {
				return out, nil
			}
		}
		out.Survey = survey
	}
	return out, nil
}

func serializePlanningSessionSummary(session *models.FactoryPlanningSession, runtime planningSessionRuntime) *pb.PlanningSessionSummary {
	if session == nil {
		return nil
	}
	out := &pb.PlanningSessionSummary{
		Id:                        session.ID.String(),
		State:                     session.State,
		WaitState:                 session.WaitState,
		ExecutionId:               runtime.executionID,
		RunnerState:               runtime.runnerState,
		BlockedByParallelismLimit: runtime.blockedByParallelismLimit,
	}
	out.Survey = serializePlanningSurvey(session)
	return out
}

func serializePlanningSurvey(session *models.FactoryPlanningSession) *pb.PlanningSessionSurvey {
	survey := session.CurrentSurvey()
	if session.SurveyID == nil || len(survey.Questions) == 0 {
		return nil
	}
	return serializeSurvey(*session.SurveyID, survey)
}

func serializeSurvey(id uuid.UUID, survey models.PlanningSessionSurvey) *pb.PlanningSessionSurvey {
	out := &pb.PlanningSessionSurvey{
		Id:        id.String(),
		Questions: planningSessionSurveyQuestions(survey),
	}
	if survey.InReplyToMessageID != nil {
		out.InReplyToMessageId = survey.InReplyToMessageID.String()
	}
	return out
}

func serializePlanningSessionMessage(message models.PlanningSessionMessage) *pb.PlanningSessionMessage {
	out := &pb.PlanningSessionMessage{
		Id:        message.ID.String(),
		Role:      message.Role,
		Text:      message.Text,
		CreatedAt: timestamppb.New(message.CreatedAt),
	}
	if message.UserID != nil {
		out.UserId = message.UserID.String()
	}
	if message.ActivityID != nil {
		out.ActivityId = message.ActivityID.String()
	}
	if message.InReplyToMessageID != nil {
		out.InReplyToMessageId = message.InReplyToMessageID.String()
	}
	return out
}

func serializePlanningSessionActivity(activity models.PlanningSessionActivity) *pb.PlanningSessionActivity {
	snapshot := activity.Snapshot.Data()
	items := make([]*pb.PlanningSessionActivityItem, 0, len(snapshot.Items))
	for _, item := range snapshot.Items {
		outputs := make([]*pb.PlanningSessionActivityOutput, 0, len(item.OutputStreams))
		for _, output := range item.OutputStreams {
			outputs = append(outputs, &pb.PlanningSessionActivityOutput{Stream: output.Stream, Text: output.Text})
		}
		serialized := &pb.PlanningSessionActivityItem{
			Type:           item.Type,
			Id:             item.ID,
			Kind:           item.Kind,
			Text:           item.Text,
			Name:           item.Name,
			Input:          item.Input,
			Output:         item.Output,
			OutputStreams:  outputs,
			Status:         item.Status,
			ProviderStatus: item.ProviderStatus,
			Code:           item.Code,
			DurationMs:     item.DurationMs,
			Signal:         item.Signal,
			Truncated:      item.Truncated,
		}
		if item.StartedAt > 0 {
			serialized.StartedAt = timestamppb.New(time.UnixMilli(item.StartedAt))
		}
		if item.ExitCode != nil {
			exitCode := int32(*item.ExitCode)
			serialized.ExitCode = &exitCode
		}
		items = append(items, serialized)
	}
	out := &pb.PlanningSessionActivity{
		Id:            activity.ID.String(),
		SchemaVersion: int32(activity.SchemaVersion),
		Provider:      activity.Provider,
		Status:        activity.Status,
		LastSequence:  activity.LastSequence,
		StartedAt:     timestamppb.New(activity.StartedAt),
		Items:         items,
		Truncated:     snapshot.Truncated,
		Turn:          int32(snapshot.Turn),
	}
	if activity.CompletedAt != nil {
		out.CompletedAt = timestamppb.New(*activity.CompletedAt)
	}
	return out
}

func planningSessionKindToProto(kind string) pb.PlanningSessionKind {
	switch kind {
	case models.PlanningSessionKindTaskCreation:
		return pb.PlanningSessionKind_PLANNING_SESSION_KIND_TASK_CREATION
	case models.PlanningSessionKindWorkOrderAnalysis:
		return pb.PlanningSessionKind_PLANNING_SESSION_KIND_WORK_ORDER_ANALYSIS
	default:
		return pb.PlanningSessionKind_PLANNING_SESSION_KIND_UNSPECIFIED
	}
}

func planningSessionSurveyQuestions(survey models.PlanningSessionSurvey) []*pb.PlanningSessionSurveyQuestion {
	questions := make([]*pb.PlanningSessionSurveyQuestion, 0, len(survey.Questions))
	for _, question := range survey.Questions {
		questions = append(questions, &pb.PlanningSessionSurveyQuestion{
			Prompt:            question.Prompt,
			Options:           question.Options,
			RecommendedOption: question.RecommendedOption,
		})
	}
	return questions
}

type planningSessionRuntime struct {
	executionID               string
	runnerState               string
	blockedByParallelismLimit bool
}

func planningSessionRuntimes(tx *gorm.DB, sessions []*models.FactoryPlanningSession) (map[uuid.UUID]planningSessionRuntime, error) {
	runtimeBySession := make(map[uuid.UUID]planningSessionRuntime)
	runIDsByCanvas := make(map[uuid.UUID][]uuid.UUID)
	for _, session := range sessions {
		if session == nil || session.CanvasID == nil || session.CanvasRunID == nil {
			continue
		}
		runIDsByCanvas[*session.CanvasID] = append(runIDsByCanvas[*session.CanvasID], *session.CanvasRunID)
	}

	executionByRun := make(map[uuid.UUID]uuid.UUID)
	for canvasID, runIDs := range runIDsByCanvas {
		executions, err := models.ListExecutionsForRunsInTransaction(tx, canvasID, runIDs)
		if err != nil {
			return nil, err
		}
		for i := range executions {
			execution := executions[i]
			if isPlanningSessionAgentNode(execution.NodeID) {
				executionByRun[execution.RunID] = execution.ID
			}
		}
	}

	executionIDs := make([]uuid.UUID, 0, len(executionByRun))
	for _, executionID := range executionByRun {
		executionIDs = append(executionIDs, executionID)
	}
	runnerStatuses, err := models.ListRunnerTaskExecutionStatuses(tx, executionIDs)
	if err != nil {
		return nil, err
	}

	for _, session := range sessions {
		if session == nil || session.CanvasRunID == nil {
			continue
		}
		executionID, ok := executionByRun[*session.CanvasRunID]
		if !ok {
			continue
		}
		runner := runnerStatuses[executionID]
		runtimeBySession[session.ID] = planningSessionRuntime{
			executionID:               executionID.String(),
			runnerState:               runner.State,
			blockedByParallelismLimit: runner.BlockedByParallelismLimit,
		}
	}
	return runtimeBySession, nil
}

func isPlanningSessionAgentNode(nodeID string) bool {
	return nodeID == intakeAnalysisNodeID || nodeID == backlogRefinementNodeID
}
