package contexts

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type CursorSubscriptionContext struct {
	lease             models.FactoryCursorRunLease
	planningSessionID uuid.UUID
	readOnlyPlanning  bool
	finitePlanning    bool
}

func (c *CursorSubscriptionContext) Reserve(tx *gorm.DB, taskID uuid.UUID, runnerVersion string, authorization json.RawMessage) error {
	// Tool scopes can be derived from the trigger payload. They must agree
	// with the persisted task association used for the Cursor grant.
	if len(authorization) == 0 && c.planningSessionID != uuid.Nil {
		return models.ErrCursorRunIneligible
	}
	if len(authorization) > 0 {
		if c.readOnlyPlanning && !c.finitePlanning {
			return models.ErrCursorRunIneligible
		}
		var scope runner.RunnerScope
		if err := json.Unmarshal(authorization, &scope); err != nil {
			return err
		}
		if scope.RunnerTaskID != taskID || scope.FactoryID != c.lease.FactoryID || scope.NodeExecutionID != c.lease.ExecutionID || !c.matchesScope(scope) {
			return models.ErrCursorRunIneligible
		}
	}
	return models.ReserveCursorRunLease(tx, c.lease, taskID, runnerVersion)
}

func (c *CursorSubscriptionContext) matchesScope(scope runner.RunnerScope) bool {
	if c.planningSessionID != uuid.Nil {
		return scope.Flow == runner.RunnerFlowPlanning && scope.PlanningSessionID == c.planningSessionID &&
			scope.WorkOrderID == uuid.Nil && c.lease.WorkOrderID != uuid.Nil
	}
	if c.finitePlanning && scope.Flow != runner.RunnerFlowTask {
		return false
	}
	switch scope.Flow {
	case runner.RunnerFlowSchedule:
		return scope.WorkOrderID == uuid.Nil && c.lease.WorkOrderID == uuid.Nil
	case runner.RunnerFlowTask, runner.RunnerFlowMergeConfidence:
		return scope.WorkOrderID != uuid.Nil && scope.WorkOrderID == c.lease.WorkOrderID
	default:
		return false
	}
}

func PrepareCursorSubscription(tx *gorm.DB, ctx *core.ExecutionContext, execution *models.CanvasNodeExecution, tasks *RunnerTaskContext) error {
	requested, _ := execution.Configuration.Data()["model"].(string)
	lease, err := models.ResolveCursorRunLease(tx, tasks.organizationID, execution, requested)
	if err != nil {
		return err
	}
	// Planning must stay restricted even if the runner cannot issue a
	// planning token. Never infer ordinary task access from a missing token.
	subscription := &CursorSubscriptionContext{lease: *lease}
	session, err := models.FindPlanningSessionByRun(tx, execution.RunID)
	if err != nil && !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return err
	}
	if session != nil && session.IsAnalysisSession() {
		subscription.planningSessionID = session.ID
	} else {
		subscription.readOnlyPlanning, err = models.IsAnalysisSessionRun(tx, tasks.organizationID, execution.RunID)
		if err != nil {
			return err
		}
		if subscription.readOnlyPlanning {
			subscription.finitePlanning, err = models.IsTaskPlanningRun(tx, lease.WorkOrderID, execution.RunID)
			if err != nil {
				return err
			}
		}
	}
	configuration := maps.Clone(execution.Configuration.Data())
	configuration["model"] = lease.Model
	metadata := map[string]any{}
	maps.Copy(metadata, execution.Metadata.Data())
	metadata[models.CursorFundingOwnerKey] = lease.OwnerUserID.String()
	if err := ctx.Metadata.Set(metadata); err != nil {
		return err
	}
	ctx.Configuration = configuration
	ctx.RunnerPlanningReadOnly = subscription.readOnlyPlanning
	ctx.RunnerFinitePlanning = subscription.finitePlanning
	tasks.cursor = subscription
	ctx.RunnerTasks = tasks
	return nil
}
