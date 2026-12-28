package factories

import (
	"context"
	"database/sql"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

const maxWorkOrderListLimit = models.DefaultFactoryWorkOrderListLimit

func ListWorkOrders(ctx context.Context, organizationID string, req *pb.ListWorkOrdersRequest) (*pb.ListWorkOrdersResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work orders")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work orders")
	}

	if req.GetBeforeId() != "" {
		if _, err := uuid.Parse(req.GetBeforeId()); err != nil {
			return nil, factoryErrorToStatus(invalidArgument("invalid before id"), "failed to list work orders")
		}
	}

	limit := workOrderListLimit(req.GetLimit())
	filters := listWorkOrderFilters(req)
	if req.AssigneeId != nil {
		if req.UserId != nil || req.GetUnassigned() {
			return nil, grpcerrors.InvalidArgument(nil, "assignee_id cannot be combined with user_id or unassigned")
		}
		assigneeID, err := uuid.Parse(req.GetAssigneeId())
		if err != nil {
			return nil, grpcerrors.InvalidArgument(err, "assignee_id must be a UUID")
		}
		filters.AssigneeID = &assigneeID
	}
	filters.LabelNames = req.GetLabelNames()
	for _, raw := range req.GetLabelIds() {
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, grpcerrors.InvalidArgument(err, "invalid label id")
		}
		filters.LabelIDs = append(filters.LabelIDs, id)
	}
	if sourceURL := strings.TrimSpace(req.GetSourceUrl()); sourceURL != "" {
		match, err := workOrderOriginMatch(sourceURL)
		if err != nil {
			return nil, grpcerrors.InvalidArgument(err, "source_url must be an absolute http URL")
		}
		filters.OriginMatch = match
	}
	filters.Limit = limit + 1

	// The board uses rows from this page as evidence of membership in its count.
	var orders []models.FactoryWorkOrder
	var hasNextPage bool
	var totalCount int64
	var dispatches map[uuid.UUID][]models.FactoryWorkOrderLineDispatchRecord
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		orders, err = factory.ListWorkOrders(tx, filters)
		if err != nil {
			return err
		}
		hasNextPage = len(orders) > limit
		if hasNextPage {
			orders = orders[:limit]
		}
		if req.GetBeforeId() == "" && !hasNextPage {
			totalCount = int64(len(orders))
		} else {
			totalCount, err = factory.CountWorkOrders(tx, filters)
			if err != nil {
				return err
			}
		}
		dispatches, err = models.ListWorkOrderLineDispatchesByWorkOrderIDs(tx, workOrderIDs(orders))
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work orders")
	}

	serialized, err := loadAndSerializeWorkOrders(ctx, factory, orders, dispatches)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list work orders")
	}

	return &pb.ListWorkOrdersResponse{
		Orders:      serialized,
		HasNextPage: hasNextPage,
		TotalCount:  uint32(totalCount),
	}, nil
}

func workOrderListLimit(limit uint32) int {
	if limit == 0 || limit > maxWorkOrderListLimit {
		return maxWorkOrderListLimit
	}
	return int(limit)
}
