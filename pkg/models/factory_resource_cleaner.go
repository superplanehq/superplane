package models

import (
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// FactoryResourceCleaner hard-deletes factory-owned rows in FK-safe order
// after all factory canvases are gone. File objects are deleted by the
// cleanup worker before Run. Each Run deletes at most limit rows
// total so large factories finish across ticks without long transactions.
type FactoryResourceCleaner struct {
	tx      *gorm.DB
	factory *Factory
	limit   int
}

func NewFactoryResourceCleaner(tx *gorm.DB, factory *Factory) *FactoryResourceCleaner {
	return &FactoryResourceCleaner{
		tx:      tx,
		factory: factory,
		limit:   500,
	}
}

func (c *FactoryResourceCleaner) WithLimit(limit int) *FactoryResourceCleaner {
	c.limit = limit
	return c
}

// Run deletes up to limit rows. complete is true when the factory row itself
// was hard-deleted.
func (c *FactoryResourceCleaner) Run() (deleted int64, complete bool, err error) {
	if c.limit <= 0 {
		return 0, false, nil
	}

	factoryID := c.factory.ID
	factoryOrders := c.tx.Model(&FactoryWorkOrder{}).Select("id").Where("factory_id = ?", factoryID)
	factorySessions := c.tx.Model(&FactoryPlanningSession{}).Select("id").Where("factory_id = ?", factoryID)

	// Steps run in FK-safe order: every RESTRICT child goes before its parent.
	steps := []struct {
		name string
		run  func(limit int) (int64, error)
	}{
		// Queue items FK-reference line dispatches, work orders, and lines.
		{"delete factory work order queue items", c.deleteByFactory(&FactoryWorkOrderQueueItem{})},
		{"delete factory work order executions", c.deleteByFactory(&FactoryWorkOrderExecution{})},
		// Line dispatches are the parent of executions.
		{"delete factory work order line dispatches", c.deleteByFactory(&FactoryWorkOrderLineDispatch{})},
		{"delete factory work order events", func(limit int) (int64, error) {
			return deleteRowsLimited(c.tx, &FactoryWorkOrderEvent{}, limit, "work_order_id IN (?)", factoryOrders)
		}},
		{"delete factory work order checks", c.deleteByFactory(&FactoryWorkOrderCheck{})},
		{"delete factory work order artifacts", c.deleteByFactory(&FactoryWorkOrderArtifact{})},
		// Mentions cascade with their comment, but deleting them first keeps
		// each tick within budget.
		{"delete factory work order comment mentions", func(limit int) (int64, error) {
			return deleteFactoryCommentMentionsLimited(c.tx, factoryID, limit)
		}},
		{"delete factory work order comments", c.deleteByFactory(&FactoryWorkOrderComment{})},
		{"delete factory work order assignees", func(limit int) (int64, error) {
			return deleteFactoryAssigneesLimited(c.tx, factoryID, limit)
		}},
		{"delete factory planning session work orders", func(limit int) (int64, error) {
			return deleteFactoryPlanningSessionWorkOrdersLimited(c.tx, factoryID, limit)
		}},
		// Messages and activities cascade with their session, but deleting
		// them first keeps each tick within budget.
		{"delete factory planning session messages", func(limit int) (int64, error) {
			return deleteRowsLimited(c.tx, &PlanningSessionMessage{}, limit, "session_id IN (?)", factorySessions)
		}},
		{"delete factory planning session activities", func(limit int) (int64, error) {
			return deleteRowsLimited(c.tx, &PlanningSessionActivity{}, limit, "session_id IN (?)", factorySessions)
		}},
		{"delete factory planning sessions", c.deleteByFactory(&FactoryPlanningSession{})},
		{"clear factory pull request current revisions", func(limit int) (int64, error) {
			return clearFactoryPullRequestCurrentRevisionsLimited(c.tx, factoryID, limit)
		}},
		{"delete factory pull request runs", func(limit int) (int64, error) {
			return deleteFactoryPullRequestRunsLimited(c.tx, factoryID, limit)
		}},
		{"delete factory pull request revisions", func(limit int) (int64, error) {
			return deleteFactoryPullRequestRevisionsLimited(c.tx, factoryID, limit)
		}},
		{"delete factory pull requests", c.deleteByFactory(&FactoryPullRequest{})},
		{"delete factory work orders", func(limit int) (int64, error) {
			return deleteOrphanFactoryWorkOrdersLimited(c.tx, factoryID, limit)
		}},
		{"delete factory lines", c.deleteByFactory(&FactoryLine{})},
		// Canvas cleanup normally removes these along with the intake canvas.
		// This is the backstop for a factory whose canvases went away another way.
		{"delete factory intakes", c.deleteByFactory(&FactoryIntake{})},
		{"delete factory PR feedback handlers", c.deleteByFactory(&FactoryPRFeedbackHandler{})},
		// Agent resource secrets cascade with their resource.
		{"delete factory agent resources", c.deleteByFactory(&FactoryAgentResource{})},
		// Only run leases carry a factory_id; login leases never do. A run
		// lease left behind keeps its Codex connection busy, so delete it.
		{"delete factory codex leases", c.deleteByFactory(&FactoryCodexLease{})},
	}

	remaining := c.limit
	for _, step := range steps {
		count, err := step.run(remaining)
		if err != nil {
			return deleted, false, fmt.Errorf("%s: %w", step.name, err)
		}
		deleted += count
		remaining -= int(count)
		if remaining <= 0 {
			return deleted, false, nil
		}
	}

	empty, err := c.factoryDomainEmpty()
	if err != nil {
		return deleted, false, err
	}
	if !empty {
		return deleted, false, nil
	}

	result := c.tx.Unscoped().Where("id = ?", factoryID).Delete(&Factory{})
	if result.Error != nil {
		return deleted, false, fmt.Errorf("hard delete factory: %w", result.Error)
	}
	deleted += result.RowsAffected

	return deleted, result.RowsAffected > 0, nil
}

func (c *FactoryResourceCleaner) deleteByFactory(model any) func(limit int) (int64, error) {
	return func(limit int) (int64, error) {
		return deleteRowsLimited(c.tx, model, limit, "factory_id = ?", c.factory.ID)
	}
}

// factoryDomainEmpty reports whether every table with a RESTRICT FK to the
// factory is empty for it, so the factory row can be hard-deleted. Canvases
// (workflows) are not checked here: the cleanup worker waits for them first.
func (c *FactoryResourceCleaner) factoryDomainEmpty() (bool, error) {
	tables := []any{
		&FactoryWorkOrderQueueItem{},
		&FactoryWorkOrderExecution{},
		&FactoryWorkOrderLineDispatch{},
		&FactoryWorkOrderCheck{},
		&FactoryWorkOrderArtifact{},
		&FactoryWorkOrderComment{},
		&FactoryPlanningSession{},
		&FactoryWorkOrder{},
		&FactoryLine{},
		&FactoryIntake{},
		&FactoryPRFeedbackHandler{},
		&FactoryPullRequest{},
		&FactoryAgentResource{},
		&FactoryCodexLease{},
		&FactoryClaudeRunLease{}, // Wait for the runner cleanup worker to drain active task credentials.
		&File{},
	}
	for _, model := range tables {
		var count int64
		if err := c.tx.Model(model).Where("factory_id = ?", c.factory.ID).Limit(1).Count(&count).Error; err != nil {
			return false, err
		}
		if count > 0 {
			return false, nil
		}
	}
	return true, nil
}

func deleteFactoryCommentMentionsLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	// Composite PK, so delete through a bounded subquery like assignees.
	result := tx.Exec(`
		DELETE FROM factory_work_order_comment_mentions AS mentions
		USING (
			SELECT candidate.comment_id, candidate.user_id
			FROM factory_work_order_comment_mentions AS candidate
			JOIN factory_work_order_comments ON factory_work_order_comments.id = candidate.comment_id
			WHERE factory_work_order_comments.factory_id = ?
			LIMIT ?
		) AS doomed
		WHERE mentions.comment_id = doomed.comment_id
		  AND mentions.user_id = doomed.user_id
	`, factoryID, limit)
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}

func deleteFactoryPlanningSessionWorkOrdersLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	// Links can point at this factory through either the session or the
	// work order, and both FKs block the factory cleanup.
	result := tx.Exec(`
		DELETE FROM factory_planning_session_work_orders AS links
		USING (
			SELECT candidate.session_id, candidate.work_order_id
			FROM factory_planning_session_work_orders AS candidate
			WHERE candidate.session_id IN (
				SELECT id FROM factory_planning_sessions WHERE factory_id = ?
			)
			OR candidate.work_order_id IN (
				SELECT id FROM factory_work_orders WHERE factory_id = ?
			)
			LIMIT ?
		) AS doomed
		WHERE links.session_id = doomed.session_id
		  AND links.work_order_id = doomed.work_order_id
	`, factoryID, factoryID, limit)
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}

func deleteFactoryAssigneesLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	// Composite PK — one DELETE with a bounded subquery keeps large factories predictable.
	result := tx.Exec(`
		DELETE FROM factory_work_order_assignees AS assignees
		USING (
			SELECT candidate.work_order_id, candidate.user_id
			FROM factory_work_order_assignees AS candidate
			JOIN factory_work_orders ON factory_work_orders.id = candidate.work_order_id
			WHERE factory_work_orders.factory_id = ?
			LIMIT ?
		) AS doomed
		WHERE assignees.work_order_id = doomed.work_order_id
		  AND assignees.user_id = doomed.user_id
	`, factoryID, limit)
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}

func clearFactoryPullRequestCurrentRevisionsLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	subQuery := tx.Model(&FactoryPullRequest{}).
		Select("id").
		Where("factory_id = ? AND current_revision_id IS NOT NULL", factoryID).
		Limit(limit)
	result := tx.Model(&FactoryPullRequest{}).
		Where("id IN (?)", subQuery).
		Update("current_revision_id", nil)
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

func deleteFactoryPullRequestRevisionsLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	subQuery := tx.Model(&FactoryPullRequestRevision{}).
		Select("factory_pull_request_revisions.id").
		Joins("JOIN factory_pull_requests ON factory_pull_requests.id = factory_pull_request_revisions.pull_request_id").
		Where("factory_pull_requests.factory_id = ?", factoryID).
		Limit(limit)
	result := tx.Where("id IN (?)", subQuery).Delete(&FactoryPullRequestRevision{})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

func deleteFactoryPullRequestRunsLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	result := tx.Exec(`
		DELETE FROM factory_pull_request_runs AS links
		USING (
			SELECT candidate.pull_request_id, candidate.run_id
			FROM factory_pull_request_runs AS candidate
			JOIN factory_pull_requests ON factory_pull_requests.id = candidate.pull_request_id
			WHERE factory_pull_requests.factory_id = ?
			LIMIT ?
		) AS doomed
		WHERE links.pull_request_id = doomed.pull_request_id
		  AND links.run_id = doomed.run_id
	`, factoryID, limit)
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}

func deleteOrphanFactoryWorkOrdersLimited(tx *gorm.DB, factoryID uuid.UUID, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	// Only delete orders whose children are already gone so each tick stays within budget.
	subQuery := tx.Model(&FactoryWorkOrder{}).
		Select("factory_work_orders.id").
		Where("factory_work_orders.factory_id = ?", factoryID).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_events
				WHERE factory_work_order_events.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_assignees
				WHERE factory_work_order_assignees.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_executions
				WHERE factory_work_order_executions.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_line_dispatches
				WHERE factory_work_order_line_dispatches.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_queue_items
				WHERE factory_work_order_queue_items.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_checks
				WHERE factory_work_order_checks.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_pull_requests
				WHERE factory_pull_requests.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_artifacts
				WHERE factory_work_order_artifacts.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_work_order_comments
				WHERE factory_work_order_comments.work_order_id = factory_work_orders.id
			)`).
		Where(`
			NOT EXISTS (
				SELECT 1 FROM factory_planning_session_work_orders
				WHERE factory_planning_session_work_orders.work_order_id = factory_work_orders.id
			)`).
		// File objects are deleted by the cleanup worker. Leave the order
		// until those rows are gone so the FK does not fail.
		Where(`
			NOT EXISTS (
				SELECT 1 FROM files
				WHERE files.work_order_id = factory_work_orders.id
			)`).
		Limit(limit)

	result := tx.Where("id IN (?)", subQuery).Delete(&FactoryWorkOrder{})
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}
