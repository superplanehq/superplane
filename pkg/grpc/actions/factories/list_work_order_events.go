package factories

import (
	"context"
	"time"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	defaultWorkOrderEventsLimit = 50
	maxWorkOrderEventsLimit     = 200
)

func ListWorkOrderEvents(ctx context.Context, organizationID string, req *pb.ListWorkOrderEventsRequest, canReadAgentContent bool) (*pb.ListWorkOrderEventsResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order events")
	}

	limit := getWorkOrderEventsLimit(req.GetLimit())
	before := getWorkOrderEventsBefore(req.GetBefore())

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order events")
	}

	order, err := findWorkOrder(db, factory, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order events")
	}

	events, err := order.ListEvents(db, int(limit), before)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order events")
	}

	totalCount, err := order.CountEvents(db)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work order events")
	}

	serialized := make([]*pb.WorkOrderEvent, 0, len(events))
	for _, event := range events {
		entry, err := serializeWorkOrderEvent(event, canReadAgentContent)
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to list work order events")
		}
		serialized = append(serialized, entry)
	}

	return &pb.ListWorkOrderEventsResponse{
		Events:        serialized,
		TotalCount:    uint32(totalCount),
		HasNextPage:   hasWorkOrderEventsNextPage(len(events), int(limit), totalCount),
		LastTimestamp: lastWorkOrderEventTimestamp(events),
	}, nil
}

func serializeWorkOrderEvent(event models.FactoryWorkOrderEvent, canReadAgentContent bool) (*pb.WorkOrderEvent, error) {
	payload, err := event.ReadablePayload(canReadAgentContent)
	if err != nil {
		return nil, err
	}

	s, err := structpb.NewStruct(payload)
	if err != nil {
		return nil, err
	}

	return &pb.WorkOrderEvent{
		Timestamp: timestamppb.New(event.CreatedAt),
		Type:      event.Type,
		Event:     s,
	}, nil
}

func getWorkOrderEventsLimit(limit uint32) uint32 {
	if limit <= 0 {
		return defaultWorkOrderEventsLimit
	}

	if limit > maxWorkOrderEventsLimit {
		return maxWorkOrderEventsLimit
	}

	return limit
}

func getWorkOrderEventsBefore(before *timestamppb.Timestamp) *time.Time {
	if before == nil {
		return nil
	}

	t := before.AsTime()
	return &t
}

func hasWorkOrderEventsNextPage(numResults, limit int, totalCount int64) bool {
	return int64(numResults) >= int64(limit) && int64(numResults) < totalCount
}

func lastWorkOrderEventTimestamp(events []models.FactoryWorkOrderEvent) *timestamppb.Timestamp {
	if len(events) == 0 {
		return nil
	}

	last := events[len(events)-1]
	timestamp := last.CreatedAt
	return timestamppb.New(timestamp)
}
