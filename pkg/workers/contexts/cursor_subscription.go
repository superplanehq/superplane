package contexts

import (
	"maps"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type CursorSubscriptionContext struct {
	lease models.FactoryCursorRunLease
}

func (c *CursorSubscriptionContext) Reserve(tx *gorm.DB, taskID uuid.UUID, runnerVersion string) error {
	return models.ReserveCursorRunLease(tx, c.lease, taskID, runnerVersion)
}

func PrepareCursorSubscription(tx *gorm.DB, ctx *core.ExecutionContext, execution *models.CanvasNodeExecution, tasks *RunnerTaskContext) error {
	requested, _ := execution.Configuration.Data()["model"].(string)
	lease, err := models.ResolveCursorRunLease(tx, tasks.organizationID, execution, requested)
	if err != nil {
		return err
	}
	configuration := maps.Clone(execution.Configuration.Data())
	configuration["model"] = lease.Model
	ctx.Configuration = configuration
	tasks.cursor = &CursorSubscriptionContext{lease: *lease}
	ctx.RunnerTasks = tasks
	return nil
}
