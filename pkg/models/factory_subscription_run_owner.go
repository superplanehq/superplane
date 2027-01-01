package models

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TasklessCreationAssignees selects the subscription owner for a task created by a run.
func (f *Factory) TasklessCreationAssignees(tx *gorm.DB, runID uuid.UUID) ([]uuid.UUID, error) {
	config := f.OnboardingConfigValue()
	if !config.CodexSubscription {
		return nil, nil
	}
	ownerID, err := f.SubscriptionAssigneeForCreatedTask(tx, runID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		owner := strings.TrimSpace(config.CodexDefaultOwnerID)
		if owner == "" {
			return nil, ErrSubscriptionOwnerRequired
		}
		ownerID, err = uuid.Parse(owner)
		if err != nil || ownerID == uuid.Nil {
			return nil, ErrSubscriptionOwnerInvalid
		}
	}
	if err != nil {
		return nil, err
	}
	return []uuid.UUID{ownerID}, nil
}

// SubscriptionAssigneeForCreatedTask shares a taskless run's reserved turn with
// its first new task. The caller inserts that task in the same transaction.
// Workers that hold execution locks use nonblocking mode and retry busy runs.
// Without a reserved turn or active rotation, gorm.ErrRecordNotFound selects the default owner.
func (f *Factory) SubscriptionAssigneeForCreatedTask(tx *gorm.DB, runID uuid.UUID, nonblocking bool) (uuid.UUID, error) {
	var ownerID uuid.UUID
	err := tx.Transaction(func(tx *gorm.DB) error {
		rootID, err := subscriptionRootRunID(tx, f.OrganizationID, f.ID, runID)
		if err != nil {
			return err
		}
		if err := lockSubscriptionOwnerRun(tx, rootID, nonblocking); err != nil {
			return err
		}
		orders, err := subscriptionExecutionWorkOrdersForRun(tx, f.OrganizationID, f.ID, runID)
		if err != nil {
			return err
		}
		if len(orders) > 1 {
			return ErrSubscriptionTaskAssociation
		}
		assignment, err := FindFactoryRunAssignment(tx, rootID, AssignmentPurposeCodexSubscription)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		taskless := len(orders) == 0
		if taskless && assignment != nil && !assignment.FirstTaskUsed {
			if _, err := ActiveCodexMember(tx, f.OrganizationID, assignment.OwnerUserID); err != nil {
				if errors.Is(err, ErrCodexConnectionNotEligible) {
					return ErrSubscriptionOwnerInvalid
				}
				return err
			}
			ownerID = assignment.OwnerUserID
			return assignment.MarkFirstTaskUsed(tx)
		}
		current, err := FindFactory(tx, f.OrganizationID, f.ID)
		if err != nil {
			return err
		}
		if !current.UsesSubscriptionRoundRobin() {
			// Only taskless automations capture an owner at admission. Runs
			// linked to a task use the workspace default for a new task.
			if taskless && current.SubscriptionProvider() == SubscriptionProviderCursor {
				ownerID, _, err = cursorAutomationOwner(tx, f.OrganizationID, f.ID, rootID, false)
				return err
			}
			return gorm.ErrRecordNotFound
		}
		if taskless && assignment == nil {
			ownerID, err = subscriptionLeasedRunOwner(tx, current, rootID)
			if err != nil {
				return err
			}
			if ownerID != uuid.Nil {
				assignment = &FactoryRunAssignment{
					RunID: rootID, Purpose: AssignmentPurposeCodexSubscription, FactoryID: f.ID,
					OwnerUserID: ownerID, FirstTaskUsed: true,
				}
				return assignment.Create(tx)
			}
		}
		ownerID, err = current.NextSubscriptionAssignee(tx, nonblocking)
		return err
	})
	return ownerID, err
}

func subscriptionRootRunID(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) (uuid.UUID, error) {
	var rootID uuid.UUID
	err := tx.Raw(`
WITH RECURSIVE scoped_runs AS NOT MATERIALIZED (
 SELECT r.id, r.parent_run_id FROM workflow_runs r
 JOIN workflows w ON w.id = r.workflow_id AND w.deleted_at IS NULL
 JOIN workflow_versions v ON v.id = r.version_id AND v.workflow_id = w.id
 WHERE w.organization_id = ? AND w.factory_id = ?
), ancestors AS (
 SELECT id, parent_run_id FROM scoped_runs WHERE id = ?
 UNION
 SELECT r.id, r.parent_run_id FROM scoped_runs r JOIN ancestors a ON r.id = a.parent_run_id
)
SELECT id FROM ancestors WHERE parent_run_id IS NULL`, orgID, factoryID, runID).Row().Scan(&rootID)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, ErrSubscriptionTaskAssociation
	}
	return rootID, err
}

func lockSubscriptionOwnerRun(tx *gorm.DB, runID uuid.UUID, nonblocking bool) error {
	locking := clause.Locking{Strength: lockingForUpdateNoKey}
	if nonblocking {
		locking.Options = "SKIP LOCKED"
	}
	err := tx.Clauses(locking).Select("id").First(&CanvasRun{}, "id = ?", runID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if nonblocking {
			return &CodexConnectionBusyError{}
		}
		return ErrSubscriptionTaskAssociation
	}
	return err
}

func pinSubscriptionRunOwner(tx *gorm.DB, factory *Factory, rootID, leaseOwnerID uuid.UUID) (uuid.UUID, error) {
	if err := lockSubscriptionOwnerRun(tx, rootID, true); err != nil {
		return uuid.Nil, err
	}
	assignment, err := FindFactoryRunAssignment(tx, rootID, AssignmentPurposeCodexSubscription)
	if err == nil {
		return assignment.OwnerUserID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, err
	}
	ownerID := leaseOwnerID
	if ownerID == uuid.Nil {
		ownerID, err = subscriptionLeasedRunOwner(tx, factory, rootID)
		if err != nil {
			return uuid.Nil, err
		}
	}
	if ownerID == uuid.Nil {
		ownerID, err = factory.NextSubscriptionAssignee(tx, true)
		if err != nil {
			return uuid.Nil, err
		}
	}
	assignment = &FactoryRunAssignment{
		RunID: rootID, Purpose: AssignmentPurposeCodexSubscription, FactoryID: factory.ID,
		OwnerUserID: ownerID,
	}
	if err := assignment.Create(tx); err != nil {
		return uuid.Nil, err
	}
	return ownerID, nil
}

func subscriptionLeasedRunOwner(tx *gorm.DB, factory *Factory, runID uuid.UUID) (uuid.UUID, error) {
	var owners []uuid.UUID
	err := tx.Raw(`
WITH RECURSIVE descendants AS (
 SELECT id FROM workflow_runs WHERE id = ?
 UNION
 SELECT r.id FROM workflow_runs r JOIN descendants d ON r.parent_run_id = d.id
 JOIN workflows w ON w.id = r.workflow_id AND w.organization_id = ? AND w.factory_id = ?
), tasks AS (
 SELECT kv.value AS task_id FROM descendants d
 JOIN workflow_node_executions e ON e.run_id = d.id
 JOIN workflow_node_execution_kvs kv ON kv.execution_id = e.id AND kv.workflow_id = e.workflow_id AND kv.node_id = e.node_id AND kv.key = 'task_id'
)
SELECT c.owner_user_id FROM tasks t
JOIN factory_codex_leases l ON l.task_id::text = t.task_id AND l.purpose = 'run' AND l.revoked_at IS NULL
JOIN factory_codex_connections c ON c.id = l.connection_id
WHERE c.organization_id = ? AND l.factory_id = ?
UNION
SELECT c.owner_user_id FROM tasks t
JOIN factory_claude_run_leases l ON l.task_id::text = t.task_id
JOIN factory_claude_connections c ON c.id = l.connection_id AND c.revocation_pending_at IS NULL
WHERE c.organization_id = ? AND l.factory_id = ?
UNION
SELECT l.owner_user_id FROM tasks t
JOIN factory_cursor_run_leases l ON l.task_id::text = t.task_id
JOIN cursor_connections c ON c.id = l.connection_id AND c.owner_user_id = l.owner_user_id
WHERE c.organization_id = ? AND l.factory_id = ?
 AND c.credential_expires_at > statement_timestamp() AND sha256(c.credential_ciphertext) = l.credential_version`,
		runID, factory.OrganizationID, factory.ID, factory.OrganizationID, factory.ID,
		factory.OrganizationID, factory.ID, factory.OrganizationID, factory.ID).
		Scan(&owners).Error
	if err != nil {
		return uuid.Nil, err
	}
	if len(owners) > 1 {
		return uuid.Nil, ErrSubscriptionTaskAssociation
	}
	if len(owners) == 0 {
		return uuid.Nil, nil
	}
	return owners[0], nil
}

// Execution links authorize subscriptions. A creator link only records where a
// task came from and can name tasks owned by several different members.
// The task chat binding links an assistant run to its task. A chat on a task
// without an owner keeps the taskless owner.
func subscriptionExecutionWorkOrdersForRun(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) ([]FactoryWorkOrder, error) {
	var orders []FactoryWorkOrder
	err := tx.Raw(`
WITH RECURSIVE ancestors AS (
 SELECT id, parent_run_id FROM workflow_runs WHERE id = ?
 UNION
 SELECT r.id, r.parent_run_id FROM workflow_runs r JOIN ancestors a ON r.id = a.parent_run_id
), execution_tasks AS (
 SELECT e.work_order_id FROM factory_work_order_executions e JOIN ancestors a ON a.id = e.run_id
 UNION
 SELECT s.draft_work_order_id FROM factory_planning_sessions s JOIN ancestors a ON a.id = s.canvas_run_id
 WHERE s.draft_work_order_id IS NOT NULL
 UNION
 SELECT f.work_order_id FROM factory_work_order_refinement_runs f JOIN ancestors a ON a.id = f.run_id
 UNION
 SELECT p.work_order_id FROM factory_pull_request_runs r JOIN ancestors a ON a.id = r.run_id
 JOIN factory_pull_requests p ON p.id = r.pull_request_id
 UNION
 SELECT c.work_order_id FROM task_chats c JOIN ancestors a ON a.id = c.canvas_run_id
 WHERE EXISTS (SELECT 1 FROM factory_work_order_assignees w WHERE w.work_order_id = c.work_order_id)
)
SELECT DISTINCT o.* FROM factory_work_orders o WHERE o.id IN (SELECT work_order_id FROM execution_tasks)
 OR (o.source_run_id IN (SELECT id FROM ancestors) AND (o.organization_id <> ? OR o.factory_id <> ?))`, runID, orgID, factoryID).
		Scan(&orders).Error
	if err != nil {
		return nil, err
	}
	for _, order := range orders {
		if order.OrganizationID != orgID || order.FactoryID != factoryID {
			return nil, ErrSubscriptionTaskAssociation
		}
	}
	return orders, nil
}
