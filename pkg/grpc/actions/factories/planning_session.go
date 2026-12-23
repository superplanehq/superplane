package factories

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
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

func EndPlanningSession(context.Context, string, *pb.EndPlanningSessionRequest) (*pb.EndPlanningSessionResponse, error) {
	return nil, planningSessionChatRetired()
}

func SendPlanningSessionMessage(context.Context, string, *pb.SendPlanningSessionMessageRequest) (*pb.SendPlanningSessionMessageResponse, error) {
	return nil, planningSessionChatRetired()
}

func planningSessionChatRetired() error {
	return grpcerrors.FailedPrecondition(nil, "Task chat replaced planning sessions.")
}

func AnswerPlanningSessionSurvey(context.Context, string, *pb.AnswerPlanningSessionSurveyRequest) (*pb.AnswerPlanningSessionSurveyResponse, error) {
	return nil, planningSessionChatRetired()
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
	if survey := session.CurrentSurvey(); session.SurveyID != nil && len(survey.Questions) > 0 {
		out.Survey = &pb.PlanningSessionSurvey{
			Id:        session.SurveyID.String(),
			Questions: planningSessionSurveyQuestions(survey),
		}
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
	if survey := session.CurrentSurvey(); session.SurveyID != nil && len(survey.Questions) > 0 {
		out.Survey = &pb.PlanningSessionSurvey{
			Id:        session.SurveyID.String(),
			Questions: planningSessionSurveyQuestions(survey),
		}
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
