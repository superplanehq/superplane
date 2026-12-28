package factories

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func DispatchWorkOrder(ctx context.Context, organizationID string, req *pb.DispatchWorkOrderRequest) (*pb.DispatchWorkOrderResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to dispatch work order")
	}

	db := database.DB(ctx)
	resolvedFactory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to dispatch work order")
	}

	resolvedOrder, err := findWorkOrder(db, resolvedFactory, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to dispatch work order")
	}
	orderID := resolvedOrder.ID
	hasPriorDispatch, priorErr := resolvedOrder.HasLineDispatch(db)
	runKind := "initial"
	if hasPriorDispatch {
		runKind = "rerun"
	}

	lineName := strings.TrimSpace(req.GetLineName())
	if lineName == "" {
		return nil, factoryErrorToStatus(invalidArgument("line_name is required"), "failed to dispatch work order")
	}

	callerID, err := codexCallerID(ctx)
	if err != nil {
		return nil, err
	}
	actor := &callerID

	line, err := resolvedFactory.FindLineByName(db, lineName)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to dispatch work order")
	}

	factory, order, err := DispatchWorkOrderOnLine(
		db,
		resolvedFactory,
		orderID,
		line,
		actor,
		int(req.GetStartStepIndex()),
		req.GetReplaceActive(),
		models.FactoryLineStartOptions{Model: req.GetModel(), ThinkingLevel: req.GetThinkingLevel(), CursorVariant: req.GetCursorVariant()},
	)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to dispatch work order")
	}
	dispatchID := productanalytics.StableEventID(productanalytics.EventFactoryTaskStarted, order.ID.String(), order.UpdatedAt.UTC().String())
	if dispatch, findErr := order.FindActiveLineDispatch(db); findErr == nil {
		dispatchID = productanalytics.StableEventID(productanalytics.EventFactoryTaskStarted, dispatch.ID.String())
	}
	if priorErr != nil {
		log.WithError(priorErr).Warn("Skipped factory task started analytics")
	} else {
		captureFactoryProductEvent(
			ctx,
			db,
			factory,
			order.ID,
			productanalytics.EventFactoryTaskStarted,
			dispatchID,
			productanalytics.Properties{"run_kind": runKind},
		)
	}

	serialized, err := loadAndSerializeWorkOrder(ctx, factory, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to dispatch work order")
	}

	return &pb.DispatchWorkOrderResponse{
		Order: serialized,
	}, nil
}

type workOrderLineDispatchResult struct {
	factory      *models.Factory
	order        *models.FactoryWorkOrder
	startedSteps []*models.FactoryLineStepResult
	retriedStep  *models.FactoryLineStepResult
	planningStop *models.RunCancellationResult
	fromState    string
	leftColumn   string
	logger       *log.Entry
}

func DispatchWorkOrderOnLine(
	db *gorm.DB,
	factory *models.Factory,
	orderID uuid.UUID,
	line *models.FactoryLine,
	actor *uuid.UUID,
	startIndex int,
	replaceActive bool,
	options models.FactoryLineStartOptions,
) (*models.Factory, *models.FactoryWorkOrder, error) {
	var result *workOrderLineDispatchResult
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = dispatchWorkOrderOnLineTx(tx, factory, orderID, line, actor, startIndex, replaceActive, options, nil)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	result.publish(db, actor)
	startImplementColumnAutomations(db, result.logger, result.factory, result.order, startIndex)
	return result.factory, result.order, nil
}

func (result *workOrderLineDispatchResult) publish(db *gorm.DB, actor *uuid.UUID) {
	if result.planningStop != nil && result.planningStop.Run != nil {
		messages.PublishRunCancellationDrain(result.planningStop.Run.WorkflowID, result.planningStop.Drain)
		if result.planningStop.NewlyCancelling {
			if err := messages.NewCanvasRunMessage(result.planningStop.Run.WorkflowID.String(), result.planningStop.Run.ID.String()).Publish(); err != nil {
				result.logger.WithError(err).Warn("Failed to publish planning run completion")
			}
		}
	}

	publishDispatchedWorkOrder(
		result.logger,
		result.factory.OrganizationID,
		result.factory.ID,
		result.order,
		actor,
		result.fromState,
		result.startedSteps,
	)
	startColumnLeaveAfterDispatch(db, result)
}

func startColumnLeaveAfterDispatch(db *gorm.DB, result *workOrderLineDispatchResult) {
	if result == nil || result.factory == nil || result.order == nil || result.leftColumn == "" {
		return
	}
	next, err := models.WorkOrderBoardColumn(db, result.order)
	if err != nil || next == result.leftColumn {
		if err != nil && result.logger != nil {
			result.logger.WithError(err).Warnf("Failed to read the column for order %s", result.order.ID)
		}
		return
	}
	if err := StartColumnLeaveCustomAutomations(db, result.factory, result.order, result.leftColumn, departureAttemptToken(result)); err != nil && result.logger != nil {
		result.logger.WithError(err).Warnf("Failed to start %s leave automation for order %s", result.leftColumn, result.order.ID)
	}
}

func departureAttemptToken(result *workOrderLineDispatchResult) string {
	if result == nil {
		return ""
	}
	for i := len(result.startedSteps) - 1; i >= 0; i-- {
		step := result.startedSteps[i]
		if step == nil {
			continue
		}
		if step.Execution != nil {
			return step.Execution.ID.String()
		}
		if step.QueueItem != nil {
			return step.QueueItem.ID.String()
		}
	}
	return ""
}

func startImplementColumnAutomations(db *gorm.DB, logger *log.Entry, factory *models.Factory, order *models.FactoryWorkOrder, startIndex int) {
	if startIndex != 0 || db == nil || factory == nil || order == nil {
		return
	}
	if err := StartAutomaticTaskColumnCustomAutomations(db, factory, order, models.CanvasColumnKeyImplement); err != nil && logger != nil {
		logger.WithError(err).Warnf("Failed to start Implement custom automation for order %s", order.ID)
	}
}

func dispatchWorkOrderOnLineTx(
	tx *gorm.DB,
	factory *models.Factory,
	orderID uuid.UUID,
	line *models.FactoryLine,
	actor *uuid.UUID,
	startIndex int,
	replaceActive bool,
	options models.FactoryLineStartOptions,
	source *models.FactoryWorkOrderExecution,
) (*workOrderLineDispatchResult, error) {
	if factory == nil || line == nil || orderID == uuid.Nil {
		return nil, invalidArgument("work order dispatch is incomplete")
	}

	orgID := factory.OrganizationID
	factoryID := factory.ID
	lineID := line.ID

	f, err := models.FindFactory(tx, orgID, factoryID)
	if err != nil {
		return nil, err
	}
	factory = f

	order, err := factory.FindWorkOrder(tx, orderID)
	if err != nil {
		return nil, err
	}
	if err := order.LockForUpdate(tx); err != nil {
		return nil, err
	}
	var retryTarget *models.FactoryWorkOrderLineDispatch
	if source != nil {
		retryTarget, err = order.LockLineStepRetry(tx, source)
		if err != nil {
			return nil, err
		}
	}

	logger := logging.WithWorkOrder(logging.ForFactory(*factory), *order).
		WithField("organization_id", factory.OrganizationID)
	if order.PendingHandOff != nil {
		return nil, grpcFailedPrecondition("Use Start to resume this pending handoff.")
	}
	if !order.IsDispatchable() {
		return nil, models.ErrFactoryWorkOrderNotDispatchable
	}

	planningStop, err := order.CompletePlanningForStart(tx, actor)
	if err != nil {
		return nil, err
	}
	if err := assignWorkOrderStarter(tx, factory, order, actor); err != nil {
		return nil, err
	}
	if err := order.RequireExecutionOwner(tx, false); err != nil {
		return nil, err
	}

	currentLine, err := factory.FindLine(tx, lineID)
	if err != nil {
		return nil, err
	}

	model := strings.TrimSpace(options.Model)
	normalizedThinking, err := runner.NormalizeDispatchThinkingLevel(options.ThinkingLevel)
	if err != nil {
		return nil, invalidArgument(err.Error())
	}
	if factory.SubscriptionProvider() == models.SubscriptionProviderCursor && normalizedThinking == runner.DispatchThinkingDefault {
		normalizedThinking = ""
	}
	validatePlan := func(steps []models.FactoryLineStep, firstStep int, model, thinkingLevel string, saved bool) error {
		if !saved {
			if model != "" {
				allowed, _, err := listLineRunnerModels(tx, orgID, factoryID, currentLine.Name, subscriptionOrderOwnerID(tx, order))
				if err != nil {
					return err
				}
				if !slices.Contains(allowed, model) {
					return invalidArgument("model is not available on this line")
				}
			}
			// A new dispatch starts from the first step in the selected stage.
			stageKey := steps[firstStep].StageKey
			for firstStep > 0 && steps[firstStep-1].StageKey == stageKey {
				firstStep--
			}
		}
		if err := validateLineThinkingLevel(tx, factory, order, steps[firstStep:], model, thinkingLevel); err != nil {
			return err
		}
		return requireSavedBranchForImplementation(tx, factory, order, steps, firstStep)
	}
	retryStep := retryTarget != nil || (replaceActive && startIndex > 0)
	if !retryStep {
		steps, err := currentLine.ExecutionPlan(tx)
		if err != nil {
			return nil, err
		}
		if startIndex < 0 || startIndex >= len(steps) {
			return nil, models.ErrFactoryLineStepOutOfRange
		}
		if err := validatePlan(steps, startIndex, model, normalizedThinking, false); err != nil {
			return nil, err
		}
	}
	if resolvedWorkOrderDefaultBranch(order, factory.OnboardingConfigValue()) != "" {
		if err := order.ClearStatusNote(tx, missingImplementBranchNoteKey); err != nil {
			return nil, err
		}
	}

	fromState := order.State
	leftColumn, err := models.WorkOrderBoardColumn(tx, order)
	if err != nil {
		return nil, err
	}
	if err := fillMissingWorkOrderTitle(tx, order); err != nil {
		return nil, err
	}
	if err := order.TransitionOnDispatch(tx, actor); err != nil {
		return nil, err
	}
	if _, err := order.ClearAutoStart(tx); err != nil {
		return nil, err
	}

	if retryStep {
		retryOptions := models.FactoryLineStartOptions{
			Model: model, ThinkingLevel: normalizedThinking, CursorVariant: options.CursorVariant, ValidatePlan: validatePlan,
		}
		var step *models.FactoryLineStepResult
		var started []*models.FactoryLineStepResult
		if retryTarget != nil {
			step, started, err = retryTarget.RetryLockedLineStep(tx, order, source.StepIndex, retryOptions)
			if err == nil && (step == nil || (step.Run == nil && step.QueueItem == nil)) {
				return nil, grpcFailedPrecondition("The task step could not start. Check the task before you retry it.")
			}
		} else {
			_, started, err = order.RetryLineStep(tx, currentLine, startIndex, retryOptions)
		}
		if err != nil {
			return nil, err
		}
		return &workOrderLineDispatchResult{
			factory:      factory,
			order:        order,
			startedSteps: started,
			retriedStep:  step,
			planningStop: planningStop,
			fromState:    fromState,
			leftColumn:   leftColumn,
			logger:       logger,
		}, nil
	}

	var abandoned []*models.FactoryLineStepResult
	_, err = order.FindActiveLineDispatch(tx)
	if err == nil {
		if !replaceActive {
			return nil, models.ErrFactoryWorkOrderLineDispatchActive
		}
		abandoned, err = order.AbandonActiveLineDispatch(tx)
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	_, results, err := currentLine.DispatchStageWithOptions(tx, order, startIndex, models.FactoryLineStartOptions{Model: model, ThinkingLevel: normalizedThinking, CursorVariant: options.CursorVariant})
	if err != nil {
		return nil, err
	}

	return &workOrderLineDispatchResult{
		factory:      factory,
		order:        order,
		startedSteps: append(abandoned, results...),
		planningStop: planningStop,
		fromState:    fromState,
		leftColumn:   leftColumn,
		logger:       logger,
	}, nil
}

// requireSavedBranchForImplementation stops Implement when checkout would
// discover a branch the later pull request cannot read. Create pull request
// uses the saved task branch. An empty value fails after commits are pushed.
// The check covers every step from the start index, so a line that reaches
// Implement later cannot start without a saved branch. Read-only lines still
// start and follow the remote default.
func requireSavedBranchForImplementation(
	tx *gorm.DB,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
	steps []models.FactoryLineStep,
	startIndex int,
) error {
	if startIndex < 0 || startIndex >= len(steps) {
		return nil
	}
	appIDs := make([]uuid.UUID, 0, len(steps)-startIndex)
	for _, step := range steps[startIndex:] {
		appIDs = append(appIDs, step.AppID)
	}
	blocked, err := implementStepsMissingSavedBranch(tx, factory, order, appIDs)
	if err != nil || !blocked {
		return err
	}
	return invalidArgument(missingImplementBranchMessage)
}

const (
	missingImplementBranchNoteKey = "missing-implement-branch"
	missingImplementBranchMessage = "Set the default branch in Workspace settings → Repository before you start Implement."
)

// NoteMissingImplementBranch tells the task why the line stopped.
func NoteMissingImplementBranch(tx *gorm.DB, order *models.FactoryWorkOrder) error {
	if order == nil {
		return nil
	}
	_, err := order.SetStatusNote(tx, models.FactoryWorkOrderStatusNoteParams{
		Key:      missingImplementBranchNoteKey,
		Headline: "Set the default branch",
		Body:     missingImplementBranchMessage,
	})
	return err
}

// ImplementStepBlockedByMissingBranch reports whether this app is Implement
// and the task has no branch to publish to. A database error is returned
// separately so a caller can retry that lookup.
func ImplementStepBlockedByMissingBranch(
	tx *gorm.DB,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
	appID uuid.UUID,
) (bool, error) {
	return implementStepsMissingSavedBranch(tx, factory, order, []uuid.UUID{appID})
}

func implementStepsMissingSavedBranch(
	tx *gorm.DB,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
	appIDs []uuid.UUID,
) (bool, error) {
	if factory == nil {
		return false, nil
	}
	ids := make([]uuid.UUID, 0, len(appIDs))
	for _, appID := range appIDs {
		if appID != uuid.Nil {
			ids = append(ids, appID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	if resolvedWorkOrderDefaultBranch(order, factory.OnboardingConfigValue()) != "" {
		return false, nil
	}
	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(tx, ids)
	if err != nil {
		return false, err
	}
	for _, appID := range ids {
		spec, ok := specs[appID]
		if !ok {
			continue
		}
		if models.FactoryAppTemplateID(spec.Nodes) == lineImplementationTemplateID {
			return true, nil
		}
	}
	return false, nil
}

// resolvedWorkOrderDefaultBranch matches resolveOrderRepository. A task
// snapshot is used only when it has both a repository and a branch.
// Otherwise the workspace branch is the branch Implement will publish to.
func resolvedWorkOrderDefaultBranch(order *models.FactoryWorkOrder, config models.FactoryOnboardingConfig) string {
	if order != nil && strings.TrimSpace(derefString(order.Repository)) != "" && strings.TrimSpace(derefString(order.DefaultBranch)) != "" {
		return strings.TrimSpace(derefString(order.DefaultBranch))
	}
	return strings.TrimSpace(config.DefaultBranch)
}

func publishDispatchedWorkOrder(
	logger *log.Entry,
	orgID uuid.UUID,
	factoryID uuid.UUID,
	order *models.FactoryWorkOrder,
	actor *uuid.UUID,
	fromState string,
	startedSteps []*models.FactoryLineStepResult,
) {
	for _, result := range startedSteps {
		publishPendingStepRun(logger, result)
	}

	publishedOrders := map[uuid.UUID]struct{}{order.ID: {}}
	if err := messages.PublishFactoryWorkOrderUpdated(
		factoryID.String(),
		order.ID.String(),
		factoryevents.EventTypeLineStepExecutionCreated,
	); err != nil {
		logger.WithError(err).Warnf("Failed to publish factory work order updated for order %s", order.ID)
	}
	for _, result := range startedSteps {
		if result == nil || result.Execution == nil {
			continue
		}
		extraID := result.Execution.WorkOrderID
		if _, seen := publishedOrders[extraID]; seen {
			continue
		}
		publishedOrders[extraID] = struct{}{}
		if err := messages.PublishFactoryWorkOrderUpdated(
			factoryID.String(),
			extraID.String(),
			factoryevents.EventTypeLineStepExecutionCreated,
		); err != nil {
			logger.WithError(err).Warnf("Failed to publish factory work order updated for order %s", extraID)
		}
	}

	if fromState != order.State {
		notification := messages.FactoryWorkOrderNotificationMessage{
			OrganizationID: orgID.String(),
			FactoryID:      factoryID.String(),
			OrderID:        order.ID.String(),
			EventType:      factoryevents.EventTypeOrderStatusUpdated,
			FromState:      fromState,
			ToState:        order.State,
		}
		if actor != nil {
			notification.ActorUserID = actor.String()
		}
		if err := notification.Publish(); err != nil {
			logger.WithError(err).Warnf("Failed to publish work order notification for order %s", order.ID)
		}
	}
}

// publishPendingStepRun publishes one started step and logs that step's
// work order. A replace or retry can also start a queued run for another
// order, so the dispatch order on logger is not the owner of every run.
func publishPendingStepRun(logger *log.Entry, result *models.FactoryLineStepResult) {
	if result == nil || result.Run == nil {
		return
	}

	runLogger := logger.WithField("run_id", result.Run.ID)
	if result.Execution != nil && result.Execution.WorkOrderID != uuid.Nil {
		runLogger = runLogger.WithField("order_id", result.Execution.WorkOrderID)
	}

	if err := messages.NewCanvasRunMessage(result.Run.WorkflowID.String(), result.Run.ID.String()).PublishPending(); err != nil {
		runLogger.WithError(err).Errorf("Error publishing pending canvas run message: %v", err)
		return
	}
	runLogger.Info("Published pending canvas run")
}
