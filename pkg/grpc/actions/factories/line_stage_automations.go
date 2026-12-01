package factories

import (
	"errors"

	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// Apply explicit moves before removal so their automations keep their records.
func removeFactoryLineStageAutomations(tx *gorm.DB, factory *models.Factory, line *models.FactoryLine, stages []models.FactoryLineStage) ([]models.FactoryLineStep, []func(), error) {
	deleted, err := line.ListRemovedStageAutomations(tx, stages)
	if err != nil {
		return nil, nil, err
	}
	// Lock all factory lines before deleting canvases or queued dispatches.
	steps, err := line.RemoveDeletedAutomationBindings(tx, stages, deleted)
	if err != nil {
		return nil, nil, err
	}
	var notifications []func()
	for i := range deleted {
		canvas, err := models.LockCanvasForUpdate(tx, factory.OrganizationID, deleted[i].ID)
		if err != nil {
			return nil, nil, err
		}
		if canvas.FactoryID == nil || *canvas.FactoryID != factory.ID {
			return nil, nil, gorm.ErrRecordNotFound
		}
		if _, err := models.FindFactoryIntakeByCanvasID(tx, canvas.ID); err == nil {
			return nil, nil, errFactoryAutomationReserved
		} else if !errors.Is(err, models.ErrFactoryIntakeNotFound) {
			return nil, nil, err
		}
		if canvas.LiveVersionID != nil {
			version, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
			if err != nil {
				return nil, nil, err
			}
			if models.IsBacklogFactoryApp(version.Nodes, version.Edges) {
				return nil, nil, errFactoryAutomationReserved
			}
		}
		if err := models.DeleteFactoryPRFeedbackHandlersByCanvas(tx, canvas.ID); err != nil {
			return nil, nil, err
		}
		cancellations, err := deleteFactoryAutomationCanvas(tx, canvas)
		if err != nil {
			return nil, nil, err
		}
		notifications = append(notifications, func() { publishDeletedAutomation(canvas, cancellations) })
	}
	if err := line.ClearRemovedStageDisplayColumns(tx, stages); err != nil {
		return nil, nil, err
	}
	return steps, notifications, nil
}
