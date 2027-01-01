package workers

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/renderedtext/go-tackle"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

const (
	startedRunsSweepLimit = 100

	runFinalizerTriggerSweep             = "sweep"
	runFinalizerTriggerExecutionFinished = "execution_finished"
	runFinalizerTriggerEventTerminal     = "event_terminal"
	runFinalizerTriggerQueueItemDeleted  = "queue_item_deleted"

	runFinalizerReasonAlreadyFinished = "already_finished"
	runFinalizerReasonOpenWork        = "open_work"
)

type RunFinalizer struct {
	logger         *log.Entry
	registry       *registry.Registry
	encryptor      crypto.Encryptor
	authService    authorization.Authorization
	webhookBaseURL string
	rabbitMQURL    string
}

func NewRunFinalizer(rabbitMQURL string, registry *registry.Registry) *RunFinalizer {
	return &RunFinalizer{
		logger:      log.WithFields(log.Fields{"worker": "RunFinalizer"}),
		registry:    registry,
		rabbitMQURL: rabbitMQURL,
	}
}

func (w *RunFinalizer) WithEncryptor(encryptor crypto.Encryptor) *RunFinalizer {
	w.encryptor = encryptor
	return w
}

// WithAuthService lets the finalizer check the permission of the user who
// confirmed a queued task chat card. The check still runs. It does not use
// the gRPC request context.
func (w *RunFinalizer) WithAuthService(authService authorization.Authorization) *RunFinalizer {
	w.authService = authService
	return w
}

// WithWebhookBaseURL lets the finalizer create the assistant canvas with
// the same webhook address the node executor uses.
func (w *RunFinalizer) WithWebhookBaseURL(webhookBaseURL string) *RunFinalizer {
	w.webhookBaseURL = webhookBaseURL
	return w
}

func (w *RunFinalizer) factoryIntakeDeps() factoryactions.IntakeDependencies {
	return factoryactions.IntakeDependencies{
		Registry:       w.registry,
		Encryptor:      w.encryptor,
		AuthService:    w.authService,
		WebhookBaseURL: w.webhookBaseURL,
	}
}

func (w *RunFinalizer) Name() string {
	return "RunFinalizer"
}

func (w *RunFinalizer) Start(ctx context.Context) {
	go w.startExecutionFinishedConsumer(ctx)
	go w.startEventTerminalConsumer(ctx)
	go w.startQueueItemDeletedConsumer(ctx)

	//
	// The database poller is supposed to catch runs that weren't finalized properly,
	// due to some issue in the RabbitMQ event processing plumbing.
	// Also, runs can be open for quite some time - for example,
	// a run waiting for an approval that never comes.
	// So, using the database poller every 5 minutes is a good compromise.
	//
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickStart := time.Now()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				w.sweepStartedRuns()
			}()
			go func() {
				defer wg.Done()
				w.sweepCancellingRuns()
			}()
			wg.Wait()
			w.sweepTaskChatFollowUps()

			telemetry.RecordRunFinalizerTickDuration(context.Background(), time.Since(tickStart))
		}
	}
}

func (w *RunFinalizer) sweepTaskChatFollowUps() {
	db := database.Conn()
	if err := models.FinishTaskChatCardsForFinishedRuns(db); err != nil {
		w.logger.WithError(err).Warn("failed to finish task chat cards")
	}
	if err := factoryactions.RetryIdleTaskChatWakes(context.Background(), w.factoryIntakeDeps(), db); err != nil {
		w.logger.WithError(err).Warn("failed to wake idle task chats")
	}
	runs, err := models.FinishedRunsWithQueuedTaskChatCards(db, startedRunsSweepLimit)
	if err != nil {
		w.logger.WithError(err).Warn("failed to list queued task chat cards")
		return
	}
	for _, runID := range runs {
		if resumeErr := factoryactions.ResumeQueuedTaskChatCards(context.Background(), w.factoryIntakeDeps(), db, runID); resumeErr != nil {
			w.logger.WithError(resumeErr).Warnf("failed to resume a queued task chat action for run %s", runID)
		}
	}
}

func (w *RunFinalizer) sweepStartedRuns() error {
	runs, err := models.ListStartedCanvasRuns(database.Conn(), startedRunsSweepLimit)
	if err != nil {
		w.logger.Errorf("Error listing started runs: %v", err)
		return err
	}

	telemetry.RecordRunFinalizerRunsCount(context.Background(), len(runs))

	for _, run := range runs {
		if err := w.finalizeRun(run.WorkflowID, run.ID, runFinalizerTriggerSweep); err != nil {
			logger := logging.WithRun(w.logger, run)
			logger.WithError(err).Errorf("Error finalizing run from sweep: %v", err)
		}
	}

	return nil
}

func (w *RunFinalizer) sweepCancellingRuns() error {
	cancellingRuns, err := models.ListCancellingCanvasRuns(database.Conn(), startedRunsSweepLimit)
	if err != nil {
		w.logger.Errorf("Error listing cancelling runs: %v", err)
		return err
	}

	for _, run := range cancellingRuns {
		logger := logging.WithRun(w.logger, run)

		var cancellationResult *models.RunCancellationDrainResult
		err := database.Conn().Transaction(func(tx *gorm.DB) error {
			result, err := run.DrainForCancellation(tx, run.CancelledBy)
			if err != nil {
				return err
			}

			cancellationResult = result
			return nil
		})

		if err != nil {
			logger.WithError(err).Errorf("Error draining cancelling run from sweep: %v", err)
			continue
		}

		if cancellationResult != nil {
			messages.PublishRunCancellationDrain(run.WorkflowID, cancellationResult)
		}

		if err := w.finalizeRun(run.WorkflowID, run.ID, runFinalizerTriggerSweep); err != nil {
			logger.WithError(err).Errorf("Error finalizing cancelling run from sweep: %v", err)
		}
	}

	return nil
}

func (w *RunFinalizer) startQueueItemDeletedConsumer(ctx context.Context) {
	options := tackle.Options{
		URL:            w.rabbitMQURL,
		ConnectionName: w.Name() + ".queue-item-deleted",
		RemoteExchange: messages.CanvasExchange,
		Service:        messages.CanvasExchange + "." + messages.CanvasQueueItemDeletedRoutingKey + "." + w.Name(),
		RoutingKey:     messages.CanvasQueueItemDeletedRoutingKey,
	}

	consumer := tackle.NewConsumer()
	consumer.SetLogger(logging.NewTackleLogger(w.logger))

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		log.Infof("Connecting to RabbitMQ queue for %s events", messages.CanvasQueueItemDeletedRoutingKey)

		err := consumer.Start(&options, w.consumeQueueItemDeleted)
		if err != nil {
			w.logger.Errorf("Error consuming messages from %s: %v", messages.CanvasQueueItemDeletedRoutingKey, err)
			time.Sleep(5 * time.Second)
			continue
		}

		w.logger.Warnf("Connection to RabbitMQ closed for %s, reconnecting...", messages.CanvasQueueItemDeletedRoutingKey)
		time.Sleep(5 * time.Second)
	}
}

func (w *RunFinalizer) startExecutionFinishedConsumer(ctx context.Context) {
	options := tackle.Options{
		URL:            w.rabbitMQURL,
		ConnectionName: w.Name() + ".execution-finished",
		RemoteExchange: messages.ExecutionsExchange,
		Service:        messages.ExecutionsExchange + "." + messages.ExecutionFinishedRoutingKey + "." + w.Name(),
		RoutingKey:     messages.ExecutionFinishedRoutingKey,
	}

	consumer := tackle.NewConsumer()
	consumer.SetLogger(logging.NewTackleLogger(w.logger))

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		log.Infof("Connecting to RabbitMQ queue for %s events", messages.ExecutionFinishedRoutingKey)

		err := consumer.Start(&options, w.consumeExecutionFinished)
		if err != nil {
			w.logger.Errorf("Error consuming messages from %s: %v", messages.ExecutionFinishedRoutingKey, err)
			time.Sleep(5 * time.Second)
			continue
		}

		w.logger.Warnf("Connection to RabbitMQ closed for %s, reconnecting...", messages.ExecutionFinishedRoutingKey)
		time.Sleep(5 * time.Second)
	}
}

func (w *RunFinalizer) startEventTerminalConsumer(ctx context.Context) {
	options := tackle.Options{
		URL:            w.rabbitMQURL,
		ConnectionName: w.Name() + ".event-terminal",
		RemoteExchange: messages.EventsExchange,
		Service:        messages.EventsExchange + "." + messages.EventTerminalRoutingKey + "." + w.Name(),
		RoutingKey:     messages.EventTerminalRoutingKey,
	}

	consumer := tackle.NewConsumer()
	consumer.SetLogger(logging.NewTackleLogger(w.logger))

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		log.Infof("Connecting to RabbitMQ queue for %s events", messages.EventTerminalRoutingKey)

		err := consumer.Start(&options, w.consumeEventTerminal)
		if err != nil {
			w.logger.Errorf("Error consuming messages from %s: %v", messages.EventTerminalRoutingKey, err)
			time.Sleep(5 * time.Second)
			continue
		}

		w.logger.Warnf("Connection to RabbitMQ closed for %s, reconnecting...", messages.EventTerminalRoutingKey)
		time.Sleep(5 * time.Second)
	}
}

func (w *RunFinalizer) consumeExecutionFinished(delivery tackle.Delivery) error {
	data := &pb.CanvasNodeExecutionMessage{}
	if err := proto.Unmarshal(delivery.Body(), data); err != nil {
		w.logger.Errorf("Error unmarshaling execution finished message: %v", err)
		return err
	}

	workflowID, err := uuid.Parse(data.CanvasId)
	if err != nil {
		w.logger.Errorf("Error parsing canvas id: %v", err)
		return err
	}

	executionID, err := uuid.Parse(data.Id)
	if err != nil {
		w.logger.Errorf("Error parsing execution id: %v", err)
		return err
	}

	execution, err := models.FindNodeExecution(workflowID, executionID)
	if err != nil {
		w.logger.Errorf("Error finding execution %s: %v", executionID, err)
		return err
	}

	return w.finalizeRun(workflowID, execution.RunID, runFinalizerTriggerExecutionFinished)
}

func (w *RunFinalizer) consumeEventTerminal(delivery tackle.Delivery) error {
	data := &pb.CanvasEventTerminalMessage{}
	if err := proto.Unmarshal(delivery.Body(), data); err != nil {
		w.logger.Errorf("Error unmarshaling event terminal message: %v", err)
		return err
	}

	workflowID, err := uuid.Parse(data.CanvasId)
	if err != nil {
		w.logger.Errorf("Error parsing canvas id: %v", err)
		return err
	}

	runID, err := uuid.Parse(data.RunId)
	if err != nil {
		w.logger.Errorf("Error parsing run id: %v", err)
		return err
	}

	return w.finalizeRun(workflowID, runID, runFinalizerTriggerEventTerminal)
}

func (w *RunFinalizer) consumeQueueItemDeleted(delivery tackle.Delivery) error {
	data := &pb.CanvasNodeQueueItemMessage{}
	if err := proto.Unmarshal(delivery.Body(), data); err != nil {
		w.logger.Errorf("Error unmarshaling queue item deleted message: %v", err)
		return err
	}

	workflowID, err := uuid.Parse(data.CanvasId)
	if err != nil {
		w.logger.Errorf("Error parsing canvas id: %v", err)
		return err
	}

	runID, err := uuid.Parse(data.RunId)
	if err != nil {
		w.logger.Errorf("Error parsing run id: %v", err)
		return err
	}

	return w.finalizeRun(workflowID, runID, runFinalizerTriggerQueueItemDeleted)
}

func (w *RunFinalizer) finalizeRun(workflowID, runID uuid.UUID, trigger string) error {

	//
	// For every run we process, we track the following metrics:
	// - trigger: sweep, execution_finished, event_terminal, queue_item_deleted
	// - outcome: success, failed, skipped
	// - reason: none, already_finished, open_work, locked, deadlock, not_found, internal
	//
	start := time.Now()
	outcome := executorOutcomeSuccess
	reason := executorReasonNone
	defer func() {
		telemetry.RecordRunFinalizerRunProcessing(
			context.Background(),
			time.Since(start),
			trigger,
			outcome,
			reason,
		)
	}()

	logger := w.logger.WithFields(log.Fields{
		"workflow_id": workflowID,
		"run_id":      runID,
	})

	var newEvents []models.CanvasEvent
	eventCollector := func(events []models.CanvasEvent) {
		newEvents = append(newEvents, events...)
	}

	var executionUpdates []models.CanvasNodeExecution
	executionCollector := func(executions []models.CanvasNodeExecution) {
		executionUpdates = append(executionUpdates, executions...)
	}

	var finalized bool
	var chatFactoryID, chatOrderID uuid.UUID
	var assistantFinished bool
	var skippedAsFinished bool
	var nextFactoryLineRuns []factoryLinePendingRun
	var factoryOrderUpdates []factoryWorkOrderUpdate
	var mergeabilityRefresh *factoryPullRequestMergeabilityRefresh
	err := database.Conn().Transaction(func(tx *gorm.DB) error {
		var skipReason string
		var err error
		finalized, skipReason, err = w.maybeFinalizeRun(tx, runID, trigger, eventCollector, executionCollector)
		if skipReason != "" {
			outcome = executorOutcomeSkipped
			reason = skipReason
		}
		if err != nil {
			return err
		}
		skippedAsFinished = skipReason == runFinalizerReasonAlreadyFinished
		if !finalized {
			return nil
		}

		activityUpdate, activityMergeability, err := finalizePullRequestActivityForRun(tx, runID)
		if err != nil {
			return err
		}

		nextFactoryLineRuns, factoryOrderUpdates, err = w.executeNextFactoryLineStep(tx, runID)
		if err != nil {
			return err
		}
		if activityUpdate != nil {
			factoryOrderUpdates = append(factoryOrderUpdates, *activityUpdate)
		}
		mergeabilityRefresh = activityMergeability
		// A savepoint keeps a task chat failure from blocking the run.
		chatErr := tx.Transaction(func(chatTx *gorm.DB) error {
			if _, err := models.FindTaskChatByRun(chatTx, runID); err == nil {
				assistantFinished = true
			} else if !errors.Is(err, models.ErrTaskChatNotFound) {
				return err
			}
			var recordErr error
			chatFactoryID, chatOrderID, recordErr = models.RecordFinishedTaskChatRun(chatTx, runID)
			return recordErr
		})
		if chatErr != nil {
			assistantFinished, chatFactoryID, chatOrderID = false, uuid.Nil, uuid.Nil
			logger.WithError(chatErr).Warn("failed to record task chat run event")
		}
		return nil
	})

	if err != nil {
		logger.WithError(err).Errorf("Error finalizing run: %v", err)
		outcome = executorOutcomeFailed
		reason = classifyProcessError(err)
		return err
	}

	// Retry cached spend after the finish transaction. A rollup error must not
	// block the factory line, but a later pass still has to fill total_tokens
	// and cost_cents from ledger rows.
	if finalized || skippedAsFinished {
		rollUpFactoryUsageBestEffort(logger, database.Conn(), runID)
	}

	if !finalized {
		return nil
	}

	logger.Info("Run finalized")
	if chatFactoryID != uuid.Nil && chatOrderID != uuid.Nil {
		reason := "task_chat"
		if assistantFinished {
			reason = "task_chat_assistant"
		}
		if err := messages.PublishFactoryWorkOrderUpdated(chatFactoryID.String(), chatOrderID.String(), reason); err != nil {
			w.logger.WithError(err).Warnf("failed to publish task chat update for order %s", chatOrderID)
		}
	}
	if resumeErr := factoryactions.ResumeQueuedTaskChatCards(context.Background(), w.factoryIntakeDeps(), database.Conn(), runID); resumeErr != nil {
		w.logger.WithError(resumeErr).Warnf("failed to resume a queued task chat action for run %s", runID)
	}
	if autoStartErr := factoryactions.MaybeAutoStartPlannedWorkOrder(database.Conn(), runID); autoStartErr != nil {
		w.logger.WithError(autoStartErr).Warnf("failed to auto-start the planned task for run %s", runID)
	}
	if planningErr := factoryactions.ResumePlanningForHeldInput(database.Conn(), runID); planningErr != nil {
		w.logger.WithError(planningErr).Warnf("failed to send the chat input to Planning for run %s", runID)
	}
	if events, factoryModel, order, wakeErr := factoryactions.WakeTaskChatForFinishedRun(context.Background(), w.factoryIntakeDeps(), database.Conn(), runID); wakeErr != nil {
		w.logger.WithError(wakeErr).Warnf("failed to wake the task assistant for run %s", runID)
	} else {
		factoryactions.PublishTaskChatEffects(factoryModel, order, &factoryactions.TaskChatEffects{Events: events})
	}

	if err := messages.NewCanvasRunMessage(workflowID.String(), runID.String()).Publish(); err != nil {
		w.logger.WithError(err).Warnf("Failed to publish run state message for run %s", runID)
	}

	for _, event := range newEvents {
		if err := messages.PublishCanvasEventCreatedMessage(&event); err != nil {
			return err
		}
	}

	for _, execution := range executionUpdates {
		if err := messages.NewCanvasExecutionMessage(execution.WorkflowID.String(), execution.ID.String(), execution.NodeID).PublishFinished(); err != nil {
			return err
		}
	}

	for _, nextFactoryLineRun := range nextFactoryLineRuns {
		if err := messages.NewCanvasRunMessage(nextFactoryLineRun.workflowID.String(), nextFactoryLineRun.runID.String()).PublishPending(); err != nil {
			w.logger.WithError(err).Warnf("Failed to publish pending run message for run %s", nextFactoryLineRun.runID)
			return err
		}
	}

	// The finished run's own work order is refreshed by the run-state
	// fan-out above; admitted orders are other work orders whose queued →
	// started transition the UI would otherwise miss until their run starts.
	publishPlanningBoardStatusForRun(w.logger, runID)

	for _, update := range factoryOrderUpdates {
		if update.closed {
			w.publishAutoAdvancedClose(update)
			continue
		}
		if err := messages.PublishFactoryWorkOrderUpdated(
			update.factoryID.String(),
			update.orderID.String(),
			factoryevents.EventTypeLineStepExecutionCreated,
		); err != nil {
			w.logger.WithError(err).Warnf("Failed to publish factory work order updated for order %s", update.orderID)
		}
	}

	if mergeabilityRefresh != nil {
		factoryactions.ScheduleFactoryPullRequestMergeabilityRefresh(
			context.Background(),
			w.factoryIntakeDeps(),
			mergeabilityRefresh.organizationID,
			mergeabilityRefresh.factoryID,
			mergeabilityRefresh.pullRequestID,
		)
	}

	w.startAutomaticCustomAutomationsForRun(runID)
	return nil
}

func (w *RunFinalizer) publishAutoAdvancedClose(update factoryWorkOrderUpdate) {
	db := database.Conn()
	logger := w.logger.WithField("work_order_id", update.orderID)
	order, err := models.FindUnscopedWorkOrder(db, update.orderID)
	if err != nil {
		logger.WithError(err).Warn("failed to load the task closed by auto-advance")
		return
	}
	factory, err := models.FindFactory(db, order.OrganizationID, update.factoryID)
	if err != nil {
		logger.WithError(err).Warn("failed to load the factory for the task closed by auto-advance")
		return
	}
	factoryactions.PublishWorkOrderClosed(
		db,
		order.OrganizationID,
		factory,
		order,
		nil,
		models.FactoryWorkOrderStateOpen,
		models.FactoryWorkOrderResultCompleted,
		false,
		update.leftColumn,
	)
	messages.PublishWorkOrderRunCancellations(db, order)
}

func (w *RunFinalizer) startAutomaticCustomAutomationsForRun(runID uuid.UUID) {
	db := database.Conn()
	execution, err := models.FindWorkOrderExecutionByRunID(db, runID)
	if err != nil {
		if !errors.Is(err, models.ErrFactoryWorkOrderExecutionNotFound) {
			w.logger.WithError(err).Warnf("custom automation: failed to load line step for run %s", runID)
		}
		return
	}
	factory, err := models.FindFactory(db, execution.OrganizationID, execution.FactoryID)
	if err != nil {
		w.logger.WithError(err).Warnf("custom automation: failed to load factory for run %s", runID)
		return
	}
	order, err := factory.FindWorkOrder(db, execution.WorkOrderID)
	if err != nil {
		w.logger.WithError(err).Warnf("custom automation: failed to load work order for run %s", runID)
		return
	}
	if err := factoryactions.StartAutomaticCustomAutomations(context.Background(), w.factoryIntakeDeps(), factory, order); err != nil {
		w.logger.WithError(err).Warnf("custom automation: failed to start automatic automations for order %s", order.ID)
	}
	column, columnErr := models.WorkOrderBoardColumn(db, order)
	if columnErr != nil {
		w.logger.WithError(columnErr).Warnf("custom automation: failed to read the column for order %s", order.ID)
		return
	}
	if column != models.CanvasColumnKeyVerify {
		return
	}
	if err := factoryactions.StartColumnLeaveCustomAutomations(db, factory, order, models.CanvasColumnKeyImplement, execution.ID.String()); err != nil {
		w.logger.WithError(err).Warnf("custom automation: failed to start Implement leave automation for order %s", order.ID)
	}
}

func (w *RunFinalizer) maybeFinalizeRun(tx *gorm.DB, runID uuid.UUID, trigger string, eventCollector func([]models.CanvasEvent), executionCollector func([]models.CanvasNodeExecution)) (bool, string, error) {
	run, err := models.LockCanvasRunInTransaction(tx, runID)
	if err != nil {
		return false, "", err
	}

	if run.State == models.CanvasRunStateFinished {
		return false, runFinalizerReasonAlreadyFinished, nil
	}

	openWork, err := run.FindOpenWork(tx)
	if err != nil {
		return false, "", err
	}

	if openWork.HasActiveExecutions || openWork.HasQueueItems || openWork.HasPendingEvents {
		if trigger == runFinalizerTriggerSweep && run.State != models.CanvasRunStateCancelling {
			// The started-run sweep loads candidates with ORDER BY updated_at ASC
			// LIMIT N. Bump updated_at here so a run that is still open is pushed to
			// the back of the queue instead of being retried on every tick.
			now := time.Now()
			return false, runFinalizerReasonOpenWork, tx.Model(run).Update("updated_at", &now).Error
		}

		return false, runFinalizerReasonOpenWork, nil
	}

	result, err := run.CalculateResult(tx)
	if err != nil {
		return false, "", err
	}
	if result == models.CanvasRunResultPassed {
		missing, err := run.MissingPlanningScores(tx)
		if err != nil {
			return false, "", err
		}
		if missing {
			if err := run.AddError(tx, "The planning agent did not publish the required scores.", config.MaxPayloadSize()); err != nil {
				return false, "", err
			}
			result = models.CanvasRunResultFailed
		}
	}

	now := time.Now()
	run.State = models.CanvasRunStateFinished
	run.Result = result
	run.UpdatedAt = &now
	run.FinishedAt = &now
	err = tx.Model(run).
		Updates(map[string]any{
			"state":       models.CanvasRunStateFinished,
			"result":      result,
			"updated_at":  &now,
			"finished_at": &now,
		}).
		Error

	if err != nil {
		return false, "", err
	}

	if err := models.EndPlanningSessionForFinishedRun(tx, run.ID, result); err != nil {
		return false, "", err
	}

	err = NewRunCallbackDispatcher(tx, w.registry, run).
		WithEventCollector(eventCollector).
		WithExecutionCollector(executionCollector).
		DispatchFinished()

	if err != nil {
		return false, "", err
	}

	return true, "", nil
}

type factoryLinePendingRun struct {
	workflowID uuid.UUID
	runID      uuid.UUID
}

// publishPlanningBoardStatusForRun reloads the lines board after an analysis
// session changes with its canvas run. The list flags say whether the agent is
// still working.
func publishPlanningBoardStatusForRun(logger *log.Entry, runID uuid.UUID) {
	session, err := models.FindPlanningSessionByRun(database.Conn(), runID)
	if errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
		return
	}
	if err != nil {
		logger.WithError(err).Warnf("failed to load planning session for finished run %s", runID)
		return
	}
	messages.PublishPlanningBoardStatus(session)
}

// factoryWorkOrderUpdate identifies a work order whose factory websocket
// clients must refresh after the finalize transaction commits.
type factoryWorkOrderUpdate struct {
	factoryID uuid.UUID
	orderID   uuid.UUID
	// closed marks a task that auto-advanced into Done from leftColumn.
	closed     bool
	leftColumn string
}

type factoryPullRequestMergeabilityRefresh struct {
	organizationID uuid.UUID
	factoryID      uuid.UUID
	pullRequestID  uuid.UUID
}

// factoryAdmissionOutcomes converts admitted step results into the pending
// run and work-order update fan-outs the caller publishes after commit.
func factoryAdmissionOutcomes(admitted []*models.FactoryLineStepResult) ([]factoryLinePendingRun, []factoryWorkOrderUpdate) {
	var pendingRuns []factoryLinePendingRun
	var orderUpdates []factoryWorkOrderUpdate
	for _, admission := range admitted {
		if admission.Run != nil {
			pendingRuns = append(pendingRuns, factoryLinePendingRun{
				workflowID: admission.Run.WorkflowID,
				runID:      admission.Run.ID,
			})
		}
		if admission.Execution != nil {
			orderUpdates = append(orderUpdates, factoryWorkOrderUpdate{
				factoryID: admission.Execution.FactoryID,
				orderID:   admission.Execution.WorkOrderID,
			})
		}
	}
	return pendingRuns, orderUpdates
}

func (w *RunFinalizer) executeNextFactoryLineStep(tx *gorm.DB, runID uuid.UUID) ([]factoryLinePendingRun, []factoryWorkOrderUpdate, error) {
	//
	// Finish current factory work order execution.
	//
	execution, err := models.FindWorkOrderExecutionByRunID(tx, runID)
	if err != nil {
		if errors.Is(err, models.ErrFactoryWorkOrderExecutionNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}

	run, err := models.LockCanvasRunInTransaction(tx, runID)
	if err != nil {
		return nil, nil, err
	}

	// Fill cached spend even when this step is already finished. A previous
	// pass can mark the step finished after a rollup error, and a later pass
	// must still copy ledger totals into total_tokens / cost_cents.
	if err := execution.RollupUsage(tx); err != nil {
		w.logger.WithError(err).WithField("run_id", runID).Error("failed to roll up factory usage")
	}

	if execution.Status == models.FactoryWorkOrderExecutionStatusFinished {
		return nil, nil, nil
	}

	if err := execution.MarkFinished(tx, run.Result); err != nil {
		return nil, nil, err
	}

	//
	// The finished run freed a slot at its step: admit queued work orders
	// while slots are free. Failed and cancelled runs free their slot the
	// same way passed runs do.
	//
	dispatchSnapshot, err := models.FindWorkOrderLineDispatch(tx, execution.LineDispatchID)
	if err != nil {
		return nil, nil, err
	}
	stageKey := ""
	if execution.StepIndex >= 0 && execution.StepIndex < len(dispatchSnapshot.Steps) {
		stageKey = dispatchSnapshot.Steps[execution.StepIndex].StageKey
	}
	admitted, err := models.AdmitQueuedForStep(tx, execution.LineID, run.WorkflowID, stageKey)
	if err != nil {
		return nil, nil, err
	}

	pendingRuns, orderUpdates := factoryAdmissionOutcomes(admitted)

	//
	// Advance (or finish) the line dispatch this step run belongs to. The
	// dispatch's steps snapshot — not the live line — is authoritative for
	// what comes next, so a mid-traversal line edit can't change it.
	//
	dispatch, err := models.LockWorkOrderLineDispatch(tx, execution.LineDispatchID)
	if err != nil {
		return nil, nil, err
	}
	executionStageKey := dispatch.StepStageKey(execution.StepIndex)
	currentStage, usesStagePolicy := dispatch.StageByKey(executionStageKey)
	if dispatch.CurrentStageKey != "" && dispatch.CurrentStageKey != executionStageKey {
		return pendingRuns, orderUpdates, nil
	}
	if dispatch.CurrentStageKey == "" && usesStagePolicy {
		if err := dispatch.EnterStage(tx, executionStageKey); err != nil {
			return nil, nil, err
		}
	}

	//
	// A rerun can start a step on this traversal while the run of an
	// earlier step is finalized. That step owns the traversal now, so
	// this pass must neither finish nor advance it — doing so would
	// cancel a live run or open a second step on the same traversal.
	//
	openWork, err := dispatch.HasOpenWork(tx)
	if err != nil {
		return nil, nil, err
	}
	if openWork {
		return pendingRuns, orderUpdates, nil
	}

	stageResult, err := dispatch.StageResult(tx, execution.StepIndex)
	if err != nil {
		return nil, nil, err
	}
	if stageResult == "" {
		return pendingRuns, orderUpdates, nil
	}
	if stageResult != models.CanvasRunResultPassed {
		return pendingRuns, orderUpdates, dispatch.Finish(tx, stageResult)
	}

	factory, err := models.FindFactory(tx, execution.OrganizationID, execution.FactoryID)
	if err != nil {
		return nil, nil, err
	}

	workOrder, err := factory.FindWorkOrder(tx, execution.WorkOrderID)
	if err != nil {
		return nil, nil, err
	}

	// The order closed while this step was running. The traversal is
	// abandoned, not just paused: finish it as cancelled so the order
	// doesn't keep a zombie active dispatch (which would block any
	// re-dispatch after a reopen).
	if !workOrder.IsOpen() {
		return pendingRuns, orderUpdates, dispatch.Finish(tx, models.CanvasRunResultCancelled)
	}
	if usesStagePolicy {
		results, closed, err := w.advancePassedFactoryStage(tx, dispatch, factory, workOrder, currentStage, runID)
		if err != nil {
			return nil, nil, err
		}
		startedRuns, startedOrderUpdates := factoryAdmissionOutcomes(results)
		pendingRuns = append(pendingRuns, startedRuns...)
		orderUpdates = append(orderUpdates, startedOrderUpdates...)
		if closed != nil {
			orderUpdates = append(orderUpdates, *closed)
		}
		return pendingRuns, orderUpdates, nil
	}

	_, nextIndex := dispatch.StageStepRange(execution.StepIndex)
	if nextIndex >= len(dispatch.Steps) {
		return pendingRuns, orderUpdates, dispatch.Finish(tx, models.CanvasRunResultPassed)
	}

	// Do not return this refusal. MarkFinished already ran, and an error
	// here rolls that write back and retries the same step forever.
	// Finish the dispatch so the user can set the branch and start Implement.
	blocked, err := factoryactions.ImplementStepBlockedByMissingBranch(tx, factory, workOrder, dispatch.Steps[nextIndex].AppID)
	if err != nil {
		return nil, nil, err
	}
	if blocked {
		if err := factoryactions.NoteMissingImplementBranch(tx, workOrder); err != nil {
			return nil, nil, err
		}
		w.logger.WithField("work_order_id", workOrder.ID).Info("stopped the line before Implement because no default branch is saved")
		return pendingRuns, orderUpdates, dispatch.Finish(tx, models.CanvasRunResultCancelled)
	}

	results, err := dispatch.StartStage(tx, workOrder, nextIndex)
	if err != nil {
		return nil, nil, err
	}
	startedRuns, startedOrderUpdates := factoryAdmissionOutcomes(results)
	pendingRuns = append(pendingRuns, startedRuns...)
	orderUpdates = append(orderUpdates, startedOrderUpdates...)

	return pendingRuns, orderUpdates, nil
}

func (w *RunFinalizer) advancePassedFactoryStage(
	tx *gorm.DB,
	dispatch *models.FactoryWorkOrderLineDispatch,
	factory *models.Factory,
	workOrder *models.FactoryWorkOrder,
	current models.FactoryLineStage,
	runID uuid.UUID,
) ([]*models.FactoryLineStepResult, *factoryWorkOrderUpdate, error) {
	for {
		if !current.AutoAdvanceEnabled() {
			return nil, nil, dispatch.Finish(tx, models.CanvasRunResultPassed)
		}

		next, found := dispatch.NextStageAfter(current.Key)
		if !found {
			return nil, nil, dispatch.Finish(tx, models.CanvasRunResultPassed)
		}
		if next.Kind == models.FactoryLineStageDone {
			closed, err := closeFactoryTaskIntoDone(tx, dispatch, workOrder, next.Key, runID)
			return nil, closed, err
		}
		if err := dispatch.EnterStage(tx, next.Key); err != nil {
			return nil, nil, err
		}

		nextIndex, hasAutomations := dispatch.FirstStepIndexForStage(next.Key)
		if !hasAutomations {
			current = next
			continue
		}

		blocked, err := factoryactions.ImplementStepBlockedByMissingBranch(tx, factory, workOrder, dispatch.Steps[nextIndex].AppID)
		if err != nil {
			return nil, nil, err
		}
		if blocked {
			if err := factoryactions.NoteMissingImplementBranch(tx, workOrder); err != nil {
				return nil, nil, err
			}
			w.logger.WithField("work_order_id", workOrder.ID).Info("stopped the line before Implement because no default branch is saved")
			return nil, nil, dispatch.Finish(tx, models.CanvasRunResultCancelled)
		}

		results, err := dispatch.StartStage(tx, workOrder, nextIndex)
		return results, nil, err
	}
}

// closeFactoryTaskIntoDone completes the task when its last stage auto-advances.
// The returned update carries the closed side effects the caller publishes after commit.
func closeFactoryTaskIntoDone(
	tx *gorm.DB,
	dispatch *models.FactoryWorkOrderLineDispatch,
	workOrder *models.FactoryWorkOrder,
	doneStageKey string,
	runID uuid.UUID,
) (*factoryWorkOrderUpdate, error) {
	leftColumn, err := models.WorkOrderBoardColumn(tx, workOrder)
	if err != nil {
		return nil, err
	}
	if err := dispatch.EnterStage(tx, doneStageKey); err != nil {
		return nil, err
	}
	if err := dispatch.Finish(tx, models.CanvasRunResultPassed); err != nil {
		return nil, err
	}
	changed, err := workOrder.UpdateStatus(tx, models.FactoryWorkOrderStatusUpdate{
		ToState:  models.FactoryWorkOrderStateClosed,
		Result:   models.FactoryWorkOrderResultCompleted,
		Run:      &factoryevents.RunRef{ID: runID},
		SkipSame: true,
	})
	if err != nil || !changed {
		return nil, err
	}
	return &factoryWorkOrderUpdate{
		factoryID:  workOrder.FactoryID,
		orderID:    workOrder.ID,
		closed:     true,
		leftColumn: leftColumn,
	}, nil
}

func finalizePullRequestActivityForRun(tx *gorm.DB, runID uuid.UUID) (*factoryWorkOrderUpdate, *factoryPullRequestMergeabilityRefresh, error) {
	activity, err := models.FindPullRequestActivityByRunID(tx, runID)
	if err != nil {
		if errors.Is(err, models.ErrFactoryPullRequestActivityNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}

	run, err := models.FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return nil, nil, err
	}
	if err := activity.Finalize(tx, run); err != nil {
		return nil, nil, err
	}

	var pullRequest models.FactoryPullRequest
	if err := tx.Where("id = ?", activity.PullRequestID).First(&pullRequest).Error; err != nil {
		return nil, nil, err
	}

	return &factoryWorkOrderUpdate{
		factoryID: pullRequest.FactoryID,
		orderID:   pullRequest.WorkOrderID,
	}, &factoryPullRequestMergeabilityRefresh{
		organizationID: pullRequest.OrganizationID,
		factoryID:      pullRequest.FactoryID,
		pullRequestID:  pullRequest.ID,
	}, nil
}
