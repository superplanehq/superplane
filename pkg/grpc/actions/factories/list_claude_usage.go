package factories

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func ListFactoryClaudeUsage(ctx context.Context, organizationID string, req *pb.ListFactoryClaudeUsageRequest) (*pb.ListFactoryClaudeUsageResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	if _, err := findFactory(db, orgID, req.GetFactoryId()); err != nil {
		return nil, factoryErrorToStatus(err, "failed to load workspace")
	}
	if err := models.CheckClaudeCodeBYOS(db, orgID); err != nil {
		return nil, factoryErrorToStatus(err, "failed to load Claude usage")
	}
	now := time.Now()
	connections, err := models.ListReadyClaudeConnections(db, orgID, now)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load connected Claude members")
	}
	users, err := models.ListHumanUsersInOrganization(db, orgID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load workspace members")
	}
	byOwner := make(map[uuid.UUID]models.FactoryClaudeConnection, len(connections))
	for _, connection := range connections {
		byOwner[connection.OwnerUserID] = connection
	}
	response := &pb.ListFactoryClaudeUsageResponse{}
	var available []string
	for _, user := range users {
		connection, connected := byOwner[user.ID]
		if !connected {
			continue
		}
		member := &pb.ClaudeMemberUsage{UserId: user.ID.String(), DisplayName: user.Name, Email: user.GetEmail()}
		if connection.UsageObservedAt != nil {
			member.ObservedAt = timestamppb.New(*connection.UsageObservedAt)
		}
		for _, window := range connection.UsageWindows {
			member.Windows = append(member.Windows, actions.SerializeClaudeUsageWindow(window))
		}
		available = append(available, actions.ClaudeModelIDs(connection.AvailableModels)...)
		response.Members = append(response.Members, member)
	}
	response.AvailableModels = models.CompactModelIDs(append(models.ClaudeSubscriptionModels(), available...))
	return response, nil
}
