package factories

import (
	"context"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func ListFactoryCursorUsage(ctx context.Context, organizationID string, req *pb.ListFactoryCursorUsageRequest) (*pb.ListFactoryCursorUsageResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	if _, err := findFactory(db, orgID, req.GetFactoryId()); err != nil {
		return nil, factoryErrorToStatus(err, "failed to load workspace")
	}
	members, err := models.ListCursorMemberUsage(db, orgID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load connected Grok Build members")
	}
	response := &pb.ListFactoryCursorUsageResponse{}
	for _, usage := range members {
		member := &pb.CursorMemberUsage{UserId: usage.OwnerUserID.String(), DisplayName: usage.Name, Email: usage.Email}
		if usage.PlanPeriodEnd != nil && usage.UsageObservedAt != nil {
			member.PlanUsedPercent = usage.PlanUsedPercent
			member.GrokModelsUsedPercent = usage.GrokModelsUsedPercent
			member.OtherModelsUsedPercent = usage.OtherModelsUsedPercent
			member.PlanPeriodEnd = timestamppb.New(*usage.PlanPeriodEnd)
			member.ObservedAt = timestamppb.New(*usage.UsageObservedAt)
		}
		response.Members = append(response.Members, member)
	}
	return response, nil
}
