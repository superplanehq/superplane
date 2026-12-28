package models

import (
	"errors"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FactoryClaudeRunLease pins the connection that funds a runner task through its lifetime.
type FactoryClaudeRunLease struct {
	TaskID            uuid.UUID `gorm:"primaryKey"`
	ConnectionID      uuid.UUID
	FactoryID         uuid.UUID
	CredentialVersion int64
}

func FindClaudeRunLease(tx *gorm.DB, taskID uuid.UUID) (*FactoryClaudeRunLease, error) {
	var lease FactoryClaudeRunLease
	err := tx.Where("task_id = ?", taskID).First(&lease).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &lease, nil
}

// RequireClaudeLoginTaskAdmission checks a queued sign-in without a canvas execution.
// Other standalone runner tasks can run without a Claude connection.
func (task *RunnerTask) RequireClaudeLoginTaskAdmission(tx *gorm.DB) error {
	var connection FactoryClaudeConnection
	err := tx.Select("organization_id", "revocation_pending_at").Where("organization_id = ? AND (login_task_id = ? OR catalog_task_id = ?)", task.OrganizationID, task.ID, task.ID).Take(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if connection.RevocationPendingAt != nil {
		return ErrClaudeConnectionStale
	}
	return nil
}

// RejectRunnerTaskWithInvalidSubscription ends a task that lost its subscription
// access before delivery. An unregistered runner has no reservation after its
// creation transaction rolls back. An idle runner can already hold a reservation.
func RejectRunnerTaskWithInvalidSubscription(tx *gorm.DB, taskID uuid.UUID, runnerID *uuid.UUID) (RunnerTaskReservationResult, error) {
	var result RunnerTaskReservationResult
	err := tx.Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var runner *Runner
		if runnerID != nil {
			var err error
			if runner, err = FindRunner(tx.Clauses(lock), *runnerID); err != nil {
				return err
			}
		}
		task, err := FindRunnerTask(tx.Clauses(lock), taskID)
		if err != nil {
			return err
		}
		if runnerID != nil {
			if task.State != RunnerTaskStateReserved || task.RunnerID == nil || *task.RunnerID != *runnerID {
				return nil
			}
		} else if !task.isUnassigned() {
			return nil
		}
		admissionErr := task.requireSubscriptionLease(tx, runner, true)
		if !IsPermanentSubscriptionAdmissionError(admissionErr) {
			return admissionErr
		}
		if runnerID != nil {
			if err := releaseReservedRunnerTask(tx, *runnerID, time.Now()); err != nil {
				return err
			}
			if task.CancelRequestedAt != nil {
				return nil
			}
			task.RunnerID = nil
			task.ReservedAt = nil
		}
		result, err = task.rejectAdmission(tx, admissionErr)
		return err
	})
	return result, err
}

func ReserveClaudeRunLease(tx *gorm.DB, organizationID, factoryID, runID, taskID uuid.UUID, model string, now time.Time) (*FactoryClaudeRunLease, error) {
	var lease FactoryClaudeRunLease
	err := tx.Transaction(func(tx *gorm.DB) error {
		connection, err := ClaudeSubscriptionOwnerConnection(tx, organizationID, factoryID, runID, now)
		if err != nil {
			return err
		}
		if connection.LoginActive() {
			return &CodexConnectionBusyError{TaskID: *connection.LoginTaskID, Provider: SubscriptionProviderClaude}
		}
		if err := requireClaudeSnapshotModel(tx, connection, factoryID, model); err != nil {
			return err
		}
		lease = FactoryClaudeRunLease{
			TaskID: taskID, ConnectionID: connection.ID,
			FactoryID: factoryID, CredentialVersion: connection.CredentialVersion,
		}
		return tx.Create(&lease).Error
	})
	if err != nil {
		return nil, err
	}
	return &lease, nil
}

// RequireConnection revalidates the persisted lease against the run's workspace and owner.
// Continuations keep the model selected when the task was admitted.
func (lease *FactoryClaudeRunLease) RequireConnection(tx *gorm.DB, task *RunnerTask, admission bool) (*FactoryClaudeConnection, error) {
	if task.ID != lease.TaskID || task.CancelRequestedAt != nil || task.IsTerminal() {
		return nil, ErrClaudeConnectionStale
	}
	execution, err := task.FindExecution(tx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSubscriptionTaskAssociation
	}
	if err != nil {
		return nil, err
	}
	canvas, err := FindCanvasWithoutOrgScopeInTransaction(tx, execution.WorkflowID)
	if err != nil {
		return nil, err
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != lease.FactoryID || task.OrganizationID != canvas.OrganizationID {
		return nil, ErrSubscriptionTaskAssociation
	}
	snapshot, err := FindScopedClaudeConnection(tx.Select("owner_user_id"), task.OrganizationID, lease.ConnectionID)
	if err != nil {
		return nil, err
	}
	if admission {
		if err := requireClaudeFactoriesAccess(tx, task.OrganizationID); err != nil {
			return nil, err
		}
	}
	ownerID, err := requireSubscriptionRunOwner(tx, SubscriptionProviderClaude, task.OrganizationID, lease.FactoryID, execution.RunID, snapshot.OwnerUserID)
	if err != nil {
		return nil, err
	}
	if ownerID != snapshot.OwnerUserID {
		return nil, ErrClaudeSubscriptionOwner
	}
	connection, err := LockScopedClaudeConnection(tx, task.OrganizationID, lease.ConnectionID)
	if err != nil {
		return nil, err
	}
	if !connection.HasUsableToken(time.Now()) || connection.LoginActive() || connection.CredentialVersion != lease.CredentialVersion {
		return nil, ErrClaudeConnectionStale
	}
	if admission {
		model, _ := execution.Configuration.Data()["model"].(string)
		if err := requireClaudeSnapshotModel(tx, connection, lease.FactoryID, model); err != nil {
			return nil, err
		}
	}
	return connection, nil
}

// Completed tasks no longer hold the connection. The cleanup worker also visits
// canceled tasks and tasks that lost their runner without a completion reply.
func ReleaseFinishedClaudeRunLeases(tx *gorm.DB) error {
	active := activeClaudeSubscriptionTasks(tx).Select("t.id")
	return tx.Where("task_id NOT IN (?)", active).
		Where("connection_id IN (?)", tx.Model(&FactoryClaudeConnection{}).Select("id").Where("revocation_pending_at IS NULL")).
		Delete(&FactoryClaudeRunLease{}).Error
}

// RevokeClaudeConnections removes the secrets before membership removal commits.
// The worker cancels tasks separately to preserve runner/task/member lock order.
func (u *User) RevokeClaudeConnections(tx *gorm.DB, now time.Time) error {
	return revokeClaudeConnections(tx.Where("organization_id = ? AND owner_user_id = ?", u.OrganizationID, u.ID), now)
}

// DrainOrganizationClaudeConnections keeps outstanding runner references until
// cleanup finishes, including a member login that has no associated workspace.
func DrainOrganizationClaudeConnections(tx *gorm.DB, organizationID uuid.UUID, now time.Time) (bool, error) {
	if err := revokeClaudeConnections(tx.Where("organization_id = ?", organizationID), now); err != nil {
		return false, err
	}
	var remaining int64
	err := tx.Model(&FactoryClaudeConnection{}).Where("organization_id = ?", organizationID).Limit(1).Count(&remaining).Error
	return remaining == 0, err
}

func ListPendingClaudeRevocations(tx *gorm.DB) ([]FactoryClaudeConnection, error) {
	var connections []FactoryClaudeConnection
	err := tx.Where("revocation_pending_at IS NOT NULL").Order("revocation_pending_at,id").Limit(100).Find(&connections).Error
	return connections, err
}

// CleanupRevocation returns cancellation outcomes and whether it removed the connection.
func (c *FactoryClaudeConnection) CleanupRevocation(tx *gorm.DB, now time.Time) (outcomes []*RunCancellationResult, removed bool, err error) {
	var current FactoryClaudeConnection
	err = tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("id = ? AND revocation_pending_at IS NOT NULL", c.ID).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	outcomes, pending, err := cancelRemovedSubscriptionOwnerWork(tx, current.OrganizationID, current.OwnerUserID, SubscriptionProviderClaude)
	if err != nil {
		return nil, false, err
	}
	var taskIDs []uuid.UUID
	if err := tx.Model(&FactoryClaudeRunLease{}).Where("connection_id = ?", c.ID).Order("task_id").Pluck("task_id", &taskIDs).Error; err != nil {
		return nil, false, err
	}
	if current.LoginTaskID != nil {
		taskIDs = append(taskIDs, *current.LoginTaskID)
	}
	if current.CatalogTaskID != nil {
		taskIDs = append(taskIDs, *current.CatalogTaskID)
	}
	for _, taskID := range taskIDs {
		done, err := cancelRevokedSubscriptionTask(tx, taskID, now, "claude_subscription_revoked")
		if err != nil {
			return nil, false, err
		}
		pending = pending || !done
	}
	if pending {
		return outcomes, false, nil
	}
	deleted := tx.Delete(&current)
	return outcomes, deleted.RowsAffected > 0, deleted.Error
}

// ClaudeRunsOnlyScriptSteps reports whether the task can run without a grant.
// Any unknown step type defaults to a prompt.
func ClaudeRunsOnlyScriptSteps(configuration map[string]any) bool {
	if configuration[EnableReviewerField] == true {
		return false
	}
	var spec struct {
		Steps []struct {
			Type string `mapstructure:"type"`
		} `mapstructure:"steps"`
		Prompt              string `mapstructure:"prompt"`
		EnableSetupCommands bool   `mapstructure:"enable_setup_commands"`
		SetupCommands       string `mapstructure:"setup_commands"`
		EnableAfterCommands bool   `mapstructure:"enable_after_commands"`
		AfterCommands       string `mapstructure:"after_commands"`
	}
	if err := mapstructure.WeakDecode(configuration, &spec); err != nil {
		return false
	}
	if len(spec.Steps) == 0 {
		return strings.TrimSpace(spec.Prompt) == "" &&
			((spec.EnableSetupCommands && strings.TrimSpace(spec.SetupCommands) != "") ||
				(spec.EnableAfterCommands && strings.TrimSpace(spec.AfterCommands) != ""))
	}
	for _, step := range spec.Steps {
		switch strings.TrimSpace(step.Type) {
		case "bash", "javascript":
		default:
			return false
		}
	}
	return true
}

// HasActiveRuns reports whether a run still blocks changes to the connection.
func (c *FactoryClaudeConnection) HasActiveRuns(tx *gorm.DB) (bool, error) {
	// Account changes need not wait for the next cleanup pass after completion.
	query := activeClaudeSubscriptionTasks(tx).Joins("JOIN factory_claude_run_leases l ON l.task_id = t.id AND l.connection_id = ?", c.ID)
	var active int64
	err := query.Limit(1).Count(&active).Error
	return active > 0, err
}

func requireClaudeSnapshotModel(tx *gorm.DB, connection *FactoryClaudeConnection, factoryID uuid.UUID, model string) error {
	resolved, err := ResolveFactorySubscriptionModel(tx, SubscriptionProviderClaude, connection.OrganizationID, factoryID, connection.OwnerUserID, model)
	if err != nil {
		return err
	}
	if strings.TrimSpace(model) == "" && resolved != "" {
		return ErrSubscriptionModelUnavailable
	}
	return nil
}

// A canceled or lost task can still hold the provider credential until its VM is gone.
func activeClaudeSubscriptionTasks(tx *gorm.DB) *gorm.DB {
	return tx.Table("runner_tasks t").Joins("LEFT JOIN runners r ON r.id = t.runner_id").
		Where("t.state IN ? OR (r.id IS NOT NULL AND r.provider_deleted_at IS NULL AND (t.cancel_requested_at IS NOT NULL OR t.state = ?))",
			[]string{RunnerTaskStatePending, RunnerTaskStateQueued, RunnerTaskStateReserved, RunnerTaskStateRunning}, RunnerTaskStateLost)
}

func (c *FactoryClaudeConnection) requireIdle(tx *gorm.DB) error {
	if c.RevocationPendingAt != nil {
		return ErrClaudeConnectionStale
	}
	active, err := c.HasActiveRuns(tx)
	if err != nil {
		return err
	}
	if active {
		return ErrClaudeConnectionActive
	}
	return nil
}

func revokeClaudeConnections(query *gorm.DB, now time.Time) error {
	return query.Model(&FactoryClaudeConnection{}).Where("revocation_pending_at IS NULL").Updates(map[string]any{
		"status":                ClaudeConnectionStatusDisconnected,
		"resume_status":         "",
		"token_ciphertext":      nil,
		"code_ciphertext":       nil,
		"authorize_url":         "",
		"account_label":         "",
		"revocation_pending_at": now,
	}).Error
}
