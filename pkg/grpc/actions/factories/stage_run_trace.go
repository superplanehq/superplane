package factories

import (
	"cmp"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

type StageRunReadAccess struct {
	Tasks  bool
	Fleets bool
}

func HideStageRunTasks(stage *pb.FactoryStageRun) {
	stage.WorkOrderId = ""
	stage.CreatedTasks = nil
	if stage.TaskOutcome == "created" {
		stage.TaskOutcome = "unknown"
	}
	stage.Run.Task = nil
	for _, attempt := range stage.Run.Executions {
		attempt.ExistingTaskId = ""
	}
}

func stageRunTraceScope(factory *models.Factory) *pb.FactoryStageRunTrace {
	return &pb.FactoryStageRunTrace{OrganizationId: factory.OrganizationID.String(), WorkspaceId: factory.ID.String()}
}

func describeQueuedStageRun(db *gorm.DB, factory *models.Factory, item *models.FactoryWorkOrderQueueItem, includeTrace bool, access StageRunReadAccess) (*pb.DescribeFactoryStageRunResponse, error) {
	response := &pb.DescribeFactoryStageRunResponse{QueuedAutomationId: item.AppID.String()}
	if includeTrace {
		response.Trace = stageRunTraceScope(factory)
		response.Trace.QueueItemId = item.ID.String()
		response.Trace.QueuedAt = timestamppb.New(item.CreatedAt)
		if access.Tasks {
			order, err := factory.FindWorkOrder(db, item.WorkOrderID)
			if err == nil {
				response.Trace.TaskIds = []string{order.ID.String()}
			} else if !errors.Is(err, models.ErrFactoryWorkOrderNotFound) {
				return nil, err
			}
		}
	}
	return response, nil
}

func describeRejectedStageRun(db *gorm.DB, factory *models.Factory, execution *models.FactoryWorkOrderExecution, includeTrace bool, access StageRunReadAccess) (*pb.DescribeFactoryStageRunResponse, error) {
	dispatch, err := models.FindWorkOrderLineDispatch(db, execution.LineDispatchID)
	if err != nil {
		return nil, err
	}
	if execution.StepIndex < 0 || execution.StepIndex >= len(dispatch.Steps) {
		return nil, models.ErrFactoryLineStepOutOfRange
	}
	response := &pb.DescribeFactoryStageRunResponse{
		QueuedAutomationId: dispatch.Steps[execution.StepIndex].AppID.String(),
		Run:                &pb.FactoryStageRun{Status: "failed", AutomationName: execution.StepName},
	}
	if includeTrace {
		response.Trace = stageRunTraceScope(factory)
		response.Trace.QueueItemId = execution.ID.String()
		if access.Tasks {
			response.Trace.TaskIds = []string{execution.WorkOrderID.String()}
		}
	}
	return response, nil
}

func traceStageRun(db *gorm.DB, factory *models.Factory, run *models.CanvasRun, stage *pb.FactoryStageRun, access StageRunReadAccess, taskIDs []uuid.UUID) (*pb.FactoryStageRunTrace, error) {
	trace := stageRunTraceScope(factory)
	if access.Tasks {
		for _, id := range taskIDs {
			trace.TaskIds = append(trace.TaskIds, id.String())
		}
		for _, task := range stage.GetCreatedTasks() {
			trace.TaskIds = append(trace.TaskIds, task.GetId())
		}
		slices.Sort(trace.TaskIds)
		trace.TaskIds = slices.Compact(trace.TaskIds)
	}
	executions, err := models.ListExecutionsForRunsInTransaction(db, run.WorkflowID, []uuid.UUID{run.ID})
	if err != nil {
		return nil, err
	}
	refs := stage.GetRun().GetExecutions()
	components := make(map[string]string, len(refs))
	for _, ref := range refs {
		components[ref.Id] = ref.ComponentName
	}
	runnerExecutions := make([]uuid.UUID, 0, len(executions))
	attemptsByID := make(map[uuid.UUID]*pb.FactoryStageRunAttempt, len(executions))
	for _, execution := range executions {
		attempt := &pb.FactoryStageRunAttempt{ExecutionId: execution.ID.String()}
		if execution.CancelledAt != nil {
			attempt.CancelledAt = timestamppb.New(*execution.CancelledAt)
		}
		component := cmp.Or(execution.FrozenComponentName(), components[attempt.ExecutionId])
		if component == "" || runner.IsRunnerComponent(component) {
			if execution.State == models.CanvasNodeExecutionStateFinished {
				runnerExecutions = append(runnerExecutions, execution.ID)
				attemptsByID[execution.ID] = attempt
			}
			if access.Fleets {
				if err := attachAttemptRunnerIDs(db, factory.OrganizationID, execution, attempt); err != nil {
					return nil, err
				}
			}
		}
		trace.Attempts = append(trace.Attempts, attempt)
	}
	outputs, err := models.ListRunnerCompletionOutputs(db, run.WorkflowID, runnerExecutions)
	if err != nil {
		return nil, err
	}
	for _, output := range outputs {
		attempt := attemptsByID[output.ExecutionID]
		attempt.CompletionStatus = output.CompletionStatus
		attempt.FailureMessage = output.FailureMessage
		if output.CreatedAt != nil {
			attempt.FinishedAt = timestamppb.New(*output.CreatedAt)
		}
	}
	return trace, nil
}

func attachAttemptRunnerIDs(db *gorm.DB, organizationID uuid.UUID, execution models.CanvasNodeExecution, attempt *pb.FactoryStageRunAttempt) error {
	ref := runner.BrokerTaskIDFromExecutionMetadata(execution.Metadata.Data())
	if ref == "" {
		var err error
		ref, err = models.FindLatestNodeExecutionKVValueInTransaction(db, execution.ID, "task_id")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	id, err := uuid.Parse(ref)
	if err != nil {
		return nil
	}
	task, err := models.FindRunnerTask(db.Select("id", "organization_id", "fleet_id", "runner_id"), id)
	if errors.Is(err, models.ErrRunnerTaskNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.OrganizationID != organizationID {
		return nil
	}
	attempt.RunnerTaskId = task.ID.String()
	fleet, err := models.FindRunnerFleet(db, task.FleetID)
	if errors.Is(err, models.ErrRunnerFleetNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// The organization runner endpoints only expose runners in its managed fleets.
	if fleet.ScopeType == models.RunnerFleetScopeOrganization && fleet.ScopeID != nil && *fleet.ScopeID == organizationID {
		attempt.FleetId = fleet.Slug
		if task.RunnerID != nil {
			attempt.RunnerId = task.RunnerID.String()
		}
	}
	return nil
}
