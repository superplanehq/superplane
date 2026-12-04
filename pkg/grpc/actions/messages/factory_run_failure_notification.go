package messages

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

// EnqueueFactoryRunFailure saves task notifications in the run finish transaction.
func EnqueueFactoryRunFailure(tx *gorm.DB, run *models.CanvasRun) error {
	if run.Result != models.CanvasRunResultFailed || (run.ParentRunID != nil && run.FactoryContext == nil) {
		return nil
	}

	canvas, err := models.FindUnscopedCanvasInTransaction(tx, run.WorkflowID)
	if err != nil {
		return fmt.Errorf("load automation for run failure notification: %w", err)
	}
	orders, err := runFailureWorkOrders(tx, canvas, run)
	if err != nil {
		return fmt.Errorf("resolve tasks for run failure notification: %w", err)
	}
	name := canvas.Name
	if run.FactoryContext != nil && run.FactoryContext.Data().AutomationName != "" {
		name = run.FactoryContext.Data().AutomationName
	}
	notifications := make([]models.FactoryRunFailureNotification, 0, len(orders))
	now := time.Now()
	for _, order := range orders {
		if order.IsArchived() || order.OrganizationID != canvas.OrganizationID {
			continue
		}
		notifications = append(notifications, models.FactoryRunFailureNotification{
			OrganizationID: order.OrganizationID,
			FactoryID:      order.FactoryID,
			WorkOrderID:    order.ID,
			RunID:          run.ID,
			AutomationName: name,
			NextAttemptAt:  now,
		})
	}
	return models.CreateFactoryRunFailureNotifications(tx, notifications)
}

func PublishQueuedFactoryRunFailure(notification *models.FactoryRunFailureNotification) error {
	return publishWorkOrderNotification(FactoryWorkOrderNotificationMessage{
		OrganizationID: notification.OrganizationID.String(),
		FactoryID:      notification.FactoryID.String(),
		OrderID:        notification.WorkOrderID.String(),
		EventType:      factory.EventTypeOrderRunFailed,
		RunID:          notification.RunID.String(),
		AutomationName: notification.AutomationName,
	})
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
