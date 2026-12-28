package factories

import (
	"context"
	"errors"
	"net/url"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

func RetryFactoryStageRun(ctx context.Context, organizationID string, req *pb.RetryFactoryStageRunRequest, authorize func(step bool, canvasID string) error) (*pb.RetryFactoryStageRunResponse, error) {
	const message = "failed to retry workspace run"
	// Target lookup precedes authorization because line steps and standalone runs
	// require different write permissions. Return the same error for both denials and missing targets.
	notFound := grpcerrors.NotFound(gorm.ErrRecordNotFound, "Not found")
	id, err := uuid.Parse(req.GetRunId())
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid run id"), message)
	}
	db, factory, err := stageRunFactory(ctx, organizationID, req.GetFactoryId(), "")
	if err != nil {
		if grpcerrors.Code(err) == codes.NotFound {
			return nil, notFound
		}
		return nil, err
	}
	run, err := findStageRun(db, factory, id, true)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	step, err := models.FindWorkOrderExecutionByRunID(db, id)
	if err != nil && !errors.Is(err, models.ErrFactoryWorkOrderExecutionNotFound) {
		return nil, factoryErrorToStatus(err, message)
	}
	if step != nil && (step.OrganizationID != factory.OrganizationID || step.FactoryID != factory.ID) {
		return nil, notFound
	}
	if err := authorize(step != nil, run.WorkflowID.String()); err != nil {
		switch grpcerrors.Code(err) {
		case codes.NotFound, codes.PermissionDenied:
			return nil, notFound
		default:
			return nil, err
		}
	}
	if err := requireRetryableStageRun(db, factory, run); err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	organization, err := models.FindOrganizationByIDInTransaction(db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	receipt := &pb.RetryFactoryStageRunResponse{RetriedRunId: id.String(), AutomationId: run.WorkflowID.String()}
	if step != nil {
		err = retryFactoryLineStep(ctx, db, factory, step, receipt)
	} else {
		err = retryFactoryRootEvent(db, factory, run, receipt)
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	if receipt.RunId != "" && factory.RouteSegment() != "" {
		receipt.Link = setupWorkspaceURL(organization, factory) + "?" + url.Values{"stageRunExact": {receipt.RunId}}.Encode()
	}
	return receipt, nil
}

func requireRetryableStageRun(db *gorm.DB, factory *models.Factory, run *models.CanvasRun) error {
	_, err := models.FindPlanningSessionByRun(db, run.ID)
	if err == nil {
		return grpcFailedPrecondition("Restart planning from the task to run this planning session again.")
	}
	if !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return err
	}
	planning, err := models.IsAnalysisSessionRun(db, factory.OrganizationID, run.ID)
	if err != nil {
		return err
	}
	if planning {
		return grpcFailedPrecondition("Restart planning from the task to run this planning session again.")
	}
	if run.ParentRunID != nil || run.ParentExecutionID != nil {
		return grpcFailedPrecondition("This is an internal run. Retry an eligible parent run instead.")
	}
	if run.State != models.CanvasRunStateFinished {
		return grpcFailedPrecondition("The run is active. Wait for it to finish before you retry it.")
	}
	return nil
}

func retryFactoryLineStep(ctx context.Context, db *gorm.DB, factory *models.Factory, step *models.FactoryWorkOrderExecution, receipt *pb.RetryFactoryStageRunResponse) error {
	actor, err := codexCallerID(ctx)
	if err != nil {
		return err
	}
	line, err := factory.FindLine(db, step.LineID)
	if err != nil {
		return err
	}
	var result *workOrderLineDispatchResult
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = dispatchWorkOrderOnLineTx(tx, factory, step.WorkOrderID, line, &actor, step.StepIndex, false, models.FactoryLineStartOptions{}, step)
		return err
	})
	var conflict *models.LineStepRetryConflict
	if errors.As(err, &conflict) {
		return grpcFailedPrecondition(conflict.Error())
	}
	if err != nil {
		return err
	}
	result.publish(db, &actor)
	if result.retriedStep.Run != nil {
		receipt.RunId = result.retriedStep.Run.ID.String()
	} else {
		receipt.QueueItemId = result.retriedStep.QueueItem.ID.String()
	}
	return nil
}

func retryFactoryRootEvent(db *gorm.DB, factory *models.Factory, run *models.CanvasRun, receipt *pb.RetryFactoryStageRunResponse) error {
	if err := requireStandaloneRetry(db, factory, run); err != nil {
		return err
	}
	canvas, err := models.FindCanvasInTransaction(db, factory.OrganizationID, run.WorkflowID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return grpcFailedPrecondition("The automation no longer exists.")
	}
	if err != nil {
		return err
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != factory.ID {
		return grpcFailedPrecondition("The automation no longer belongs to this workspace.")
	}
	event, err := run.RootEvent(db)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return grpcFailedPrecondition("The run has no root event to replay.")
	}
	if err != nil {
		return err
	}
	replayed, err := canvases.ReplayTriggerEvent(db, canvas, event)
	if errors.Is(err, canvases.ErrTriggerEventNotReplayable) {
		return grpcFailedPrecondition(err.Error())
	}
	if err != nil {
		return err
	}
	receipt.RunId = replayed.RunID.String()
	return nil
}

func requireStandaloneRetry(db *gorm.DB, factory *models.Factory, run *models.CanvasRun) error {
	const message = "This run started for a task. Use the task action to run the automation again."
	if run.FactoryContext != nil && run.FactoryContext.Data().WorkOrderID != "" {
		return grpcFailedPrecondition(message)
	}
	refinement, err := models.IsWorkOrderRefinementRun(db, run.ID)
	if err != nil {
		return err
	}
	if refinement {
		return grpcFailedPrecondition(message)
	}
	handler, err := models.FindPRFeedbackHandlerByCanvasID(db, run.WorkflowID)
	if err != nil {
		return err
	}
	if handler != nil && handler.Source == models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion {
		return grpcFailedPrecondition("This run started in PR Discussion. Use the pull request to request another run.")
	}
	// Pull request activities belong to an existing task, even when the root event has no task ID.
	_, err = models.FindPullRequestActivityByRunID(db, run.ID)
	if err == nil {
		return grpcFailedPrecondition(message)
	}
	if !errors.Is(err, models.ErrFactoryPullRequestActivityNotFound) {
		return err
	}
	onTask, err := models.IsFactoryStageRunOnTask(db, factory, run)
	if err != nil {
		return err
	}
	if onTask {
		return grpcFailedPrecondition(message)
	}
	return nil
}
