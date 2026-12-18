package workers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/renderedtext/go-tackle"
	"github.com/sirupsen/logrus"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/oidc"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"golang.org/x/sync/semaphore"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

var ErrRecordLocked = errors.New("record locked")

type NodeExecutor struct {
	encryptor      crypto.Encryptor
	registry       *registry.Registry
	authService    authorization.Authorization
	oidcProvider   oidc.Provider
	baseURL        string
	webhookBaseURL string
	semaphore      *semaphore.Weighted
	logger         *logrus.Entry

	rabbitMQURL string
	consumer    *tackle.Consumer
}

func NewNodeExecutor(encryptor crypto.Encryptor, registry *registry.Registry, oidcProvider oidc.Provider, baseURL string, webhookBaseURL string, rabbitMQURL string, authService authorization.Authorization) *NodeExecutor {
	return &NodeExecutor{
		encryptor:      encryptor,
		registry:       registry,
		oidcProvider:   oidcProvider,
		baseURL:        baseURL,
		webhookBaseURL: webhookBaseURL,
		semaphore:      semaphore.NewWeighted(25),
		logger:         logrus.WithFields(logrus.Fields{"worker": "NodeExecutor"}),
		rabbitMQURL:    rabbitMQURL,
		authService:    authService,
	}
}

func (w *NodeExecutor) Name() string {
	return "NodeExecutor"
}

func (w *NodeExecutor) factoryIntakeDeps() factoryactions.IntakeDependencies {
	return factoryactions.IntakeDependencies{
		Registry:       w.registry,
		Encryptor:      w.encryptor,
		AuthService:    w.authService,
		WebhookBaseURL: w.webhookBaseURL,
	}
}

func (w *NodeExecutor) Start(ctx context.Context) {
	go w.StartRabbitMQConsumer(ctx)

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickStart := time.Now()

			executions, err := models.ListPendingNodeExecutions()
			if err != nil {
				w.logger.Errorf("Error finding workflow nodes ready to be processed: %v", err)
			}

			telemetry.RecordExecutorWorkerNodesCount(context.Background(), len(executions))

			for _, execution := range executions {
				if err := w.semaphore.Acquire(context.Background(), 1); err != nil {
					w.logger.Errorf("Error acquiring semaphore: %v", err)
					continue
				}

				go func(execution models.CanvasNodeExecution) {
					defer w.semaphore.Release(1)

					err := w.LockAndProcessNodeExecution(execution.ID)
					if err == nil {
						if publishErr := messages.PublishCanvasExecutionByID(execution.WorkflowID, execution.ID); publishErr != nil {
							w.logger.Errorf("Error publishing execution state: %v", publishErr)
						}
						return
					}

					if err == ErrRecordLocked {
						return
					}

					logging.WithCanvasWorkspace(w.logger, canvasForLog(execution.WorkflowID)).
						Errorf("Error processing node execution - node=%s, execution=%s: %v", execution.NodeID, execution.ID, err)
				}(execution)
			}

			telemetry.RecordExecutorWorkerTickDuration(context.Background(), time.Since(tickStart))
		}
	}
}

func (w *NodeExecutor) StartRabbitMQConsumer(ctx context.Context) {
	options := tackle.Options{
		URL:            w.rabbitMQURL,
		ConnectionName: w.Name(),
		RemoteExchange: messages.ExecutionsExchange,
		Service:        messages.ExecutionsExchange + "." + messages.ExecutionPendingRoutingKey + "." + w.Name(),
		RoutingKey:     messages.ExecutionPendingRoutingKey,
	}

	consumer := tackle.NewConsumer()
	consumer.SetLogger(logging.NewTackleLogger(w.logger))
	w.consumer = consumer
	go func() {
		<-ctx.Done()
		consumer.Stop()
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		log.Infof("Connecting to RabbitMQ queue for %s events", messages.ExecutionPendingRoutingKey)

		err := w.consumer.Start(&options, w.Consume)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			w.logger.Errorf("Error consuming messages from %s: %v", messages.ExecutionPendingRoutingKey, err)
			if !waitForConsumerRetry(ctx) {
				return
			}
			continue
		}

		w.logger.Warnf("Connection to RabbitMQ closed for %s, reconnecting...", messages.ExecutionPendingRoutingKey)
		if !waitForConsumerRetry(ctx) {
			return
		}
	}
}

func waitForConsumerRetry(ctx context.Context) bool {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (w *NodeExecutor) Consume(delivery tackle.Delivery) error {
	data := &pb.CanvasNodeExecutionMessage{}
	err := proto.Unmarshal(delivery.Body(), data)
	if err != nil {
		w.logger.Errorf("Error unmarshaling canvas execution message: %v", err)
		return err
	}

	executionID, err := uuid.Parse(data.Id)
	if err != nil {
		w.logger.Errorf("Error parsing execution id: %v", err)
		return err
	}

	err = w.LockAndProcessNodeExecution(executionID)
	if err == nil {
		workflowID, parseErr := uuid.Parse(data.CanvasId)
		if parseErr != nil {
			w.logger.Errorf("Error parsing canvas id: %v", parseErr)
			return parseErr
		}

		if publishErr := messages.PublishCanvasExecutionByID(workflowID, executionID); publishErr != nil {
			w.logger.Errorf("Error publishing execution state: %v", publishErr)
			return publishErr
		}

		return nil
	}

	if err == ErrRecordLocked {
		return nil
	}

	logger := w.logger
	if canvasID, parseErr := uuid.Parse(data.CanvasId); parseErr == nil {
		logger = logging.WithCanvasWorkspace(logger, canvasForLog(canvasID))
	}
	logger.Errorf("Error processing node execution - execution=%s: %v", executionID, err)
	return err
}

func canvasForLog(canvasID uuid.UUID) *models.Canvas {
	return unscopedCanvas(database.Conn(), canvasID)
}

func unscopedCanvas(tx *gorm.DB, canvasID uuid.UUID) *models.Canvas {
	canvas, err := models.FindUnscopedCanvasInTransaction(tx, canvasID)
	if err != nil {
		return nil
	}
	return canvas
}

func (w *NodeExecutor) LockAndProcessNodeExecution(id uuid.UUID) error {
	//
	// For every execution we process, we track the following metrics:
	// - outcome: success, failed, skipped
	// - reason: none, locked, deadlock, not_found, action_error, internal
	// - component: the component name of the node
	//
	start := time.Now()
	metricOutcome := executorOutcomeSuccess
	metricReason := executorReasonNone
	metricComponent := "unknown"
	defer func() {
		telemetry.RecordExecutorWorkerExecution(
			context.Background(),
			time.Since(start),
			metricOutcome,
			metricReason,
			metricComponent,
		)
	}()

	//
	// We track the events produced by the component execution,
	// so we can publish RabbitMQ messages for them.
	//
	newEvents := []models.CanvasEvent{}
	onNewEvents := func(events []models.CanvasEvent) {
		newEvents = append(newEvents, events...)
	}

	//
	// We also track whether memory was modified during the execution so we can
	// broadcast a memory_updated event after the transaction commits.
	//
	var memoryChangedCanvasID uuid.UUID
	onMemoryChanged := func(canvasID uuid.UUID) {
		memoryChangedCanvasID = canvasID
	}

	type pendingRunRef struct {
		workflowID uuid.UUID
		runID      uuid.UUID
	}

	pendingRuns := []pendingRunRef{}
	onPendingRunCreated := func(workflowID, runID uuid.UUID) {
		pendingRuns = append(pendingRuns, pendingRunRef{
			workflowID: workflowID,
			runID:      runID,
		})
	}

	type pendingFactoryWorkOrderUpdate struct {
		factoryID string
		orderID   string
		reason    string
	}
	pendingFactoryWorkOrderUpdates := []pendingFactoryWorkOrderUpdate{}
	onFactoryWorkOrderUpdated := func(factoryID, orderID, reason string) {
		pendingFactoryWorkOrderUpdates = append(pendingFactoryWorkOrderUpdates, pendingFactoryWorkOrderUpdate{
			factoryID: factoryID,
			orderID:   orderID,
			reason:    reason,
		})
	}

	type pendingGitHubPullRequest struct {
		organizationID uuid.UUID
		factoryID      uuid.UUID
		pullRequestID  uuid.UUID
	}
	pendingGitHubPullRequests := []pendingGitHubPullRequest{}
	onGitHubPullRequestRecorded := func(organizationID, factoryID, pullRequestID uuid.UUID) {
		pendingGitHubPullRequests = append(pendingGitHubPullRequests, pendingGitHubPullRequest{
			organizationID: organizationID,
			factoryID:      factoryID,
			pullRequestID:  pullRequestID,
		})
	}

	// Notification payloads are collected during the transaction and
	// published after commit, so no email is sent for rolled-back work.
	pendingWorkOrderNotifications := []messages.FactoryWorkOrderNotificationMessage{}
	onFactoryWorkOrderNotification := func(notification messages.FactoryWorkOrderNotificationMessage) {
		pendingWorkOrderNotifications = append(pendingWorkOrderNotifications, notification)
	}

	pendingFileBindCleanups := []contexts.FileBindCleanup{}
	onFileBindCleanup := func(job contexts.FileBindCleanup) {
		pendingFileBindCleanups = append(pendingFileBindCleanups, job)
	}
	pendingProductAnalytics := []productanalytics.Event{}
	onProductAnalytics := func(event productanalytics.Event) {
		pendingProductAnalytics = append(pendingProductAnalytics, event)
	}

	runCancellations := &RunCancellationNotifier{}

	var processedRunID uuid.UUID
	err := database.Conn().Transaction(func(tx *gorm.DB) error {
		//
		// Try to lock the execution record for update.
		// If we can't, it means another worker is already processing it.
		//
		// We also ensure that the execution is still in pending state,
		// to avoid processing already started or finished executions.
		//
		// Why we need to check the state again:
		//
		// Even though we fetch pending executions in the main loop,
		// there is a race condition where multiple workers might pick the same execution
		// before any of them has a chance to lock it.
		//
		// By checking the state again here, we ensure that only one worker
		// can start processing a given execution.
		//
		// Note: We use SKIP LOCKED to avoid waiting on locked records.
		//

		execution, err := models.LockPendingNodeExecutionInActiveCanvas(tx, id)
		if err != nil {
			w.logger.Debugf("Execution %s already being processed - skipping", id.String())
			metricOutcome = executorOutcomeSkipped
			metricReason = executorReasonLocked
			return ErrRecordLocked
		}
		node, err := models.FindCanvasNode(tx, execution.WorkflowID, execution.NodeID)
		if err != nil {
			metricOutcome = executorOutcomeFailed
			metricReason = classifyAttemptFailure(err, nil)
			return err
		}

		metricComponent = node.ComponentName()
		if models.IsAgentRunnerComponent(metricComponent) {
			processedRunID = execution.RunID
		}
		processErr := w.executeActionNode(tx, execution, node, onNewEvents, onMemoryChanged, onPendingRunCreated, onFactoryWorkOrderUpdated, onFactoryWorkOrderNotification, onGitHubPullRequestRecorded, onFileBindCleanup, onProductAnalytics, runCancellations)
		if processErr != nil {
			metricOutcome = executorOutcomeFailed
			metricReason = classifyAttemptFailure(processErr, execution)
			return processErr
		}

		if execution.Result == models.CanvasNodeExecutionResultFailed {
			metricOutcome = executorOutcomeFailed
			metricReason = classifyAttemptFailure(nil, execution)
		}

		return nil
	})

	if err != nil {
		contexts.ApplyFileBindCleanups(pendingFileBindCleanups, err)
		return err
	}

	contexts.ApplyFileBindCleanups(pendingFileBindCleanups, nil)
	messages.PublishPlanningBoardStatusForRun(database.DB(context.Background()), processedRunID)
	for _, event := range pendingProductAnalytics {
		productanalytics.Capture(event)
	}

	for _, event := range newEvents {
		messages.PublishCanvasEventCreatedMessage(&event)
	}

	for _, pendingRun := range pendingRuns {
		if err := messages.NewCanvasRunMessage(pendingRun.workflowID.String(), pendingRun.runID.String()).PublishPending(); err != nil {
			w.logger.Errorf("failed to publish pending run RabbitMQ message: %v", err)
		}
	}

	if memoryChangedCanvasID != uuid.Nil {
		if err := messages.NewCanvasMemoryUpdatedMessage(memoryChangedCanvasID.String()).PublishMemoryUpdated(); err != nil {
			w.logger.Errorf("failed to publish canvas memory updated RabbitMQ message: %v", err)
		}
	}

	for _, update := range pendingFactoryWorkOrderUpdates {
		if err := messages.PublishFactoryWorkOrderUpdated(update.factoryID, update.orderID, update.reason); err != nil {
			w.logger.Errorf("failed to publish factory work order updated RabbitMQ message: %v", err)
		}
	}

	for _, recorded := range pendingGitHubPullRequests {
		factoryactions.ScheduleFactoryPullRequestMergeabilityRefresh(
			context.Background(),
			w.factoryIntakeDeps(),
			recorded.organizationID,
			recorded.factoryID,
			recorded.pullRequestID,
		)
		factoryactions.StartPullRequestChecks(context.Background(), w.factoryIntakeDeps(), recorded.pullRequestID)
		factoryactions.StartVisualEvidenceCapture(
			context.Background(),
			w.factoryIntakeDeps(),
			recorded.organizationID,
			recorded.factoryID,
			recorded.pullRequestID,
		)
	}

	for _, notification := range pendingWorkOrderNotifications {
		if err := notification.Publish(); err != nil {
			w.logger.Errorf("failed to publish factory work order notification RabbitMQ message: %v", err)
		}
	}

	runCancellations.Publish()

	return nil
}

func (w *NodeExecutor) executeActionNode(
	tx *gorm.DB,
	execution *models.CanvasNodeExecution,
	node *models.CanvasNode,
	onNewEvents func([]models.CanvasEvent),
	onMemoryChanged func(uuid.UUID),
	onPendingRunCreated func(workflowID, runID uuid.UUID),
	onFactoryWorkOrderUpdated func(factoryID, orderID, reason string),
	onFactoryWorkOrderNotification func(messages.FactoryWorkOrderNotificationMessage),
	onGitHubPullRequestRecorded func(organizationID, factoryID, pullRequestID uuid.UUID),
	onFileBindCleanup func(contexts.FileBindCleanup),
	onProductAnalytics func(productanalytics.Event),
	runCancellations *RunCancellationNotifier,
) error {
	logger := logging.WithExecution(
		logging.WithNode(w.logger, *node),
		execution,
	)

	workflow, err := models.FindCanvasWithoutOrgScopeInTransaction(tx, node.WorkflowID)
	if err != nil {
		logger.Errorf("failed to find workflow: %v", err)
		return fmt.Errorf("failed to find workflow: %v", err)
	}
	logger = logging.WithCanvasWorkspace(logger, workflow)

	err = execution.StartInTransaction(tx)
	if err != nil {
		logger.Errorf("failed to start execution: %v", err)
		return fmt.Errorf("failed to start execution: %w", err)
	}

	ref := node.Ref.Data()
	componentName := ""
	if ref.Component != nil {
		componentName = ref.Component.Name
	}
	if frozen := execution.FrozenComponentName(); frozen != "" {
		componentName = frozen
	}
	action, err := workerAction(w.registry, componentName)
	if err != nil {
		logger.Errorf("action %s not found: %v", componentName, err)
		return fmt.Errorf("action %s not found: %w", componentName, err)
	}

	inputEvent, err := models.FindCanvasEventInTransaction(tx, execution.EventID)
	if err != nil {
		logger.Errorf("failed to find input event: %v", err)
		return fmt.Errorf("failed to find input event: %w", err)
	}

	input := inputEvent.Data.Data()

	builder := contexts.NewNodeConfigurationBuilder(tx, execution.WorkflowID).
		WithNodeID(node.NodeID).
		WithRootEvent(&execution.RootEventID).
		WithIncomingEventID(&execution.EventID).
		WithInput(map[string]any{inputEvent.NodeID: input})
	builder = builder.WithRunID(execution.RunID)
	if execution.PreviousExecutionID != nil {
		builder = builder.WithPreviousExecution(execution.PreviousExecutionID)
	}

	network := w.registry.HTTPContextInTransaction(tx)
	ctx := core.ExecutionContext{
		ID:             execution.ID,
		RunID:          execution.RunID,
		WorkflowID:     execution.WorkflowID.String(),
		OrganizationID: workflow.OrganizationID.String(),
		CanvasName:     workflow.Name,
		NodeID:         execution.NodeID,
		NodeName:       node.Name,
		SourceNodeID:   inputEvent.NodeID,
		BaseURL:        w.baseURL,
		Configuration:  execution.Configuration.Data(),
		Data:           input,
		HTTP:           network,
		DialTCP:        network.DialTCP,
		Metadata:       contexts.NewExecutionMetadataContext(tx, execution),
		NodeMetadata:   contexts.NewNodeMetadataContext(tx, node),
		ExecutionState: contexts.NewExecutionStateContext(tx, execution, onNewEvents),
		Requests:       contexts.NewExecutionRequestContext(tx, execution),
		Auth:           contexts.NewAuthReader(tx, workflow.OrganizationID, w.authService, nil),
		Secrets:        contexts.NewSecretsContext(tx, w.registry, workflow.OrganizationID, w.encryptor).WithRun(execution.RunID),
		CanvasMemory: contexts.NewCanvasMemoryContext(tx, execution.WorkflowID).
			WithChangeCallback(func() { onMemoryChanged(execution.WorkflowID) }),
		Webhook:      contexts.NewNodeWebhookContext(context.Background(), tx, w.encryptor, node, w.webhookBaseURL),
		Expressions:  contexts.NewExpressionContext(builder),
		OIDC:         w.oidcProvider,
		Apps:         contexts.NewAppExecutionContext(tx, workflow, node, execution),
		Publications: contexts.NewPublicationContext(tx, workflow.OrganizationID, node, execution),
		Runs:         contexts.NewRunExecutionContext(tx, workflow, node, execution).WithPendingRunCreated(onPendingRunCreated),
		Factory: contexts.NewFactoryContext(tx, workflow, execution).
			WithNewEvents(onNewEvents).
			WithWorkOrderUpdated(onFactoryWorkOrderUpdated).
			WithWorkOrderNotification(onFactoryWorkOrderNotification).
			WithRunsCancelled(runCancellations.RecordRuns).
			WithGitHubPullRequestRecorded(onGitHubPullRequestRecorded).
			WithFileBindCleanup(onFileBindCleanup).
			WithProductAnalytics(onProductAnalytics).
			WithRemoteImageIngest(w.encryptor, w.registry),
		Usage:     contexts.NewUsageContext(workflow.OrganizationID, execution),
		HostedLLM: contexts.NewHostedLLMContext(tx, w.encryptor, workflow.OrganizationID, workflow.FactoryID),
		RunnerTasks: contexts.NewRunnerTaskContext(
			tx,
			w.encryptor,
			workflow.OrganizationID,
		),
		CodexSubscription:  contexts.NewCodexSubscriptionContext(tx, workflow, execution.RunID, w.encryptor),
		ClaudeSubscription: contexts.NewClaudeSubscriptionContext(tx, workflow, execution.RunID),
		Logger:             logger,
	}
	if node.AppInstallationID != nil {
		instance, err := models.FindUnscopedIntegrationInTransaction(tx, *node.AppInstallationID)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				logger.Errorf("integration %s not found", *node.AppInstallationID)
				return ctx.ExecutionState.Fail(models.CanvasNodeExecutionResultReasonError, "integration not found")
			}

			logger.Errorf("failed to find integration: %v", err)
			return fmt.Errorf("failed to find integration: %v", err)
		}

		logger = logging.WithIntegration(logger, *instance)
		ctx.Integration = contexts.NewIntegrationContext(tx, node, instance, w.encryptor, w.registry, onNewEvents)
	}

	ctx.Logger = logger
	if (execution.NodeID == factoryactions.CodeReviewRunner || execution.NodeID == factoryactions.CodeReviewPrepare) && workflow.FactoryID != nil {
		isolated, err := models.IsCodeReviewFixRun(tx, execution.RunID)
		if err != nil {
			return err
		}
		if isolated {
			ctx.IsolatedReviewFix = execution.NodeID == factoryactions.CodeReviewRunner
			ctx.Secrets = contexts.NewSecretsContext(tx, w.registry, workflow.OrganizationID, w.encryptor).WithIsolatedReviewFix()
			if ctx.IsolatedReviewFix {
				factory, err := models.FindFactory(tx, workflow.OrganizationID, *workflow.FactoryID)
				if err != nil {
					return err
				}
				if err := factoryactions.ConfigureIsolatedReviewFix(tx, factory, &ctx); err != nil {
					return failNodeExecution(tx, ctx.ExecutionState, execution.RunID, err)
				}
			}
		}
	}
	if err := billing.AssertOrganizationPaymentMethod(tx, workflow.OrganizationID); err != nil {
		// Only a confirmed missing card fails the node. Temporary verification
		// errors roll back the transaction, so the pending execution is retried.
		if !errors.Is(err, billing.ErrPaymentMethodRequired) {
			return err
		}
		return failNodeExecution(tx, ctx.ExecutionState, execution.RunID, err)
	}
	// Every agent run needs an active paid plan or an open trial. Credit and
	// BYOK keys do not replace the plan. Database failures leave the execution
	// pending for the worker retry.
	if models.IsAgentRunnerComponent(componentName) {
		if err := billing.AssertOrganizationPlanAllowsRuns(tx, workflow.OrganizationID); err != nil {
			if !errors.Is(err, billing.ErrHostedSubscriptionRequired) {
				return err
			}
			return failNodeExecution(tx, ctx.ExecutionState, execution.RunID, err)
		}
	}
	// Recheck saved BYOK configurations immediately before a new runner action.
	// Database failures leave the execution pending for the worker retry.
	if slices.Contains([]string{"runnerClaudeCode", "runnerCodex", "runnerOpenRouter"}, componentName) {
		configuration := execution.Configuration.Data()
		credentials, _ := configuration["credentials"].(map[string]any)
		source, _ := credentials["source"].(string)
		if source == "integration" || source == "secret" {
			provider, _ := configuration["llmProvider"].(string)
			if err := models.RequireOrganizationBYOKAccess(tx, workflow.OrganizationID, provider); err != nil {
				if !errors.Is(err, models.ErrBYOKAccessDenied) {
					return err
				}
				return failNodeExecution(tx, ctx.ExecutionState, execution.RunID, err)
			}
		}
	}
	var executeErr error
	if componentName == models.CursorRunnerComponent {
		executeErr = contexts.PrepareCursorSubscription(tx, &ctx, execution, contexts.NewRunnerTaskContext(tx, w.encryptor, workflow.OrganizationID))
	}
	if executeErr == nil {
		executeErr = contexts.PrepareFactoryAgentContext(tx, &ctx, componentName)
	}
	if executeErr == nil {
		credentials, _ := execution.Configuration.Data()["credentials"].(map[string]any)
		if componentName == models.CursorRunnerComponent || (componentName == "runnerClaudeCode" && credentials["source"] == "subscription") {
			// Roll back the lease and its task together if setup fails before
			// recording the execution. The outer transaction records the failure.
			executeErr = tx.Transaction(func(_ *gorm.DB) error { return action.Execute(ctx) })
		} else {
			executeErr = action.Execute(ctx)
		}
	}
	if err := executeErr; err != nil {
		var busy *models.CodexConnectionBusyError
		if errors.As(err, &busy) {
			// Keep the execution pending while sign-in holds the subscription.
			return err
		}
		logger = withFactoryOrder(logger, tx, execution.RunID)
		logger = withRejectedHostedCredit(logger, workflow.OrganizationID, err)
		logger.Errorf("failed to execute action: %v", err)
		return failNodeExecution(tx, ctx.ExecutionState, execution.RunID, err)
	}

	logger.Info("Action executed successfully")

	return tx.Save(execution).Error
}

// withFactoryOrder adds order_id when the run belongs to a factory step.
// Runs outside a factory step keep the logger unchanged.
func withFactoryOrder(logger *log.Entry, tx *gorm.DB, runID uuid.UUID) *log.Entry {
	step, err := models.FindWorkOrderExecutionForRun(tx, runID)
	if err != nil {
		return logger
	}

	return logger.WithField("order_id", step.WorkOrderID)
}

// withRejectedHostedCredit adds the credit buckets that made the hosted
// check fail. The next log line can then be compared with the billing page.
func withRejectedHostedCredit(logger *log.Entry, orgID uuid.UUID, err error) *log.Entry {
	if logger == nil || !errors.Is(err, billing.ErrHostedCreditEmpty) || orgID == uuid.Nil {
		return logger
	}

	summary, describeErr := billing.DescribeCredit(database.Conn(), orgID)
	if describeErr != nil {
		return logger.WithField("hosted_credit_lookup_error", describeErr.Error())
	}

	return logger.WithFields(log.Fields{
		"remaining_micros":          summary.RemainingMicros,
		"welcome_remaining_micros":  summary.WelcomeRemainingMicros,
		"included_remaining_micros": summary.IncludedRemainingMicros,
		"topup_remaining_micros":    summary.PurchasedRemainingMicros,
		"admin_remaining_micros":    summary.AdminRemainingMicros,
	})
}

// failNodeExecution fails the node execution with the action error. A
// SuperPlane hosted credit error also stores its reason on the factory
// step, so the task shows why it did not run.
func failNodeExecution(tx *gorm.DB, state core.ExecutionStateContext, runID uuid.UUID, err error) error {
	reason := models.WorkOrderExecutionFailureReasonFor(err)
	if reason == "" {
		return state.Fail(models.CanvasNodeExecutionResultReasonError, err.Error())
	}

	if err := models.RecordWorkOrderExecutionFailureReason(tx, runID, reason); err != nil {
		return fmt.Errorf("failed to record factory step failure reason: %w", err)
	}

	return state.Fail(models.CanvasNodeExecutionResultReasonError, models.SuperPlaneRunnerReadinessMessage(err))
}

const (
	executorOutcomeSuccess = "success"
	executorOutcomeFailed  = "failed"
	executorOutcomeSkipped = "skipped"

	executorReasonNone     = "none"
	executorReasonLocked   = "locked"
	executorReasonDeadlock = "deadlock"
	executorReasonNotFound = "not_found"
	executorReasonInternal = "internal"
)

func classifyProcessError(err error) string {
	if err == nil {
		return executorReasonNone
	}

	if errors.Is(err, ErrRecordLocked) {
		return executorReasonLocked
	}

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return executorReasonNotFound
	}

	if isDeadlockError(err) {
		return executorReasonDeadlock
	}

	return executorReasonInternal
}

func classifyAttemptFailure(err error, execution *models.CanvasNodeExecution) string {
	if err == nil {
		if execution == nil {
			return executorReasonNone
		}
		return classifyExecutionFailure(execution)
	}

	if reason := classifyProcessError(err); reason != executorReasonInternal {
		return reason
	}

	if execution != nil {
		if isDeadlockMessage(execution.ResultMessage) {
			return executorReasonDeadlock
		}
		if execution.Result == models.CanvasNodeExecutionResultFailed {
			return classifyExecutionFailure(execution)
		}
	}

	return executorReasonInternal
}

func classifyExecutionFailure(execution *models.CanvasNodeExecution) string {
	if execution.Result != models.CanvasNodeExecutionResultFailed {
		return executorReasonNone
	}

	if isDeadlockMessage(execution.ResultMessage) {
		return executorReasonDeadlock
	}

	return execution.ResultReason
}

func isDeadlockError(err error) bool {
	for err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			return true
		}
		if isDeadlockMessage(err.Error()) {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func isDeadlockMessage(message string) bool {
	return strings.Contains(message, "deadlock detected") || strings.Contains(message, "40P01")
}
