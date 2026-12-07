package factories

import (
	"context"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func UpdateWorkOrderRelationship(ctx context.Context, organizationID string, req *pb.UpdateWorkOrderRelationshipRequest) (*pb.UpdateWorkOrderRelationshipResponse, error) {
	const failure = "failed to update task relationship"
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.FactoryId)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	order, err := findWorkOrder(db, factory, req.OrderId)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	related, err := findWorkOrder(db, factory, req.RelatedOrderId)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	if err = factory.UpdateWorkOrderRelationship(db, order.ID, related.ID, req.Relationship, req.Remove); err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	publishRelationshipUpdates(factory.ID, order.ID, related.ID)
	links, err := factory.WorkOrderRelationships(db, order.ID)
	if err != nil {
		return nil, factoryErrorToStatus(err, failure)
	}
	return &pb.UpdateWorkOrderRelationshipResponse{Relationships: serializeWorkOrderRelationships(factory, links)}, nil
}

func publishRelationshipUpdates(factoryID uuid.UUID, orderIDs ...uuid.UUID) {
	for _, id := range orderIDs {
		if err := messages.PublishFactoryWorkOrderUpdated(factoryID.String(), id.String(), factoryevents.EventTypeOrderUpdated); err != nil {
			log.WithError(err).Warnf("Failed to publish relationship update for task %s", id)
		}
	}
}

func serializeWorkOrderRelationships(f *models.Factory, relationships *models.WorkOrderRelationships) *pb.WorkOrderRelationships {
	ref := func(o models.WorkOrderRelationshipRef) *pb.WorkOrderRelationshipRef {
		return &pb.WorkOrderRelationshipRef{
			Id:     o.ID.String(),
			Number: o.Number,
			Key:    f.WorkOrderKey(o.Number),
			Title:  o.Title,
			State:  serializeWorkOrderState(o.State),
			Result: serializeWorkOrderResult(o.Result),
		}
	}
	list := func(orders []models.WorkOrderRelationshipRef) []*pb.WorkOrderRelationshipRef {
		refs := make([]*pb.WorkOrderRelationshipRef, 0, len(orders))
		for _, o := range orders {
			refs = append(refs, ref(o))
		}
		return refs
	}
	out := &pb.WorkOrderRelationships{
		Children:  list(relationships.Children),
		BlockedBy: list(relationships.BlockedBy),
		Blocking:  list(relationships.Blocking),
	}
	if relationships.Parent != nil {
		out.Parent = ref(*relationships.Parent)
	}
	return out
}

func relationshipSummary(relationships *models.WorkOrderRelationships) *pb.WorkOrderRelationshipSummary {
	if len(relationships.Children) == 0 && len(relationships.BlockedBy) == 0 {
		return nil
	}
	s := &pb.WorkOrderRelationshipSummary{SubtaskCount: uint32(len(relationships.Children))}
	for _, child := range relationships.Children {
		if child.Result == models.FactoryWorkOrderResultCompleted {
			s.CompletedSubtaskCount++
		}
	}
	for _, blocker := range relationships.BlockedBy {
		if blocker.Result != models.FactoryWorkOrderResultCompleted {
			s.OpenBlockerCount++
		}
	}
	return s
}
