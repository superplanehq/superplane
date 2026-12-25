package factories

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

func GetWorkOrderConversation(ctx context.Context, organizationID string, req *pb.GetWorkOrderConversationRequest) (*pb.GetWorkOrderConversationResponse, error) {
	response, err := getWorkOrderConversation(database.DB(ctx), organizationID, req)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to read task conversation")
	}
	return response, nil
}

func getWorkOrderConversation(db *gorm.DB, organizationID string, req *pb.GetWorkOrderConversationRequest) (*pb.GetWorkOrderConversationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	workspace, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, err
	}
	order, err := findWorkOrder(db, workspace, req.GetOrderId())
	if err != nil {
		return nil, err
	}
	if order.IsArchived() {
		return nil, models.ErrFactoryWorkOrderNotFound
	}
	session, err := models.LookupPlanningSessionByDraftWorkOrder(db, orgID, workspace.ID, order.ID)
	if err != nil && !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return nil, err
	}
	response := &pb.GetWorkOrderConversationResponse{}
	if order.State == models.FactoryWorkOrderStateDraft {
		if session != nil {
			response.PlanningSessionId = session.ID.String()
			response.Survey = serializePlanningSurvey(session)
		} else if workspace.PlanningEnabled {
			backlogIDs, err := backlogRefinementCanvases(db, workspace)
			if err != nil {
				return nil, err
			}
			run, err := order.LatestBacklogRefinementRun(db, backlogIDs)
			if err != nil {
				return nil, err
			}
			if run != nil {
				response.AwaitingPlanningSession = run.State == models.CanvasRunStatePending || run.State == models.CanvasRunStateStarted
				response.PlanningStartFailed = run.State == models.CanvasRunStateFinished && run.Result == models.CanvasRunResultFailed
			}
		}
	}
	if req.GetIncludeHistory() {
		response.History, err = workOrderConversationHistory(db, order, session)
		if err != nil {
			return nil, err
		}
	}
	return response, nil
}

func workOrderConversationHistory(db *gorm.DB, order *models.FactoryWorkOrder, session *models.FactoryPlanningSession) ([]*pb.WorkOrderConversationEntry, error) {
	var entries []*pb.WorkOrderConversationEntry
	if session != nil {
		messages, err := session.ListConversation(db)
		if err != nil {
			return nil, err
		}
		for _, message := range messages {
			entry, err := planningConversationEntry(message)
			if err != nil {
				return nil, err
			}
			entries = append(entries, entry)
		}
		// Older open surveys may predate survey history entries.
		if survey := serializePlanningSurvey(session); survey != nil && !hasSurveyEntry(entries, survey.Id) {
			entries = append(entries, &pb.WorkOrderConversationEntry{
				Id: survey.Id, Role: models.PlanningSessionMessageRoleSurvey, Survey: survey,
				CreatedAt: timestamppb.New(session.UpdatedAt), InReplyToMessageId: survey.InReplyToMessageId,
			})
		}
	}
	comments, err := order.ListComments(db)
	if err != nil {
		return nil, err
	}
	for _, comment := range comments {
		entry := &pb.WorkOrderConversationEntry{
			Id: comment.ID.String(), Role: comment.AuthorKind, Text: comment.Body, CreatedAt: timestamppb.New(comment.CreatedAt),
		}
		if comment.AuthorKind == factoryevents.CommentAuthorKindUser && comment.AuthorUserID != nil {
			entry.UserId = comment.AuthorUserID.String()
		}
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].CreatedAt.AsTime().Before(entries[j].CreatedAt.AsTime())
	})
	return entries, nil
}

func hasSurveyEntry(entries []*pb.WorkOrderConversationEntry, surveyID string) bool {
	for _, entry := range entries {
		if entry.GetSurvey().GetId() == surveyID {
			return true
		}
	}
	return false
}

func planningConversationEntry(message models.PlanningSessionMessage) (*pb.WorkOrderConversationEntry, error) {
	serialized := serializePlanningSessionMessage(message)
	entry := &pb.WorkOrderConversationEntry{
		Id: serialized.Id, Role: serialized.Role, Text: serialized.Text, CreatedAt: serialized.CreatedAt,
		UserId: serialized.UserId, InReplyToMessageId: serialized.InReplyToMessageId,
	}
	if message.Role == models.PlanningSessionMessageRoleSurvey {
		var survey models.PlanningSessionSurvey
		if err := json.Unmarshal([]byte(message.Text), &survey); err != nil {
			return nil, err
		}
		entry.Text = ""
		entry.Survey = serializeSurvey(message.ID, survey)
	}
	return entry, nil
}
