package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RunnerTaskBackendLegacy     = "legacy"
	RunnerTaskBackendIntegrated = "integrated"

	RunnerTaskStatePending   = "pending"
	RunnerTaskStateQueued    = "queued"
	RunnerTaskStateReserved  = "reserved"
	RunnerTaskStateRunning   = "running"
	RunnerTaskStateSucceeded = "succeeded"
	RunnerTaskStateFailed    = "failed"
	RunnerTaskStateCanceled  = "canceled"
	RunnerTaskStateLost      = "lost"

	RunnerTaskLogStateActive     = "active"
	RunnerTaskLogStateArchivable = "archivable"
	RunnerTaskLogStateArchiving  = "archiving"
	RunnerTaskLogStateArchived   = "archived"
)

const runnerTaskReservationAttemptLimit = 10

var (
	ErrRunnerTaskNotFound           = errors.New("runner task not found")
	ErrRunnerTaskNotReservable      = errors.New("runner task is not available for reservation")
	ErrRunnerTaskFleetMismatch      = errors.New("runner task fleet does not match runner fleet")
	ErrRunnerTaskBackendMismatch    = errors.New("runner task does not use the integrated backend")
	ErrRunnerTaskAlreadyAssigned    = errors.New("runner task already has a runner")
	ErrRunnerTaskNotStartable       = errors.New("runner task is not available to start")
	ErrRunnerTaskNotCompletable     = errors.New("runner task is not available to complete")
	ErrRunnerTaskLogStoreRequired   = errors.New("runner task active log store is required")
	ErrRunnerTaskCompletionConflict = errors.New("runner task has a different terminal result")
	ErrTaskLogLifecycleNotFound     = errors.New("runner task log lifecycle not found")
	ErrTaskLogChunkSequenceConflict = errors.New("runner task log chunk sequence is not next")
	ErrTaskLogLifecycleClosed       = errors.New("runner task log lifecycle is closed")
)

/*
 * RunnerTask is the durable execution unit assigned to one fleet runner.
 */
type RunnerTask struct {
	ID                uuid.UUID
	OrganizationID    uuid.UUID
	FleetID           uuid.UUID
	RunnerID          *uuid.UUID
	Backend           string
	State             string
	Result            datatypes.JSON
	ExitCode          *int32
	ErrorMessage      *string
	CancelRequestedAt *time.Time
	QueuedAt          time.Time
	ReadyAt           *time.Time
	ReservedAt        *time.Time
	StartedAt         *time.Time
	FinishedAt        *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time

	/*
	 * PayloadCiphertext protects task inputs, which can contain credentials and other secrets.
	 * Terminal transitions discard it; nil represents SQL NULL.
	 */
	PayloadCiphertext []byte
	// Nil means log redaction was not confirmed at dispatch.
	LogContainsSecrets *bool

	/*
	 * CompletionHash makes runner completion idempotent across reconnects.
	 * The WebSocket request ID only correlates an in-flight acknowledgement,
	 * while this hash detects a retry with the same terminal task result.
	 */
	CompletionHash *string
}

// RunnerTaskReservationResult carries changes that callers publish after commit.
type RunnerTaskReservationResult struct {
	Task             *RunnerTask
	FailedTasks      []*RunnerTask
	LoginConnections []FactoryCodexConnection
}

// FindExecution resolves the execution that created this task through its KV.
func (t *RunnerTask) FindExecution(tx *gorm.DB) (*CanvasNodeExecution, error) {
	var execution CanvasNodeExecution
	query := tx.Model(&CanvasNodeExecution{}).
		Select("workflow_node_executions.*").
		Joins(`JOIN workflow_node_execution_kvs kv ON kv.execution_id = workflow_node_executions.id
			AND kv.workflow_id = workflow_node_executions.workflow_id AND kv.node_id = workflow_node_executions.node_id`).
		Where("kv.key = ? AND kv.value = ?", "task_id", t.ID.String())
	err := withActiveCanvas(query, "workflow_node_executions.workflow_id").
		Where("workflows.organization_id = ?", t.OrganizationID).
		First(&execution).Error
	if err != nil {
		return nil, err
	}
	return &execution, nil
}

func FindRunnerTask(tx *gorm.DB, id uuid.UUID) (*RunnerTask, error) {
	var task RunnerTask
	err := tx.Where("id = ?", id).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRunnerTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

func (t *RunnerTask) UpdateRunningPayload(tx *gorm.DB, ciphertext []byte) error {
	return t.updatePayload(tx.Where("state = ?", RunnerTaskStateRunning), ciphertext)
}

func (t *RunnerTask) UpdateReservedPayload(tx *gorm.DB, ciphertext []byte) error {
	if t.RunnerID == nil {
		return ErrRunnerTaskNotCompletable
	}
	return t.updatePayload(tx.Where("state = ? AND runner_id = ?", RunnerTaskStateReserved, *t.RunnerID), ciphertext)
}

func (t *RunnerTask) updatePayload(tx *gorm.DB, ciphertext []byte) error {
	result := tx.Model(t).
		Where("cancel_requested_at IS NULL AND payload_ciphertext = ?", t.PayloadCiphertext).
		UpdateColumn("payload_ciphertext", ciphertext)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRunnerTaskNotCompletable
	}
	t.PayloadCiphertext = ciphertext
	return nil
}

// FindActiveRunnerTaskForExecution binds a legacy token to a unique running task.
func FindActiveRunnerTaskForExecution(tx *gorm.DB, orgID, runID, executionID uuid.UUID) (*RunnerTask, error) {
	query := tx.Model(&RunnerTask{}).Distinct("runner_tasks.*").
		Joins("JOIN workflow_node_execution_kvs kv ON kv.key = 'task_id' AND kv.value = runner_tasks.id::text").
		Joins("JOIN workflow_node_executions e ON e.id = kv.execution_id AND e.workflow_id = kv.workflow_id AND e.node_id = kv.node_id").
		Where("e.run_id = ? AND e.state = ? AND runner_tasks.organization_id = ?", runID, CanvasNodeExecutionStateStarted, orgID).
		Where("runner_tasks.state = ? AND runner_tasks.cancel_requested_at IS NULL", RunnerTaskStateRunning)
	if executionID != uuid.Nil {
		query = query.Where("e.id = ?", executionID)
	}
	var tasks []RunnerTask
	if err := query.Limit(2).Find(&tasks).Error; err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, ErrRunnerTaskNotFound
	}
	if len(tasks) != 1 {
		return nil, errors.New("multiple active runner tasks match the execution")
	}
	return &tasks[0], nil
}

func (t *RunnerTask) CanCancelImmediately() bool {
	return t.RunnerID == nil && (t.State == RunnerTaskStatePending || t.State == RunnerTaskStateQueued)
}

func (t *RunnerTask) IsTerminal() bool {
	switch t.State {
	case RunnerTaskStateSucceeded,
		RunnerTaskStateFailed,
		RunnerTaskStateCanceled,
		RunnerTaskStateLost:
		return true
	default:
		return false
	}
}

func (t *RunnerTask) HasUnclassifiedLogs() bool {
	return t.Backend != RunnerTaskBackendIntegrated || t.LogContainsSecrets == nil
}

func (t *RunnerTask) IsWaitingForLogs() bool {
	return t.Backend == RunnerTaskBackendIntegrated && t.StartedAt == nil && !t.IsTerminal() && t.State != RunnerTaskStateRunning
}

/*
 * RequestCancel is idempotent.
 * Pending and queued tasks can be canceled immediately because no runner has observed them.
 * Assigned tasks retain their state and expose a cancellation request to the connected runner.
 */
func (t *RunnerTask) RequestCancel(tx *gorm.DB, now time.Time) error {
	if t.IsTerminal() {
		return nil
	}

	if t.CanCancelImmediately() {
		result := tx.Model(t).
			Where("state IN ? AND runner_id IS NULL", []string{RunnerTaskStatePending, RunnerTaskStateQueued}).
			Updates(map[string]any{
				"state":              RunnerTaskStateCanceled,
				"payload_ciphertext": nil,
				"finished_at":        now,
				"updated_at":         now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrRunnerTaskNotReservable
		}
		t.State = RunnerTaskStateCanceled
		t.PayloadCiphertext = nil
		t.FinishedAt = &now
		t.UpdatedAt = now
		return nil
	}

	if t.CancelRequestedAt != nil {
		return nil
	}
	result := tx.Model(t).
		Where("state IN ?", []string{
			RunnerTaskStateReserved,
			RunnerTaskStateRunning,
		}).
		Where("cancel_requested_at IS NULL").
		Updates(map[string]any{
			"cancel_requested_at": now,
			"updated_at":          now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrRunnerTaskNotCompletable
	}
	t.CancelRequestedAt = &now
	t.UpdatedAt = now
	return nil
}

// RequestCancelRunnerTasks requests cancellation of tasks that the caller
// read without a lock. It locks runners before tasks, like reservation and
// completion, and reloads each task so a task that finished or changed state
// after the read is cancelled from its current state. It returns the reloaded
// tasks in the input order.
func RequestCancelRunnerTasks(tx *gorm.DB, tasks []RunnerTask, now time.Time) ([]RunnerTask, error) {
	var runnerIDs []uuid.UUID
	for _, task := range tasks {
		if task.RunnerID != nil {
			runnerIDs = append(runnerIDs, *task.RunnerID)
		}
	}
	if len(runnerIDs) > 0 {
		var runners []Runner
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", runnerIDs).Order("id").Find(&runners).Error; err != nil {
			return nil, err
		}
	}
	current := make([]RunnerTask, 0, len(tasks))
	for _, task := range tasks {
		locked, err := FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE"}), task.ID)
		if err != nil {
			return nil, err
		}
		if err := locked.RequestCancel(tx, now); err != nil {
			return nil, err
		}
		current = append(current, *locked)
	}
	return current, nil
}

// FailUnassigned rejects a pending or queued attempt that no runner has
// observed. Failure and lease release commit together, including when called
// without an outer transaction.
func (t *RunnerTask) FailUnassigned(tx *gorm.DB, message string, now time.Time) error {
	err := tx.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&RunnerTask{}).
			Where("id = ? AND state IN ? AND runner_id IS NULL", t.ID,
				[]string{RunnerTaskStatePending, RunnerTaskStateQueued}).
			Updates(map[string]any{
				"state":              RunnerTaskStateFailed,
				"payload_ciphertext": nil,
				"error_message":      message,
				"finished_at":        now,
				"updated_at":         now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRunnerTaskNotReservable
		}
		return ReleaseCodexReservationForTask(tx, t.ID, now)
	})
	if err != nil {
		return err
	}
	t.State = RunnerTaskStateFailed
	t.PayloadCiphertext = nil
	t.ErrorMessage = &message
	t.FinishedAt = &now
	t.UpdatedAt = now
	return nil
}

// Reserve assigns a task that already holds an organization slot. It can
// be called with or without an existing transaction.
func (t *RunnerTask) Reserve(tx *gorm.DB, runnerID uuid.UUID) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		current, err := FindRunnerTask(tx, t.ID)
		if err != nil {
			return err
		}
		fleet, err := FindRunnerFleet(tx, current.FleetID)
		if err != nil {
			return err
		}
		if fleet.ScopeType == RunnerFleetScopeOrganization &&
			(fleet.ScopeID == nil || current.OrganizationID != *fleet.ScopeID) {
			return ErrRunnerTaskFleetMismatch
		}
		admissionErr := fleet.RequireAdmission(tx)
		runner, err := FindRunner(tx.Clauses(clause.Locking{Strength: "UPDATE"}), runnerID)
		if err != nil {
			return err
		}
		current, err = FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE"}), t.ID)
		if err != nil {
			return err
		}
		if current.RunnerID != nil && *current.RunnerID == runnerID &&
			(current.State == RunnerTaskStateReserved || current.State == RunnerTaskStateRunning) {
			*t = *current
			return nil
		}
		if admissionErr != nil {
			return admissionErr
		}
		if err := current.reserveLocked(tx, runner); err != nil {
			return err
		}
		*t = *current
		return nil
	})
}

func (r *Runner) FindActiveTask(tx *gorm.DB) (*RunnerTask, error) {
	var task RunnerTask
	err := tx.
		Where("runner_id = ? AND state IN ?", r.ID, []string{
			RunnerTaskStateReserved,
			RunnerTaskStateRunning,
		}).
		Order("reserved_at ASC").
		First(&task).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRunnerTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

func (r *Runner) ReserveNextTask(tx *gorm.DB) (RunnerTaskReservationResult, error) {
	var reservation RunnerTaskReservationResult
	err := tx.Transaction(func(tx *gorm.DB) error {
		fleet, err := FindRunnerFleet(tx, r.FleetID)
		if err != nil {
			return err
		}
		admissionErr := fleet.RequireAdmission(tx)
		if admissionErr != nil && !errors.Is(admissionErr, ErrRunnerFleetDisabled) &&
			!errors.Is(admissionErr, ErrOrganizationRunnersDisabled) {
			return admissionErr
		}
		// Keep runner-before-task lock ordering across assignment and completion.
		currentRunner, err := LockRunner(tx, r.ID)
		if err != nil {
			return err
		}
		active, err := currentRunner.FindActiveTask(tx)
		if err == nil {
			if fleet.ScopeType == RunnerFleetScopeOrganization &&
				(fleet.ScopeID == nil || active.OrganizationID != *fleet.ScopeID) {
				return ErrRunnerTaskFleetMismatch
			}
			reservation.Task = active
			return nil
		}
		if !errors.Is(err, ErrRunnerTaskNotFound) {
			return err
		}
		if admissionErr != nil {
			return nil
		}
		if currentRunner.State != RunnerStatePending && currentRunner.State != RunnerStateIdle {
			return nil
		}

		var skippedTasks, skippedOrganizations []uuid.UUID
		for range runnerTaskReservationAttemptLimit {
			query := tx.Where("fleet_id = ? AND backend = ? AND state = ? AND runner_id IS NULL AND cancel_requested_at IS NULL",
				currentRunner.FleetID, RunnerTaskBackendIntegrated, RunnerTaskStateQueued)
			if fleet.ScopeType == RunnerFleetScopeOrganization {
				query = query.Where("organization_id = ?", fleet.ScopeID)
			}
			if len(skippedTasks) > 0 {
				query = query.Where("id NOT IN ?", skippedTasks)
			}
			if len(skippedOrganizations) > 0 {
				query = query.Where("organization_id NOT IN ?", skippedOrganizations)
			}
			var candidate RunnerTask
			if err := query.Order("queued_at ASC, id ASC").First(&candidate).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			attempt, err := currentRunner.reserveCandidate(tx, &candidate)
			if errors.Is(err, ErrRunnerTaskNotReservable) {
				skippedTasks = append(skippedTasks, candidate.ID)
				continue
			}
			var busy *CodexConnectionBusyError
			if errors.As(err, &busy) {
				// Preserve this organization's queue order while allowing others
				// to proceed. Retry it on the next notification or heartbeat.
				skippedOrganizations = append(skippedOrganizations, candidate.OrganizationID)
				continue
			}
			if err != nil {
				return err
			}
			reservation.FailedTasks = append(reservation.FailedTasks, attempt.FailedTasks...)
			reservation.LoginConnections = append(reservation.LoginConnections, attempt.LoginConnections...)
			if attempt.Task != nil {
				reservation.Task = attempt.Task
				return nil
			}
		}
		return nil
	})
	return reservation, err
}

func (t *RunnerTask) Start(tx *gorm.DB, runner *Runner, activeLogStore string, now time.Time) error {
	if t.RunnerID == nil || *t.RunnerID != runner.ID || t.State != RunnerTaskStateReserved {
		return ErrRunnerTaskNotStartable
	}
	if activeLogStore == "" {
		return ErrRunnerTaskLogStoreRequired
	}

	// Keep the same runner-before-task lock order as cancellation and termination.
	currentRunner, err := FindRunner(tx.Clauses(clause.Locking{Strength: "UPDATE"}), runner.ID)
	if err != nil {
		return err
	}
	*runner = *currentRunner
	if runner.State != RunnerStateIdle {
		return ErrRunnerTaskNotStartable
	}

	taskResult := tx.Model(t).
		Where("runner_id = ? AND state = ?", runner.ID, RunnerTaskStateReserved).
		Updates(map[string]any{
			"state":      RunnerTaskStateRunning,
			"started_at": now,
			"updated_at": now,
		})
	if taskResult.Error != nil {
		return taskResult.Error
	}
	if taskResult.RowsAffected != 1 {
		return ErrRunnerTaskNotStartable
	}

	runnerResult := tx.Model(runner).
		Where("state = ?", RunnerStateIdle).
		Updates(map[string]any{
			"state":      RunnerStateBusy,
			"updated_at": now,
		})
	if runnerResult.Error != nil {
		return runnerResult.Error
	}
	if runnerResult.RowsAffected != 1 {
		return ErrRunnerTaskNotStartable
	}
	if err := tx.Create(&RunnerTaskLogLifecycle{
		TaskID:      t.ID,
		ActiveStore: activeLogStore,
		State:       RunnerTaskLogStateActive,
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		return err
	}

	t.State = RunnerTaskStateRunning
	t.StartedAt = &now
	t.UpdatedAt = now
	runner.State = RunnerStateBusy
	runner.UpdatedAt = now
	return nil
}

func (t *RunnerTask) Complete(
	tx *gorm.DB,
	runner *Runner,
	completionHash string,
	result datatypes.JSON,
	exitCode int32,
	errorMessage string,
	canceled bool,
	now time.Time,
) (bool, error) {
	// Lock the runner before the task so completion cannot deadlock with cancellation.
	currentRunner, err := FindRunner(tx.Clauses(clause.Locking{Strength: "UPDATE"}), runner.ID)
	if err != nil {
		return false, err
	}
	*runner = *currentRunner

	var current RunnerTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND runner_id = ?", t.ID, runner.ID).
		First(&current).
		Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, ErrRunnerTaskNotCompletable
		}
		return false, err
	}
	*t = current

	if t.IsTerminal() {
		if t.CompletionHash != nil && *t.CompletionHash == completionHash {
			return false, nil
		}
		return false, ErrRunnerTaskCompletionConflict
	}
	if t.State != RunnerTaskStateRunning {
		return false, ErrRunnerTaskNotCompletable
	}

	state := RunnerTaskStateSucceeded
	if canceled {
		state = RunnerTaskStateCanceled
	} else if exitCode != 0 || errorMessage != "" {
		state = RunnerTaskStateFailed
	}

	var storedError *string
	if errorMessage != "" {
		storedError = &errorMessage
	}
	taskResult := tx.Model(t).Updates(map[string]any{
		"state":              state,
		"payload_ciphertext": nil,
		"result":             result,
		"exit_code":          exitCode,
		"error_message":      storedError,
		"completion_hash":    completionHash,
		"finished_at":        now,
		"updated_at":         now,
	})
	if taskResult.Error != nil {
		return false, taskResult.Error
	}
	if err := t.markLogsArchivable(tx, now); err != nil {
		return false, err
	}

	runnerUpdates := map[string]any{
		"updated_at": now,
	}
	if runner.Ephemeral {
		runnerUpdates["state"] = RunnerStateTerminated
		runnerUpdates["termination_reason"] = RunnerTerminationTaskCompleted
		runnerUpdates["terminated_at"] = now
		runner.State = RunnerStateTerminated
		reason := RunnerTerminationTaskCompleted
		runner.TerminationReason = &reason
		runner.TerminatedAt = &now
	} else {
		runnerUpdates["state"] = RunnerStateIdle
		runnerUpdates["termination_reason"] = nil
		runnerUpdates["terminated_at"] = nil
		runner.State = RunnerStateIdle
	}
	runnerResult := tx.Model(runner).
		Where("state = ?", RunnerStateBusy).
		Updates(runnerUpdates)
	if runnerResult.Error != nil {
		return false, runnerResult.Error
	}
	if runnerResult.RowsAffected != 1 {
		return false, ErrRunnerTaskNotCompletable
	}
	t.State = state
	t.PayloadCiphertext = nil
	t.Result = result
	t.ExitCode = &exitCode
	t.ErrorMessage = storedError
	t.CompletionHash = &completionHash
	t.FinishedAt = &now
	t.UpdatedAt = now
	runner.UpdatedAt = now
	if err := ReleaseCodexReservationForTask(tx, t.ID, now); err != nil {
		return false, err
	}
	return true, nil
}

/*
 * RunnerTaskLogLifecycle coordinates an active store with final blob storage.
 * RunnerTask.Start creates this record when a reserved task starts running.
 *
 * Its state transitions are:
 *   - active: the runner can append chunks to the selected active store.
 *   - archivable: task completion moves the record to this state after the
 *     runner receives acknowledgements for all retained chunks. A running task
 *     that loses its runner also moves to this state.
 *   - archiving: the compactor claimed the record and is writing the final
 *     blob object.
 *   - archived: the final blob is available. CleanupAfter controls when the
 *     compactor deletes the now-redundant active-store data.
 *
 * After active-store cleanup, the record remains archived, FinalObjectKey
 * continues to identify the blob, and CleanupAfter is cleared.
 *
 * The selected active store owns append-frequency metadata such as the next
 * sequence, retained byte count, and authoritative truncation state. This
 * record can keep a low-frequency lifecycle summary, but the append path must
 * not update it for each chunk. When an external active store is selected,
 * accepting a new chunk must not cause a write to the application PostgreSQL
 * database.
 */
type RunnerTaskLogLifecycle struct {
	TaskID              uuid.UUID `gorm:"primaryKey"`
	ActiveStore         string
	State               string
	FinalObjectKey      *string
	FinalCursor         *string
	Truncated           bool
	RedactionCiphertext []byte
	CleanupAfter        *time.Time
	ProcessingUntil     *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (t *RunnerTask) SaveLogRedaction(tx *gorm.DB, ciphertext []byte) error {
	return tx.Model(&RunnerTaskLogLifecycle{}).Where("task_id = ?", t.ID).
		Update("redaction_ciphertext", ciphertext).Error
}

func (t *RunnerTask) InitializeLogRedaction(tx *gorm.DB, ciphertext []byte) (bool, error) {
	result := tx.Model(&RunnerTaskLogLifecycle{}).
		Where("task_id = ? AND state = ?", t.ID, RunnerTaskLogStateActive).
		Where("redaction_ciphertext IS NULL OR octet_length(redaction_ciphertext) = 0").
		Update("redaction_ciphertext", ciphertext)
	return result.RowsAffected == 1, result.Error
}

func (t *RunnerTask) ClassifyLogs(tx *gorm.DB, ciphertext []byte, containsSecrets bool) error {
	if len(ciphertext) > 0 {
		if err := t.SaveLogRedaction(tx, ciphertext); err != nil {
			return err
		}
	}
	return tx.Model(t).UpdateColumn("log_contains_secrets", containsSecrets).Error
}

func (t *RunnerTask) FindLifecycle(tx *gorm.DB) (*RunnerTaskLogLifecycle, error) {
	var lifecycle RunnerTaskLogLifecycle
	err := tx.Where("task_id = ?", t.ID).First(&lifecycle).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTaskLogLifecycleNotFound
	}
	if err != nil {
		return nil, err
	}
	return &lifecycle, nil
}

func (t *RunnerTask) markLogsArchivable(tx *gorm.DB, now time.Time) error {
	result := tx.Model(&RunnerTaskLogLifecycle{}).
		Where("task_id = ? AND state = ?", t.ID, RunnerTaskLogStateActive).
		Updates(map[string]any{
			"state":      RunnerTaskLogStateArchivable,
			"updated_at": now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrTaskLogLifecycleNotFound
	}
	return nil
}

func (r *Runner) reserveCandidate(tx *gorm.DB, candidate *RunnerTask) (RunnerTaskReservationResult, error) {
	var reservation RunnerTaskReservationResult
	// Release task and subscription locks on a retryable rejection, even when
	// the caller keeps an outer transaction open.
	err := tx.Transaction(func(tx *gorm.DB) error {
		task, err := FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}), candidate.ID)
		if errors.Is(err, ErrRunnerTaskNotFound) {
			return ErrRunnerTaskNotReservable
		}
		if err != nil {
			return err
		}
		if err := task.reserveLocked(tx, r); err != nil {
			if IsPermanentSubscriptionAdmissionError(err) || errors.Is(err, ErrSelectableLLMModelNotAllowed) || errors.Is(err, billing.ErrHostedCreditEmpty) {
				reservation, err = task.rejectAdmission(tx, err)
			}
			return err
		}
		reservation.Task = task
		return nil
	})
	return reservation, err
}

// RejectRunnerTaskWithoutComputeCredit fails an unassigned task when its fleet
// bills compute and the organization has no hosted credit. Task-bound runner
// creation calls it after its own transaction rolls back, so the task does not
// keep its organization slot. The result is empty when the task still has
// credit or is no longer unassigned.
func RejectRunnerTaskWithoutComputeCredit(tx *gorm.DB, taskID uuid.UUID) (RunnerTaskReservationResult, error) {
	var result RunnerTaskReservationResult
	err := tx.Transaction(func(tx *gorm.DB) error {
		task, err := FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE"}), taskID)
		if err != nil {
			return err
		}
		if !task.isUnassigned() {
			return nil
		}
		fleet, err := FindRunnerFleet(tx, task.FleetID)
		if err != nil {
			return err
		}
		creditErr := fleet.RequireComputeCredit(tx, task.OrganizationID)
		if !errors.Is(creditErr, billing.ErrHostedCreditEmpty) {
			return creditErr
		}
		result, err = task.rejectAdmission(tx, creditErr)
		return err
	})
	if err != nil {
		return RunnerTaskReservationResult{}, err
	}
	return result, nil
}

func (t *RunnerTask) isUnassigned() bool {
	return t.RunnerID == nil && t.Backend == RunnerTaskBackendIntegrated &&
		(t.State == RunnerTaskStatePending || t.State == RunnerTaskStateQueued)
}

func (t *RunnerTask) rejectAdmission(tx *gorm.DB, admissionError error) (RunnerTaskReservationResult, error) {
	var result RunnerTaskReservationResult
	lease, err := FindCodexLeaseByTask(tx, t.ID)
	if err != nil {
		return result, err
	}
	if lease != nil && lease.Login() {
		connection, err := FindFactoryCodexConnectionByID(tx, lease.ConnectionID)
		if err != nil && !errors.Is(err, ErrCodexConnectionNotFound) {
			return result, err
		}
		if connection != nil {
			result.LoginConnections = append(result.LoginConnections, *connection)
		}
	}
	if err := t.FailUnassigned(tx, admissionError.Error(), time.Now()); err != nil {
		return RunnerTaskReservationResult{}, err
	}
	result.FailedTasks = append(result.FailedTasks, t)
	return result, nil
}

func (t *RunnerTask) reserveLocked(tx *gorm.DB, runner *Runner) error {
	if t.State != RunnerTaskStateQueued || t.RunnerID != nil || t.CancelRequestedAt != nil {
		return ErrRunnerTaskNotReservable
	}
	if t.Backend != RunnerTaskBackendIntegrated {
		return ErrRunnerTaskBackendMismatch
	}
	if t.FleetID != runner.FleetID {
		return ErrRunnerTaskFleetMismatch
	}
	fleet, err := FindRunnerFleet(tx, t.FleetID)
	if err != nil {
		return err
	}
	if fleet.ScopeType == RunnerFleetScopeOrganization &&
		(fleet.ScopeID == nil || t.OrganizationID != *fleet.ScopeID) {
		return ErrRunnerTaskFleetMismatch
	}
	if runner.State != RunnerStatePending && runner.State != RunnerStateIdle {
		return ErrRunnerTaskNotReservable
	}
	if _, err := runner.FindActiveTask(tx); !errors.Is(err, ErrRunnerTaskNotFound) {
		if err != nil {
			return err
		}
		return ErrRunnerTaskAlreadyAssigned
	}
	if err := fleet.RequireComputeCredit(tx, t.OrganizationID); err != nil {
		return err
	}
	if err := t.requireSubscriptionLease(tx, runner, true); err != nil {
		return err
	}
	if err := t.RequireModelPolicyAdmission(tx); err != nil {
		return err
	}

	now := time.Now()
	result := tx.Model(t).
		Where("state = ? AND runner_id IS NULL AND cancel_requested_at IS NULL", RunnerTaskStateQueued).
		Updates(map[string]any{
			"runner_id":   runner.ID,
			"state":       RunnerTaskStateReserved,
			"reserved_at": now,
			"updated_at":  now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRunnerTaskNotReservable
	}
	t.RunnerID = &runner.ID
	t.State = RunnerTaskStateReserved
	t.ReservedAt = &now
	t.UpdatedAt = now
	return nil
}
