package factories

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	"gorm.io/gorm"
)

// MaybeAutoStartPlannedWorkOrder starts the workspace auto-start line after a
// Planning run leaves its draft ready. Planning runs in every workspace, so
// this does not depend on the task chat feature.
func MaybeAutoStartPlannedWorkOrder(db *gorm.DB, runID uuid.UUID) error {
	order, err := models.FindRefinementWorkOrder(db, runID)
	if errors.Is(err, models.ErrFactoryWorkOrderNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	run, err := models.FindUnscopedCanvasRun(db, runID)
	if err != nil {
		return err
	}
	if run.State != models.CanvasRunStateFinished || run.Result != models.CanvasRunResultPassed {
		return nil
	}
	factoryModel, err := models.FindFactory(db, order.OrganizationID, order.FactoryID)
	if err != nil {
		return err
	}
	if factoryModel.PlanningAutoStartLineID == nil {
		return nil
	}
	ready, err := models.PlannedWorkOrderReadyForAutoStart(db, factoryModel, order, runID)
	if err != nil || !ready {
		return err
	}
	lineID := *factoryModel.PlanningAutoStartLineID
	line, err := factoryModel.FindLine(db, lineID)
	if err != nil {
		return err
	}
	claimed, err := order.ClaimAutoStart(db, lineID)
	if err != nil || !claimed {
		return err
	}
	// Auto-start is a system action and keeps the draft's owners.
	_, dispatched, err := DispatchWorkOrderOnLine(db, factoryModel, order.ID, line, nil, 0, false, models.FactoryLineStartOptions{})
	if err != nil {
		return err
	}
	captureAutoStartedWorkOrder(db, dispatched)
	return nil
}

func captureAutoStartedWorkOrder(db *gorm.DB, order *models.FactoryWorkOrder) {
	eventID := productanalytics.StableEventID(productanalytics.EventFactoryTaskStarted, order.ID.String(), order.UpdatedAt.UTC().String())
	if dispatch, err := order.FindActiveLineDispatch(db); err == nil {
		eventID = productanalytics.StableEventID(productanalytics.EventFactoryTaskStarted, dispatch.ID.String())
	}
	productanalytics.Capture(productanalytics.Event{
		Name:           productanalytics.EventFactoryTaskStarted,
		EventID:        eventID,
		DistinctID:     productanalytics.SyntheticDistinctID(order.OrganizationID.String(), productanalytics.ActorSystem, "factory"),
		OrganizationID: order.OrganizationID.String(),
		FactoryID:      order.FactoryID.String(),
		TaskID:         order.ID.String(),
		ActorType:      productanalytics.ActorSystem,
		Source:         productanalytics.SourceAutomation,
		Properties:     productanalytics.Properties{"run_kind": "initial"},
	})
}
