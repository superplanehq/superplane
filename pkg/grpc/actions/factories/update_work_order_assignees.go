package factories

import (
	"context"
	"errors"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func UpdateWorkOrderAssignees(
	ctx context.Context,
	organizationID string,
	req *pb.UpdateWorkOrderAssigneesRequest,
) (*pb.UpdateWorkOrderAssigneesResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}

	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}

	updatedBy, err := uuid.Parse(userID)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid user id"), "failed to update work order assignees")
	}

	tx := database.DB(ctx)
	resolvedFactory, err := findFactory(tx, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}
	factoryID := resolvedFactory.ID

	resolvedOrder, err := findWorkOrder(tx, resolvedFactory, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}
	orderID := resolvedOrder.ID

	assigneeIDs, err := parseAssigneeIDs(tx, orgID, req.GetAssigneeIds())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}

	var planningEvents []models.CanvasEvent
	err = tx.Transaction(func(tx *gorm.DB) error {
		factory, err := models.FindFactory(tx, orgID, factoryID)
		if err != nil {
			return err
		}

		// Lock before reading owners, so an agent assignment that runs at the
		// same time cannot add a second owner.
		if err := models.LockFactoryWorkOrder(tx, orderID); err != nil {
			return err
		}
		order, err := factory.FindWorkOrder(tx, orderID)
		if err != nil {
			return err
		}

		if err := updateInteractiveWorkOrderAssignees(tx, factory, order, assigneeIDs, updatedBy); err != nil {
			return err
		}
		if len(assigneeIDs) != 1 || !factory.OnboardingConfigValue().CodexSubscription {
			return nil
		}
		planningEvents, err = scheduleInitialBacklogRefinement(tx, factory, order)
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}
	workersctx.PublishWorkOrderCreatedEvents(orgID, planningEvents)

	if err := messages.PublishFactoryWorkOrderUpdated(
		factoryID.String(),
		orderID.String(),
		factoryevents.EventTypeOrderAssigneesUpdated,
	); err != nil {
		log.WithError(err).Warnf("Failed to publish factory work order updated for order %s", orderID)
	}

	factory, err := models.FindFactory(tx, orgID, factoryID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}

	order, err := factory.FindWorkOrder(tx, orderID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}

	serialized, err := loadAndSerializeWorkOrder(ctx, factory, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update work order assignees")
	}

	return &pb.UpdateWorkOrderAssigneesResponse{
		Order: serialized,
	}, nil
}

func scheduleInitialBacklogRefinement(tx *gorm.DB, factory *models.Factory, order *models.FactoryWorkOrder) ([]models.CanvasEvent, error) {
	if !factory.PlanningEnabled || order.State != models.FactoryWorkOrderStateDraft || order.PendingHandOff != nil {
		return nil, nil
	}
	_, err := models.LookupPlanningSessionByDraftWorkOrder(tx, factory.OrganizationID, factory.ID, order.ID)
	if err == nil {
		return nil, nil
	}
	if !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return nil, err
	}
	backlogIDs, err := backlogRefinementCanvases(tx, factory)
	if err != nil || len(backlogIDs) != 1 {
		return nil, err
	}
	run, err := order.LatestBacklogRefinementRun(tx, backlogIDs)
	if err != nil || run != nil {
		return nil, err
	}
	return workersctx.CreateWorkOrderEventsOnCanvas(tx, factory, order, backlogIDs[0])
}
