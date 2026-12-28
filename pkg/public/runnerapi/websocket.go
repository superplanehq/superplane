package runnerapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	log "github.com/sirupsen/logrus"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	runnerHelloTimeout       = 15 * time.Second
	runnerReadTimeout        = 60 * time.Second
	runnerWriteTimeout       = 10 * time.Second
	runnerPingInterval       = 20 * time.Second
	runnerMessageLimit       = 2 * 1024 * 1024
	runnerTaskCompletionWait = 5 * time.Second
)

var runnerUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return strings.TrimSpace(r.Header.Get("Origin")) == ""
	},
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
}

type runnerConnection struct {
	socket              *websocket.Conn
	mu                  sync.Mutex
	capabilities        []string
	offeredTask         string
	offeredLogRedaction *taskLogRedaction
}

func (c *runnerConnection) write(message any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.socket.SetWriteDeadline(time.Now().Add(runnerWriteTimeout))
	return c.socket.WriteJSON(message)
}

func (s *Server) connectRunner(w http.ResponseWriter, r *http.Request) {
	authenticatedRunner, ok := runnerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "runner credential is required")
		return
	}

	socket, err := runnerUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	connection := &runnerConnection{socket: socket}
	defer socket.Close()
	socket.SetReadLimit(runnerMessageLimit)
	_ = socket.SetReadDeadline(time.Now().Add(runnerHelloTimeout))

	var hello helloMessage
	if err := socket.ReadJSON(&hello); err != nil || hello.Type != messageTypeHello {
		_ = connection.write(protocolErrorMessage{
			Type:    messageTypeError,
			Code:    "hello_required",
			Message: "the first runner message must be hello",
		})
		return
	}

	fleet, err := models.FindRunnerFleet(database.DB(r.Context()), authenticatedRunner.FleetID)
	if err != nil ||
		hello.RunnerID != authenticatedRunner.ID.String() ||
		hello.FleetID != fleet.Slug ||
		hello.Version != authenticatedRunner.RunnerVersion {
		_ = connection.write(protocolErrorMessage{
			Type:    messageTypeError,
			Code:    "identity_mismatch",
			Message: "runner identity does not match its credential",
		})
		return
	}
	var fleetScope string
	connection.capabilities = hello.Capabilities
	if telemetry.MetricsEnabled() {
		fleetScope, err = fleet.MetricScope(database.DB(r.Context()))
		if err != nil {
			log.WithError(err).WithField("fleet_id", fleet.Slug).Warn("Failed to find runner fleet metric scope")
		}
	}

	connectionID := uuid.New()
	if err := authenticatedRunner.OpenConnection(database.DB(r.Context()), connectionID, time.Now()); err != nil {
		_ = connection.write(protocolErrorMessage{
			Type:    messageTypeError,
			Code:    "connection_rejected",
			Message: "runner connection was rejected",
		})
		return
	}
	s.trackConnection(authenticatedRunner.ID, connection)
	defer s.untrackConnection(authenticatedRunner.ID, connection)
	defer func() {
		_ = authenticatedRunner.CloseConnection(database.DB(r.Context()), connectionID, time.Now())
	}()

	if err := s.reconcileRunnerConnection(
		r.Context(),
		connection,
		authenticatedRunner,
		connectionID,
		hello.CurrentTaskID,
		fleet.Slug,
		fleetScope,
	); err != nil {
		s.writeConnectionError(connection, err, "")
		return
	}

	stopPings := make(chan struct{})
	defer close(stopPings)
	go s.sendRunnerPings(connection, stopPings)

	_ = socket.SetReadDeadline(time.Now().Add(runnerReadTimeout))
	for {
		_, raw, err := socket.ReadMessage()
		if err != nil {
			return
		}
		_ = socket.SetReadDeadline(time.Now().Add(runnerReadTimeout))

		var envelope messageEnvelope
		if err := json.Unmarshal(raw, &envelope); err != nil {
			s.writeConnectionError(connection, errInvalidRunnerMessage, "")
			continue
		}

		switch envelope.Type {
		case messageTypeTaskReceived:
			var receipt taskControlMessage
			if err := json.Unmarshal(raw, &receipt); err != nil || connection.offeredTask == "" || receipt.TaskID != connection.offeredTask {
				s.writeConnectionError(connection, errInvalidRunnerMessage, "")
				return
			}
			if err := s.reconcileRunnerConnection(r.Context(), connection, authenticatedRunner, connectionID, receipt.TaskID, fleet.Slug, fleetScope); err != nil {
				s.writeConnectionError(connection, err, "")
				return
			}
			connection.offeredTask = ""
			connection.offeredLogRedaction = nil
		case messageTypePong:
			if err := authenticatedRunner.TouchConnection(
				database.DB(r.Context()),
				connectionID,
				time.Now(),
			); err != nil {
				return
			}
			if connection.offeredTask != "" {
				continue
			}
			if authenticatedRunner.State == models.RunnerStateBusy {
				active, err := authenticatedRunner.FindActiveTask(database.DB(r.Context()))
				if err != nil {
					return
				}
				if active.CancelRequestedAt != nil {
					if err := connection.write(taskControlMessage{Type: messageTypeCancel, TaskID: active.ID.String()}); err != nil {
						return
					}
				}
				continue
			}
			if err := s.reconcileRunnerConnection(
				r.Context(),
				connection,
				authenticatedRunner,
				connectionID,
				"",
				fleet.Slug,
				fleetScope,
			); err != nil {
				s.writeConnectionError(connection, err, "")
				return
			}
		case messageTypeShutdownRequest:
			var shutdown shutdownRequestMessage
			if err := json.Unmarshal(raw, &shutdown); err != nil {
				s.writeConnectionError(connection, errInvalidRunnerMessage, "")
				continue
			}
			taskID, shouldShutdown, err := s.requestRunnerShutdown(
				r.Context(),
				authenticatedRunner,
				connectionID,
				shutdown,
			)
			if err != nil {
				s.writeConnectionError(connection, err, shutdown.RequestID)
				continue
			}
			if shouldShutdown {
				_ = connection.write(typedMessage{Type: messageTypeShutdown})
				return
			}
			if err := connection.write(taskControlMessage{
				Type:      messageTypeCancel,
				TaskID:    taskID.String(),
				RequestID: shutdown.RequestID,
				Reason:    shutdown.Reason,
			}); err != nil {
				return
			}
		case messageTypeComplete:
			var complete completeMessage
			if err := json.Unmarshal(raw, &complete); err != nil {
				s.writeConnectionError(connection, errInvalidRunnerMessage, "")
				continue
			}
			if err := s.completeRunnerTask(
				r.Context(),
				authenticatedRunner,
				connectionID,
				complete,
				fleet.Slug,
				fleetScope,
			); err != nil {
				s.writeConnectionError(connection, err, complete.RequestID)
				continue
			}
			if err := connection.write(ackMessage{
				Type:      messageTypeAck,
				RequestID: complete.RequestID,
			}); err != nil {
				return
			}
			if authenticatedRunner.State == models.RunnerStateTerminated {
				_ = connection.write(typedMessage{Type: messageTypeShutdown})
				return
			}
			if err := s.reconcileRunnerConnection(
				r.Context(),
				connection,
				authenticatedRunner,
				connectionID,
				"",
				fleet.Slug,
				fleetScope,
			); err != nil {
				s.writeConnectionError(connection, err, "")
				return
			}
		default:
			s.writeConnectionError(connection, errInvalidRunnerMessage, "")
		}
	}
}

func (s *Server) requestRunnerShutdown(
	ctx context.Context,
	runner *models.Runner,
	connectionID uuid.UUID,
	request shutdownRequestMessage,
) (uuid.UUID, bool, error) {
	if _, err := uuid.Parse(request.RequestID); err != nil ||
		request.Reason != shutdownReasonSignal {
		return uuid.Nil, false, errInvalidRunnerMessage
	}
	reportedTaskID, err := optionalRunnerTaskID(request.CurrentTaskID)
	if err != nil {
		return uuid.Nil, false, errInvalidRunnerMessage
	}

	var taskID uuid.UUID
	var shouldShutdown bool
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := models.FindRunner(tx, runner.ID)
		if err != nil {
			return err
		}
		*runner = *current
		if runner.CurrentConnectionID == nil || *runner.CurrentConnectionID != connectionID {
			return models.ErrRunnerConnectionReplaced
		}
		if runner.State == models.RunnerStateTerminated {
			shouldShutdown = true
			return nil
		}
		if runner.State == models.RunnerStateIdle && reportedTaskID == nil {
			if err := runner.Terminate(tx, models.RunnerTerminationInterrupted); err != nil {
				return err
			}
			shouldShutdown = true
			return nil
		}
		if reportedTaskID == nil || !runner.Ephemeral {
			return errRunnerStateMismatch
		}
		task, err := runner.FindActiveTask(tx)
		if err != nil || task.ID != *reportedTaskID {
			return errRunnerStateMismatch
		}
		if err := task.RequestCancel(tx, time.Now()); err != nil {
			return err
		}
		taskID = task.ID
		return nil
	})
	return taskID, shouldShutdown, err
}

var (
	errInvalidRunnerMessage  = errors.New("runner message is invalid")
	errRunnerUpgradeRequired = errors.New("runner upgrade required")
	errRunnerStateMismatch   = errors.New("runner state does not match durable state")
)

func (s *Server) reconcileRunnerConnection(
	ctx context.Context,
	connection *runnerConnection,
	runner *models.Runner,
	connectionID uuid.UUID,
	reportedTaskID string,
	fleetSlug, fleetScope string,
) error {
	var task *models.RunnerTask
	var shouldSendTask bool
	var shouldStartTask bool
	var shouldConfirmStart bool
	var shouldShutdown bool
	var shouldCancel bool
	var reservedTask *models.RunnerTask
	var reservation models.RunnerTaskReservationResult

	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := models.FindRunner(tx, runner.ID)
		if err != nil {
			return err
		}
		*runner = *current
		if runner.CurrentConnectionID == nil || *runner.CurrentConnectionID != connectionID {
			return models.ErrRunnerConnectionReplaced
		}

		reportedID, err := optionalRunnerTaskID(reportedTaskID)
		if err != nil {
			return errInvalidRunnerMessage
		}
		active, activeErr := runner.FindActiveTask(tx)

		if runner.State == models.RunnerStateTerminated {
			if reportedID == nil {
				shouldShutdown = true
				return nil
			}
			terminal, findErr := models.FindRunnerTask(tx, *reportedID)
			if findErr != nil || terminal.RunnerID == nil || *terminal.RunnerID != runner.ID {
				return errRunnerStateMismatch
			}
			return nil
		}

		if reportedID != nil {
			if errors.Is(activeErr, models.ErrRunnerTaskNotFound) {
				terminal, findErr := models.FindRunnerTask(tx, *reportedID)
				if findErr == nil &&
					terminal.RunnerID != nil &&
					*terminal.RunnerID == runner.ID &&
					terminal.IsTerminal() {
					task = terminal
					return nil
				}
			}
			if activeErr != nil || active.ID != *reportedID {
				return errRunnerStateMismatch
			}
			if active.State == models.RunnerTaskStateReserved {
				shouldStartTask = true
			}
			shouldConfirmStart = slices.Contains(connection.capabilities, api.RunnerTaskReceiptCapability)
			task = active
			shouldCancel = active.CancelRequestedAt != nil
			return nil
		}

		switch {
		case activeErr == nil && active.State == models.RunnerTaskStateRunning:
			return errRunnerStateMismatch
		case activeErr == nil:
			task = active
		case errors.Is(activeErr, models.ErrRunnerTaskNotFound):
			if runner.State != models.RunnerStateIdle {
				return errRunnerStateMismatch
			}
			reservation, err = runner.ReserveNextTask(tx)
			if err != nil {
				return err
			}
			task = reservation.Task
			reservedTask = task
		default:
			return activeErr
		}
		shouldSendTask = task != nil
		return nil
	})
	if err != nil {
		return err
	}
	if reservedTask != nil {
		telemetry.RecordRunnerTaskQueueDuration(ctx, reservedTask, fleetSlug, fleetScope)
		messages.PublishPlanningRunnerStatus(database.DB(ctx), reservedTask)
	}
	messages.PublishRunnerTaskRejections(database.DB(ctx), reservation)
	if s.nodeRequestExecutor != nil {
		for _, failedTask := range reservation.FailedTasks {
			go s.waitForTaskExecutionRequest(context.WithoutCancel(ctx), failedTask)
		}
	}

	var payload []byte
	var stored runneraction.StoredRunnerTaskPayload
	var spec api.TaskPayload
	if shouldSendTask || shouldStartTask || shouldConfirmStart {
		payload, err = s.encryptor.Decrypt(ctx, task.PayloadCiphertext, []byte(task.ID.String()))
		if err != nil {
			return fmt.Errorf("decrypt runner task payload: %w", err)
		}
		if json.Unmarshal(payload, &stored) != nil {
			return errors.New("runner task payload is invalid")
		}
		spec = stored.TaskPayload
		if shouldSendTask && (stored.CodexPublication != nil || len(stored.CodexRefinementCredentials) > 0) {
			// A retry must never send the server's historical redaction values.
			payload, err = json.Marshal(spec)
			if err != nil {
				return err
			}
		}
		lease, err := models.FindCursorRunLease(database.DB(ctx), task.ID)
		if err != nil {
			return err
		}
		if spec.CursorSubscription != (lease != nil) || (spec.CursorSubscription && !validCursorTask(spec, task.ID)) {
			return models.ErrCursorRunIneligible
		}
		if spec.CursorSubscription && (!slices.Contains(connection.capabilities, api.CursorSubscriptionCapability) ||
			!slices.Contains(connection.capabilities, api.RunnerTaskReceiptCapability) ||
			!slices.Contains(connection.capabilities, api.RunnerTokenRotationCapability)) {
			return errRunnerUpgradeRequired
		}
	}
	if shouldStartTask {
		if err := s.initializeTaskLogs(ctx, task.ID); err != nil {
			return err
		}
		if err := s.startRunnerTask(ctx, runner, task.ID, connectionID, connection.offeredLogRedaction); err != nil {
			return err
		}
	}
	if shouldShutdown {
		return connection.write(typedMessage{Type: messageTypeShutdown})
	}
	if shouldCancel {
		if err := connection.write(taskControlMessage{Type: messageTypeCancel, TaskID: task.ID.String()}); err != nil {
			return err
		}
	}
	if shouldConfirmStart {
		return connection.write(taskControlMessage{Type: messageTypeTaskStarted, TaskID: task.ID.String()})
	}
	if !shouldSendTask {
		return nil
	}

	var untrackedCodexCredentials bool
	if spec.CursorSubscription {
		err = cursorTransaction(database.DB(ctx), func(tx *gorm.DB) error {
			lease, err := models.FindCursorRunLease(tx, task.ID)
			if err != nil {
				return err
			}
			if lease == nil {
				return models.ErrCursorRunIneligible
			}
			return lease.RequireDelivery(tx, task, runner)
		})
	} else {
		payload, untrackedCodexCredentials, err = s.refreshSubscriptionTaskToken(ctx, task, payload, stored)
	}
	if models.IsPermanentSubscriptionAdmissionError(err) {
		db := database.DB(ctx)
		rejected, err := models.RejectRunnerTaskWithInvalidSubscription(db, task.ID, &runner.ID)
		if err != nil {
			return err
		}
		messages.PublishRunnerTaskRejections(db, rejected)
		if s.nodeRequestExecutor != nil && len(rejected.FailedTasks) > 0 {
			go s.waitForTaskExecutionRequest(context.WithoutCancel(ctx), rejected.FailedTasks[0])
		}
		return nil
	}
	if err != nil {
		return err
	}
	managedCredentials := len(spec.Authorization) > 0 || spec.ClaudeSubscription || spec.CursorSubscription
	hasReceipt := slices.Contains(connection.capabilities, api.RunnerTaskReceiptCapability)
	codexSubscription := runneraction.UsesCodexSubscription(spec.Environment)
	// A Codex task must not fetch credentials before its log lifecycle exists.
	confirmReceipt := managedCredentials || isClaudeConnectionTask(spec) || (codexSubscription && hasReceipt)
	if confirmReceipt && !hasReceipt {
		return errRunnerUpgradeRequired
	}
	if managedCredentials && !slices.Contains(connection.capabilities, api.RunnerTokenRotationCapability) {
		return errRunnerUpgradeRequired
	}
	if spec.ClaudeSubscription && !slices.Contains(connection.capabilities, api.ClaudeSubscriptionProxyCapability) {
		return errRunnerUpgradeRequired
	}
	if spec.IsolateRefinementEnv && !slices.Contains(connection.capabilities, api.RefinementEnvironmentCapability) {
		return errRunnerUpgradeRequired
	}
	if spec.IsolateRefinementEnv && runneraction.UsesCodexSubscription(spec.Environment) &&
		!slices.Contains(connection.capabilities, api.CodexRefinementCapability) {
		return errRunnerUpgradeRequired
	}
	if err := s.initializeTaskLogs(ctx, task.ID); err != nil {
		return err
	}
	ciphertext, err := runnerlogs.SealRedaction(ctx, s.encryptor, task.ID, payload)
	if err != nil {
		return fmt.Errorf("prepare runner log redaction: %w", err)
	}
	redaction := &taskLogRedaction{
		ciphertext:      ciphertext,
		containsSecrets: len(ciphertext) > 0 || managedCredentials,
		wholeLines:      slices.Contains(connection.capabilities, api.RunnerWholeLogLinesCapability),
		restricted:      untrackedCodexCredentials || (codexSubscription && !hasReceipt),
	}
	if err := connection.write(taskMessage{
		Type:           messageTypeTask,
		Task:           json.RawMessage(payload),
		ConfirmReceipt: confirmReceipt,
	}); err != nil {
		return err
	}
	if confirmReceipt {
		// Keep the task reserved until receipt so runner callbacks see a running task.
		connection.offeredTask = task.ID.String()
		connection.offeredLogRedaction = redaction
		return nil
	}

	return s.startRunnerTask(ctx, runner, task.ID, connectionID, redaction)
}

type taskLogRedaction struct {
	ciphertext      []byte
	containsSecrets bool
	wholeLines      bool
	restricted      bool
}

func (s *Server) startRunnerTask(
	ctx context.Context,
	runner *models.Runner,
	taskID uuid.UUID,
	connectionID uuid.UUID,
	redaction *taskLogRedaction,
) error {
	var startedTask *models.RunnerTask
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		currentRunner, err := models.FindRunner(tx.Clauses(clause.Locking{Strength: "UPDATE"}), runner.ID)
		if err != nil {
			return err
		}
		currentTask, err := models.FindRunnerTask(tx, taskID)
		if err != nil {
			return err
		}
		if currentRunner.CurrentConnectionID == nil ||
			*currentRunner.CurrentConnectionID != connectionID {
			return models.ErrRunnerConnectionReplaced
		}
		if err := currentTask.Start(tx, currentRunner, s.activeLogStoreName, time.Now()); err != nil {
			return err
		}
		// A reconnect can acknowledge a delivery from another server. Only the
		// server that prepared the delivered payload can classify its logs.
		if err := prepareStartedTaskLogs(tx, currentTask, redaction); err != nil {
			return err
		}
		startedTask = currentTask
		*runner = *currentRunner
		return nil
	})
	if err != nil {
		return err
	}
	messages.PublishPlanningBoardStatusForTask(database.DB(ctx), startedTask)
	return nil
}

func prepareStartedTaskLogs(tx *gorm.DB, task *models.RunnerTask, redaction *taskLogRedaction) error {
	if redaction == nil {
		return nil
	}
	if !redaction.restricted && (!redaction.containsSecrets || redaction.wholeLines) {
		return task.ClassifyLogs(tx, redaction.ciphertext, redaction.containsSecrets)
	}
	// Keep legacy access rules when full credential redaction is not possible.
	if len(redaction.ciphertext) > 0 {
		return task.SaveLogRedaction(tx, redaction.ciphertext)
	}
	return nil
}

func (s *Server) initializeTaskLogs(ctx context.Context, taskID uuid.UUID) error {
	store := runnerlogs.Current()
	if store == nil || store.Name() != s.activeLogStoreName {
		return models.ErrRunnerTaskLogStoreRequired
	}
	return store.Initialize(ctx, taskID)
}

func (s *Server) completeRunnerTask(
	ctx context.Context,
	runner *models.Runner,
	connectionID uuid.UUID,
	complete completeMessage,
	fleetSlug, fleetScope string,
) error {
	if _, err := uuid.Parse(complete.RequestID); err != nil {
		return errInvalidRunnerMessage
	}
	taskID, err := uuid.Parse(complete.TaskID)
	if err != nil {
		return errInvalidRunnerMessage
	}
	if len(complete.Result) > 0 && !json.Valid(complete.Result) {
		return errInvalidRunnerMessage
	}

	hash, err := completionHash(complete)
	if err != nil {
		return errInvalidRunnerMessage
	}

	var completedTask *models.RunnerTask
	var completedNow bool
	var loginConnections []models.FactoryCodexConnection
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock the runner before the task. Read credential history and log state
		// only after outstanding issuance writes have committed.
		currentRunner, err := models.FindRunner(tx.Clauses(clause.Locking{Strength: "UPDATE"}), runner.ID)
		if err != nil {
			return err
		}
		if currentRunner.CurrentConnectionID == nil ||
			*currentRunner.CurrentConnectionID != connectionID {
			return models.ErrRunnerConnectionReplaced
		}
		task, err := models.FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE"}), taskID)
		if err != nil {
			return err
		}
		if task.RunnerID == nil || *task.RunnerID != currentRunner.ID {
			return models.ErrRunnerTaskNotCompletable
		}
		lease, err := models.FindCodexLeaseByTask(tx, task.ID)
		if err != nil {
			return err
		}
		if lease.Login() {
			connection, err := models.FindFactoryCodexConnectionByID(tx, lease.ConnectionID)
			if err != nil {
				return err
			}
			loginConnections = append(loginConnections, *connection)
		}
		if !task.IsTerminal() && !lease.Login() {
			complete.Result, complete.Error = s.redactTaskCompletion(tx, task, complete)
		}
		if task.State == models.RunnerTaskStateRunning && task.HasUnclassifiedLogs() {
			lifecycle, err := task.FindLifecycle(tx)
			if err != nil {
				return err
			}
			if _, err := s.ensureLogRedaction(tx, task, lifecycle); err != nil {
				return fmt.Errorf("retain runner log redaction: %w", err)
			}
		}
		completedNow, err = task.Complete(
			tx,
			currentRunner,
			hash,
			datatypes.JSON(complete.Result),
			complete.ExitCode,
			complete.Error,
			complete.Canceled,
			time.Now(),
		)
		if err != nil {
			return err
		}
		completedTask = task
		*runner = *currentRunner
		return nil
	})
	if err != nil {
		return err
	}
	if completedNow {
		messages.PublishCodexConnectionChanges(database.DB(ctx), loginConnections)
		telemetry.RecordRunnerTaskExecutionDuration(ctx, completedTask, fleetSlug, fleetScope)
		messages.PublishPlanningRunnerStatus(database.DB(ctx), completedTask)
	}
	// The task result must be committed before its execution request reads it.
	// Failures leave the scheduled request available as a fallback.
	if s.nodeRequestExecutor == nil {
		return nil
	}
	s.waitForTaskExecutionRequest(ctx, completedTask)
	return nil
}

func (s *Server) waitForTaskExecutionRequest(ctx context.Context, task *models.RunnerTask) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Task completion is durable. Request processing must survive the runner
		// disconnecting after its acknowledgement, including during slow cleanup.
		if err := s.runTaskExecutionRequest(context.WithoutCancel(ctx), task); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			log.WithError(err).WithField("task", task.ID).Error("Failed to process runner task completion request")
		}
	}()

	timer := time.NewTimer(runnerTaskCompletionWait)
	defer timer.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-timer.C:
		log.WithField("task", task.ID).Warn("Runner task completion request continues in the background")
	}
}

func (s *Server) runTaskExecutionRequest(ctx context.Context, task *models.RunnerTask) error {
	db := database.DB(ctx)
	execution, err := task.FindExecution(db)
	if err != nil {
		return fmt.Errorf("find task execution: %w", err)
	}
	request, err := execution.FindPendingRequest(db)
	if err != nil {
		return fmt.Errorf("find pending execution request: %w", err)
	}
	return s.nodeRequestExecutor.RunNow(*request)
}

func completionHash(complete completeMessage) (string, error) {
	value := struct {
		TaskID   string          `json:"task_id"`
		ExitCode int32           `json:"exit_code"`
		Error    string          `json:"error,omitempty"`
		Result   json.RawMessage `json:"result,omitempty"`
		Canceled bool            `json:"canceled,omitempty"`
	}{
		TaskID:   complete.TaskID,
		ExitCode: complete.ExitCode,
		Error:    complete.Error,
		Result:   complete.Result,
		Canceled: complete.Canceled,
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func optionalRunnerTaskID(value string) (*uuid.UUID, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	id, err := uuid.Parse(value)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (s *Server) sendRunnerPings(connection *runnerConnection, stop <-chan struct{}) {
	ticker := time.NewTicker(runnerPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := connection.write(typedMessage{Type: messageTypePing}); err != nil {
				_ = connection.socket.Close()
				return
			}
		case <-stop:
			return
		}
	}
}

func (s *Server) writeConnectionError(
	connection *runnerConnection,
	err error,
	requestID string,
) {
	code := "internal_error"
	message := "runner operation failed"
	switch {
	case errors.Is(err, errRunnerUpgradeRequired):
		code = "runner_upgrade_required"
		message = "Upgrade the runner to support short-lived tool credentials"
	case errors.Is(err, errInvalidRunnerMessage):
		code = "invalid_message"
		message = "runner message is invalid"
	case errors.Is(err, errRunnerStateMismatch),
		errors.Is(err, models.ErrRunnerTaskNotStartable),
		errors.Is(err, models.ErrRunnerTaskNotCompletable):
		code = "state_mismatch"
		message = "runner state does not match durable state"
	case errors.Is(err, models.ErrRunnerTaskCompletionConflict):
		code = "completion_conflict"
		message = "task already has a different terminal result"
	case errors.Is(err, models.ErrRunnerConnectionReplaced):
		code = "connection_replaced"
		message = "another connection replaced this runner connection"
	}
	_ = connection.write(protocolErrorMessage{
		Type:      messageTypeError,
		Code:      code,
		Message:   message,
		RequestID: requestID,
	})
}
