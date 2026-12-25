package models

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

// Capture only information that cleanup can remove. Keep the accounting
// fields separate so the Metrics flag cannot change existing task costs.
func (event *WorkspaceUsageEvent) captureMetricAttribution(tx *gorm.DB) error {
	if event.FactoryID == nil {
		return nil
	}
	enabled, err := OrganizationHasExperimentalFeatures(tx, event.OrganizationID, features.FeatureFactoryMetrics)
	if err != nil || !enabled {
		return err
	}

	// Use the same lookups as Spend, before the run and its links expire.
	var snapshot struct{ AutomationID, TaskID *uuid.UUID }
	err = tx.Raw(`
		SELECT `+spendUsageAutomationSQL+` AS automation_id,
			CASE WHEN @needsTask THEN `+spendRunTaskSQL+` END AS task_id
		FROM workflow_runs r
		CROSS JOIN (SELECT CAST(@org AS uuid) AS organization_id, CAST(@workspace AS uuid) AS factory_id,
			CAST(@execution AS uuid) AS work_order_execution_id) scope
		WHERE r.id = @run`, map[string]any{
		"org": event.OrganizationID, "workspace": *event.FactoryID, "run": event.CanvasRunID,
		"execution": event.WorkOrderExecutionID, "needsTask": event.WorkOrderID == nil,
		"maxDepth": maxFactoryExecutionRunAncestors - 1,
	}).Scan(&snapshot).Error
	if err != nil {
		return fmt.Errorf("read metrics attribution for run %s: %w", event.CanvasRunID, err)
	}
	event.MetricAutomationID, event.MetricTaskID = snapshot.AutomationID, snapshot.TaskID
	return nil
}

func (o *FactoryWorkOrder) captureMetricSource(tx *gorm.DB, app *factory.AppRef) error {
	enabled, err := OrganizationHasExperimentalFeatures(tx, o.OrganizationID, features.FeatureFactoryMetrics)
	if err != nil || !enabled {
		return err
	}

	var source struct{ Name, IntakeSource string }
	err = tx.Table("workflows w").Select("w.name, COALESCE(i.source, '') AS intake_source").
		Joins(`LEFT JOIN factory_intakes i ON i.canvas_id = w.id
			AND i.factory_id = w.factory_id AND i.organization_id = w.organization_id`).
		Where("w.id = ? AND w.factory_id = ? AND w.organization_id = ?", app.ID, o.FactoryID, o.OrganizationID).
		Scan(&source).Error
	if err != nil {
		return fmt.Errorf("read task source for automation %s: %w", app.ID, err)
	}
	app.Name, app.IntakeSource = source.Name, source.IntakeSource
	return nil
}
