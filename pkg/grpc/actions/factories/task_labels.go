package factories

import (
	"context"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func serializeTaskLabels(labels []models.FactoryTaskLabel) []*pb.TaskLabel {
	if labels == nil {
		return nil
	}
	result := make([]*pb.TaskLabel, 0, len(labels))
	for _, label := range labels {
		result = append(result, &pb.TaskLabel{Id: label.ID.String(), Name: label.Name})
	}
	return result
}

func ListTaskLabels(ctx context.Context, organizationID string, req *pb.ListTaskLabelsRequest) (*pb.ListTaskLabelsResponse, error) {
	const failure = "failed to list task labels"
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	db := database.DB(ctx)
	workspace, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	labels, count, err := workspace.ListTaskLabels(db, req.GetSearch(), int(req.GetLimit()), int(req.GetOffset()))
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	return &pb.ListTaskLabelsResponse{Labels: serializeTaskLabels(labels), TotalCount: uint32(count)}, nil
}

func UpdateWorkOrderLabels(ctx context.Context, organizationID string, req *pb.UpdateWorkOrderLabelsRequest) (*pb.UpdateWorkOrderLabelsResponse, error) {
	const failure = "failed to update task labels"
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	user, ok := authentication.GetUserIdFromMetadata(ctx)
	userID, err := uuid.Parse(user)
	if !ok || err != nil {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}
	db := database.DB(ctx)
	workspace, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	order, err := findWorkOrder(db, workspace, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	change, err := order.UpdateLabels(db, req.GetAdd(), req.GetRemove(), models.TaskLabelActor{UserID: userID})
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	if change.Changed() {
		if err := messages.PublishFactoryWorkOrderUpdated(workspace.ID.String(), order.ID.String(), factoryevents.EventTypeOrderLabelsUpdated); err != nil {
			log.WithError(err).Warnf("Failed to publish task labels for order %s", order.ID)
		}
	}
	// Keep the labels and revision from this change even if another writer commits.
	serialized, err := loadAndSerializeWorkOrder(ctx, workspace, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	return &pb.UpdateWorkOrderLabelsResponse{Order: serialized, Added: serializeTaskLabels(change.Added), Removed: serializeTaskLabels(change.Removed)}, nil
}
