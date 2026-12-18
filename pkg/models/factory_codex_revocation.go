package models

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RevokeMemberCodexConnections runs inside member deletion, after the member
// row is locked. It never acquires execution or task locks.
func (u *User) RevokeCodexConnections(tx *gorm.DB, now time.Time) error {
	var connections []FactoryCodexConnection
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("organization_id = ? AND owner_user_id = ?", u.OrganizationID, u.ID).Order("id").Find(&connections).Error; err != nil {
		return err
	}
	for _, c := range connections {
		if err := tx.Model(&FactoryCodexConnection{}).Where("id = ?", c.ID).Updates(map[string]any{
			"status": CodexConnectionStatusDisconnected, "resume_status": "",
			"verification_url": "", "verification_code": "", "account_label": "",
			"usage_limits":     datatypes.NewJSONSlice([]CodexUsageLimit{}),
			"available_models": datatypes.NewJSONSlice([]CodexModel{}), "usage_observed_at": nil,
			"bundle_ciphertext": nil, "credential_version": 0, "final_checkpoint_version": 0,
			"reservation_generation": gorm.Expr("reservation_generation + 1"),
			"revocation_pending_at":  now, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&FactoryCodexLease{}).Where("connection_id = ?", c.ID).Updates(map[string]any{"revoked_at": now, "secret_hash": "", "secret_ciphertext": nil}).Error; err != nil {
			return err
		}
	}
	return nil
}

func ListPendingCodexRevocations(tx *gorm.DB) ([]FactoryCodexConnection, error) {
	var connections []FactoryCodexConnection
	err := tx.Where("revocation_pending_at IS NOT NULL").Order("revocation_pending_at, id").Limit(100).Find(&connections).Error
	return connections, err
}

// CleanupRevocation keeps durable evidence until every associated task and
// revoked runner has stopped. Each connection is processed in its own transaction.
func (c *FactoryCodexConnection) CleanupRevocation(tx *gorm.DB, now time.Time) ([]*RunCancellationResult, error) {
	// Claim the connection before cleanup. Another worker can hold it, or can
	// finish the cleanup first. Then the saved snapshot is stale and must not
	// cancel runs or leases that started after a reconnect.
	var current FactoryCodexConnection
	err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("id = ? AND revocation_pending_at IS NOT NULL", c.ID).First(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	*c = current
	outcomes, pending, err := cancelRemovedSubscriptionOwnerWork(tx, c.OrganizationID, c.OwnerUserID, SubscriptionProviderCodex)
	if err != nil {
		return nil, err
	}
	var leases []FactoryCodexLease
	if err := tx.Where("connection_id = ?", c.ID).Order("id").Find(&leases).Error; err != nil {
		return nil, err
	}
	for _, lease := range leases {
		done, err := cancelRevokedSubscriptionTask(tx, lease.TaskID, now, "codex_subscription_revoked")
		if err != nil {
			return nil, err
		}
		if done {
			if err := releaseConfirmedCodexLease(tx, lease.ID, now); err != nil {
				return nil, err
			}
		}

	}
	count, err := CountCodexLeases(tx, c.ID)
	if err != nil {
		return nil, err
	}
	if !pending && count == 0 {
		err = tx.Model(&FactoryCodexConnection{}).Where("id = ? AND revocation_pending_at IS NOT NULL", c.ID).Update("revocation_pending_at", nil).Error
		if err == nil {
			c.RevocationPendingAt = nil
		}
	}
	return outcomes, err
}

// Skip rows that admission or completion already holds. The pending marker
// makes the worker revisit them without blocking while it holds a connection.
func cancelRevokedSubscriptionTask(tx *gorm.DB, taskID uuid.UUID, now time.Time, reason string) (bool, error) {
	taskSnapshot, err := FindRunnerTask(tx, taskID)
	if errors.Is(err, ErrRunnerTaskNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	var runner *Runner
	if taskSnapshot.RunnerID != nil {
		runner, err = FindRunner(tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}), *taskSnapshot.RunnerID)
		if errors.Is(err, ErrRunnerNotFound) {
			if _, lookupErr := FindRunner(tx, *taskSnapshot.RunnerID); lookupErr == nil {
				return false, nil
			} else if !errors.Is(lookupErr, ErrRunnerNotFound) {
				return false, lookupErr
			}
			runner = nil
			err = nil
		}
		if err != nil {
			return false, err
		}
	}
	task, err := FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}), taskID)
	if errors.Is(err, ErrRunnerTaskNotFound) {
		// A skipped row and a missing row both retain evidence for the lease
		// cleanup, which checks existence again before it removes anything.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := task.RequestCancel(tx, now); err != nil {
		return false, err
	}
	if !task.IsTerminal() {
		return false, nil
	}
	if runner == nil || runner.ProviderDeletedAt != nil {
		return true, nil
	}
	if runner.State != RunnerStateBusy {
		if err := runner.Terminate(tx, reason); err != nil {
			return false, err
		}
	}

	return false, nil
}

func cancelRemovedSubscriptionOwnerWork(tx *gorm.DB, organizationID, ownerID uuid.UUID, provider SubscriptionProvider) ([]*RunCancellationResult, bool, error) {
	workspaces := tx.Model(&Factory{}).Select("id").Where("organization_id = ? AND onboarding_config->>'codex_subscription' = 'true'", organizationID)
	if provider == SubscriptionProviderClaude {
		workspaces = workspaces.Where("onboarding_config->>'subscription_provider' = ?", string(SubscriptionProviderClaude))
	} else {
		workspaces = workspaces.Where("COALESCE(onboarding_config->>'subscription_provider', '') NOT IN ?", []string{string(SubscriptionProviderClaude), string(SubscriptionProviderCursor)})
	}
	var outcomes []*RunCancellationResult
	var orders []FactoryWorkOrder
	err := tx.Where("organization_id = ?", organizationID).
		Where("factory_id IN (?)", workspaces).
		Where("id IN (?)", tx.Model(&FactoryWorkOrderAssignee{}).Select("work_order_id").Where("user_id = ?", ownerID)).Order("id").Find(&orders).Error
	if err != nil {
		return nil, false, err
	}
	pending := false
	for i := range orders {
		o := &orders[i]
		// Skip tasks held by admission or completion without retaining locks on
		// their connection. The pending marker guarantees another attempt.
		var locked FactoryWorkOrder
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("id = ?", o.ID).First(&locked).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			pending = true
			continue
		}
		if err != nil {
			return nil, false, err
		}
		// The task was reassigned between the query and the lock. Its new owner
		// may already have queued work or runs, so leave them alone.
		var owned int64
		if err := tx.Model(&FactoryWorkOrderAssignee{}).Where("work_order_id = ? AND user_id = ?", o.ID, ownerID).Count(&owned).Error; err != nil {
			return nil, false, err
		}
		if owned == 0 {
			continue
		}
		if err := o.dropQueuedLineWork(tx); err != nil {
			return nil, false, err
		}
		runs, err := o.ListRuns(tx)
		if err != nil {
			return nil, false, err
		}
		for j := range runs {
			if runs[j].State == CanvasRunStateFinished || runs[j].State == CanvasRunStateCancelling {
				continue
			}
			result, err := runs[j].requestRunTermination(tx, nil, "")
			if err != nil {
				return nil, false, err
			}
			if result != nil {
				outcomes = append(outcomes, result)
			}
		}
		blocked, err := o.SubscriptionOwnershipBlocked(tx)
		if err != nil {
			return nil, false, err
		}
		pending = pending || blocked
	}

	return outcomes, pending, nil
}
