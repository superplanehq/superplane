package factories

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/claudeusage"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// claudeUsageClient reads usage from Anthropic. Tests replace it.
var claudeUsageClient = claudeusage.NewClient()

// ListFactoryClaudeUsage lists the connected Claude subscriptions of the
// organization with their usage, and the models they offer. A stale snapshot is
// refreshed first, which only reads usage and never changes a connection.
func ListFactoryClaudeUsage(ctx context.Context, encryptor crypto.Encryptor, organizationID string, req *pb.ListFactoryClaudeUsageRequest) (*pb.ListFactoryClaudeUsageResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	if _, err := findFactory(db, orgID, req.GetFactoryId()); err != nil {
		return nil, factoryErrorToStatus(err, "failed to load workspace")
	}
	now := time.Now()
	connections, err := models.ListReadyClaudeConnections(db, orgID, now)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load connected Claude members")
	}
	claudeusage.RefreshAll(ctx, db, encryptor, claudeUsageClient, connections, now)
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
