package models

import (
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SubscriptionAssigneeForCreatedTask shares a taskless run's reserved turn with
// its first new task. The caller inserts that task in the same transaction.
// No rotation or unused turn returns gorm.ErrRecordNotFound for legacy intake.
func (f *Factory) SubscriptionAssigneeForCreatedTask(tx *gorm.DB, runID uuid.UUID) (uuid.UUID, error) {
	var ownerID uuid.UUID
	err := tx.Transaction(func(tx *gorm.DB) error {
		run, err := subscriptionRootRun(tx, f.OrganizationID, f.ID, runID)
		if err != nil {
			return err
		}
		run, err = lockSubscriptionOwnerRun(tx, run.ID)
		if err != nil {
			return err
		}
		orders, err := subscriptionExecutionWorkOrdersForRun(tx, f.OrganizationID, f.ID, runID)
		if err != nil {
			return err
		}
		if len(orders) > 1 {
			return ErrSubscriptionTaskAssociation
		}
		assignment, err := FindFactoryRunAssignment(tx, run.ID, AssignmentPurposeCodexSubscription)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		taskless := len(orders) == 0
		if taskless && assignment != nil && !assignment.FirstTaskUsed {
			ownerID = assignment.OwnerUserID
			return assignment.MarkFirstTaskUsed(tx)
		}
		current, err := FindFactory(tx, f.OrganizationID, f.ID)
		if err != nil {
			return err
		}
		if !current.UsesCodexRoundRobin() {
			return gorm.ErrRecordNotFound
		}
		if taskless && assignment == nil {
			ownerID, err = subscriptionLeasedRunOwner(tx, current, run.ID)
			if err != nil {
				return err
			}
			if ownerID != uuid.Nil {
				assignment = &FactoryRunAssignment{
					RunID: run.ID, Purpose: AssignmentPurposeCodexSubscription, FactoryID: f.ID,
					OwnerUserID: ownerID, FirstTaskUsed: true,
				}
				return assignment.Create(tx)
			}
		}
		ownerID, err = current.NextSubscriptionAssignee(tx)
		return err
	})
	return ownerID, err
}

func subscriptionRootRun(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) (*CanvasRun, error) {
	seen := map[uuid.UUID]bool{}
	for {
		if seen[runID] {
			return nil, ErrSubscriptionTaskAssociation
		}
		seen[runID] = true
		var run CanvasRun
		err := tx.Joins("JOIN workflows w ON w.id = workflow_runs.workflow_id AND w.deleted_at IS NULL").
			Joins("JOIN workflow_versions v ON v.id = workflow_runs.version_id AND v.workflow_id = w.id").
			Where("workflow_runs.id = ? AND w.organization_id = ? AND w.factory_id = ?", runID, orgID, factoryID).
			First(&run).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSubscriptionTaskAssociation
		}
		if err != nil {
			return nil, err
		}
		if run.ParentRunID == nil {
			return &run, nil
		}
		runID = *run.ParentRunID
	}
}

func lockSubscriptionOwnerRun(tx *gorm.DB, runID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun
	err := tx.Clauses(clause.Locking{Strength: lockingForUpdateNoKey, Options: "SKIP LOCKED"}).
		Where("id = ?", runID).First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &CodexConnectionBusyError{}
	}
	return &run, err
}

func pinSubscriptionRunOwner(tx *gorm.DB, factory *Factory, run *CanvasRun, leaseOwnerID uuid.UUID) (uuid.UUID, error) {
	_, err := lockSubscriptionOwnerRun(tx, run.ID)
	if err != nil {
		return uuid.Nil, err
	}
	assignment, err := FindFactoryRunAssignment(tx, run.ID, AssignmentPurposeCodexSubscription)
	if err == nil {
		return assignment.OwnerUserID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, err
	}
	ownerID := leaseOwnerID
	if ownerID == uuid.Nil {
		ownerID, err = subscriptionLeasedRunOwner(tx, factory, run.ID)
		if err != nil {
			return uuid.Nil, err
		}
	}
	if ownerID == uuid.Nil {
		ownerID, err = factory.NextSubscriptionAssignee(tx)
		if err != nil {
			return uuid.Nil, err
		}
	}
	assignment = &FactoryRunAssignment{
		RunID: run.ID, Purpose: AssignmentPurposeCodexSubscription, FactoryID: factory.ID,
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
)
SELECT DISTINCT c.owner_user_id FROM descendants d
JOIN workflow_node_executions e ON e.run_id = d.id
JOIN workflow_node_execution_kvs kv ON kv.execution_id = e.id AND kv.workflow_id = e.workflow_id AND kv.node_id = e.node_id AND kv.key = 'task_id'
JOIN factory_codex_leases l ON l.task_id::text = kv.value AND l.purpose = 'run' AND l.revoked_at IS NULL
JOIN factory_codex_connections c ON c.id = l.connection_id
WHERE c.organization_id = ? AND l.factory_id = ?`, runID, factory.OrganizationID, factory.ID, factory.OrganizationID, factory.ID).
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
