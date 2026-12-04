package messages

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

// PublishFactoryRunFailure sends task notifications for a newly committed failed run.
func PublishFactoryRunFailure(db *gorm.DB, run *models.CanvasRun) {
	if run.Result != models.CanvasRunResultFailed {
		return
	}
	logger := log.WithField("run_id", run.ID)
	if run.ParentRunID != nil {
		visible, err := models.FactoryRunForNotification(db, run.ID)
		if err != nil {
			logger.WithError(err).Warn("Failed to resolve the visible invocation")
			return
		}
		if visible == nil || visible.ID != run.ID {
			return
		}
	}

	canvas, err := models.FindUnscopedCanvasInTransaction(db, run.WorkflowID)
	if err != nil {
		logger.WithError(err).Warn("Failed to load the automation for a run failure notification")
		return
	}
	orders, err := runFailureWorkOrders(db, canvas, run)
	if err != nil {
		logger.WithError(err).Warn("Failed to resolve tasks for a run failure notification")
		return
	}
	name := canvas.Name
	if run.FactoryContext != nil && run.FactoryContext.Data().AutomationName != "" {
		name = run.FactoryContext.Data().AutomationName
	}
	for _, order := range orders {
		if order.IsArchived() || order.OrganizationID != canvas.OrganizationID {
			continue
		}
		message := FactoryWorkOrderNotificationMessage{
			OrganizationID: order.OrganizationID.String(),
			FactoryID:      order.FactoryID.String(),
			OrderID:        order.ID.String(),
			EventType:      factory.EventTypeOrderRunFailed,
			RunID:          run.ID.String(),
			AutomationName: name,
		}
		if err := publishWorkOrderNotification(message); err != nil {
			logger.WithError(err).WithField("work_order_id", order.ID).Warn("Failed to publish run failure notification")
		}
	}
}

func runFailureWorkOrders(db *gorm.DB, canvas *models.Canvas, run *models.CanvasRun) (map[uuid.UUID]models.FactoryWorkOrder, error) {
	attached, err := models.ListWorkOrdersAttachedToRun(db, run.ID)
	if err != nil {
		return nil, fmt.Errorf("load attached tasks: %w", err)
	}
	orders := make(map[uuid.UUID]models.FactoryWorkOrder, len(attached))
	for _, order := range attached {
		orders[order.ID] = order
	}

	labels, err := models.ResolveCanvasRunTasks(db, canvas, []models.CanvasRun{*run})
	if err != nil {
		return nil, err
	}
	orderIDs := []uuid.UUID{labels[run.ID].ID}
	if run.FactoryContext != nil {
		if id, err := uuid.Parse(run.FactoryContext.Data().WorkOrderID); err == nil {
			orderIDs = append(orderIDs, id)
		}
	}
	session, err := models.FindPlanningSessionByRun(db, run.ID)
	if err != nil && !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return nil, fmt.Errorf("load planning session: %w", err)
	}
	if session != nil {
		if id, ok := planningSessionTaskID(session); ok {
			orderIDs = append(orderIDs, id)
		}
	}
	for _, id := range orderIDs {
		if _, found := orders[id]; found || id == uuid.Nil {
			continue
		}
		order, err := models.FindUnscopedWorkOrder(db, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load task %s: %w", id, err)
		}
		orders[id] = *order
	}
	return orders, nil
}
