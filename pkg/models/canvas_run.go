package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CanvasRunStatePending    = "pending"
	CanvasRunStateStarted    = "started"
	CanvasRunStateCancelling = "cancelling"
	CanvasRunStateFinished   = "finished"

	CanvasRunResultPassed    = core.RunResultPassed
	CanvasRunResultFailed    = core.RunResultFailed
	CanvasRunResultCancelled = core.RunResultCancelled

	// Used when locking rows to update non-key columns only, so concurrent child
	// inserts referencing the row via FK are not blocked (PostgreSQL FOR NO KEY UPDATE).
	lockingForUpdateNoKey = "NO KEY UPDATE"
)

type CanvasRun struct {
	ID                uuid.UUID `gorm:"primaryKey;default:uuid_generate_v4()"`
	WorkflowID        uuid.UUID
	NodeID            string
	VersionID         uuid.UUID
	ParentRunID       *uuid.UUID
	ParentWorkflowID  *uuid.UUID
	ParentExecutionID *uuid.UUID
	Callbacks         datatypes.JSONSlice[core.RunCallback]
	Input             JSONValue
	State             string
	Result            string
	Errors            datatypes.JSONSlice[RunError]
	CreatedAt         *time.Time
	UpdatedAt         *time.Time
	CancelledAt       *time.Time
	CancelledBy       *uuid.UUID
	FinishedAt        *time.Time
	FactoryContext    *datatypes.JSONType[FactoryRunContext] `gorm:"type:jsonb"`

	// Loaded by the creator so BeforeCreate does not read them again.
	canvas  *Canvas
	version *CanvasVersion
}

type RunDeletionSummary struct {
	Runs             int64
	Events           int64
	NodeExecutions   int64
	NodeRequests     int64
	NodeExecutionKVs int64
	NodeQueueItems   int64
}

func (s *RunDeletionSummary) TotalRecords() int64 {
	return s.Runs + s.Events + s.NodeExecutions + s.NodeRequests + s.NodeExecutionKVs + s.NodeQueueItems
}

func (r *CanvasRun) TableName() string {
	return "workflow_runs"
}

func FindCanvasRunInTransaction(db *gorm.DB, workflowID, runID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun
	err := db.
		Where("workflow_id = ?", workflowID).
		Where("id = ?", runID).
		First(&run).
		Error
	if err != nil {
		return nil, err
	}

	return &run, nil
}

func FindUnscopedCanvasRun(db *gorm.DB, runID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun
	err := db.Where("id = ?", runID).First(&run).Error
	if err != nil {
		return nil, err
	}

	return &run, nil
}

func FindCanvasRunByRootEventInTransaction(db *gorm.DB, rootEventID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun
	err := db.
		Joins("INNER JOIN workflow_events ON workflow_events.run_id = workflow_runs.id").
		Where("workflow_events.id = ?", rootEventID).
		First(&run).
		Error
	if err != nil {
		return nil, err
	}

	return &run, nil
}

func FindRootEventForRun(tx *gorm.DB, runID uuid.UUID) (*CanvasEvent, error) {
	var execution CanvasNodeExecution
	err := tx.
		Select("root_event_id").
		Where("run_id = ?", runID).
		First(&execution).
		Error
	if err != nil {
		return nil, err
	}

	return FindCanvasEventInTransaction(tx, execution.RootEventID)
}

func FindOrCreateCanvasRunForRootEventInTransaction(tx *gorm.DB, rootEvent *CanvasEvent) (*CanvasRun, error) {
	if rootEvent.RunID != uuid.Nil {
		run, err := FindCanvasRunInTransaction(tx, rootEvent.WorkflowID, rootEvent.RunID)
		if err != nil {
			return nil, err
		}

		if err := ensureCanvasRunNodeID(tx, run, rootEvent.NodeID); err != nil {
			return nil, err
		}

		return run, nil
	}

	run, err := FindCanvasRunByRootEventInTransaction(tx, rootEvent.ID)
	if err == nil {
		if err := ensureCanvasRunNodeID(tx, run, rootEvent.NodeID); err != nil {
			return nil, err
		}

		return run, nil
	}

	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	run, err = CreateCanvasRunInTransaction(tx, rootEvent.WorkflowID, rootEvent.NodeID, CanvasRunStateStarted, "")
	if err != nil {
		return nil, err
	}

	rootEvent.RunID = run.ID
	if err := tx.Model(rootEvent).Update("run_id", run.ID).Error; err != nil {
		return nil, err
	}

	return run, nil
}

func ensureCanvasRunNodeID(tx *gorm.DB, run *CanvasRun, nodeID string) error {
	if run.NodeID != "" || nodeID == "" {
		return nil
	}

	if err := tx.Model(run).Update("node_id", nodeID).Error; err != nil {
		return err
	}

	run.NodeID = nodeID
	return nil
}

func CreateCanvasRunInTransaction(tx *gorm.DB, workflowID uuid.UUID, nodeID, state, result string) (*CanvasRun, error) {
	if nodeID == "" {
		return nil, fmt.Errorf("node id is required")
	}

	canvas, err := FindCanvasWithoutOrgScopeInTransaction(tx, workflowID)
	if err != nil {
		return nil, err
	}
	liveVersion, err := FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	run := &CanvasRun{
		WorkflowID: workflowID,
		NodeID:     nodeID,
		VersionID:  liveVersion.ID,
		State:      state,
		Result:     result,
		CreatedAt:  &now,
		UpdatedAt:  &now,
		canvas:     canvas,
		version:    liveVersion,
	}

	if state == CanvasRunStateFinished {
		run.FinishedAt = &now
	}

	if err := tx.Create(run).Error; err != nil {
		return nil, err
	}

	return run, nil
}

func ListStartedCanvasRuns(db *gorm.DB, limit int) ([]CanvasRun, error) {
	var runs []CanvasRun
	err := db.
		Where("state = ?", CanvasRunStateStarted).
		Order("updated_at ASC").
		Limit(limit).
		Find(&runs).
		Error
	if err != nil {
		return nil, err
	}

	return runs, nil
}

func ListCancellingCanvasRuns(db *gorm.DB, limit int) ([]CanvasRun, error) {
	var runs []CanvasRun
	err := db.
		Where("state = ?", CanvasRunStateCancelling).
		Order("cancelled_at DESC").
		Limit(limit).
		Find(&runs).
		Error
	if err != nil {
		return nil, err
	}

	return runs, nil
}

func ListExpiredFinishedRuns(db *gorm.DB, referenceTime time.Time, limit int) ([]CanvasRun, error) {
	var runs []CanvasRun

	query := expiredFinishedRunsQuery(db, referenceTime).
		Scopes(
			withoutRunQueueItems,
			withoutActiveRunExecutions,
			withoutPendingRunRequests,
			oldestCanvasRunsFirst,
		)

	if limit > 0 {
		query = query.Limit(limit)
	}

	err := query.Find(&runs).Error
	if err != nil {
		return nil, err
	}

	return runs, nil
}

func LockExpiredFinishedRun(db *gorm.DB, referenceTime time.Time, runID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun

	err := expiredFinishedRunsQuery(db, referenceTime).
		Scopes(
			lockCanvasRunsForUpdate,
			withoutRunQueueItems,
			withoutActiveRunExecutions,
			withoutPendingRunRequests,
		).
		Where("workflow_runs.id = ?", runID).
		First(&run).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}

		return nil, err
	}

	return &run, nil
}

func expiredFinishedRunsQuery(tx *gorm.DB, referenceTime time.Time) *gorm.DB {
	return tx.
		Table("workflow_runs").
		Select("workflow_runs.*").
		Joins("JOIN workflows ON workflow_runs.workflow_id = workflows.id").
		Joins("JOIN organizations ON workflows.organization_id = organizations.id").
		Where("organizations.usage_retention_window_days IS NOT NULL").
		Where("organizations.usage_retention_window_days > 0").
		// Keep the fixed state literal so generic plans can use the partial index.
		Where("workflow_runs.state = 'finished'").
		Where("workflow_runs.finished_at IS NOT NULL").
		// No run can expire before the shortest enabled retention window.
		Where(`workflow_runs.finished_at < (
			SELECT ?::timestamp - MIN(usage_retention_window_days) * INTERVAL '1 day'
			FROM organizations
			WHERE usage_retention_window_days > 0
		)`, referenceTime.UTC()).
		Where("workflow_runs.finished_at + (organizations.usage_retention_window_days * INTERVAL '1 day') < ?", referenceTime.UTC())
}

func (c *Canvas) ListRuns(db *gorm.DB, limit int) ([]CanvasRun, error) {
	var runs []CanvasRun

	query := db.
		Model(&CanvasRun{}).
		Where("workflow_id = ?", c.ID).
		Order("created_at ASC")

	if limit > 0 {
		query = query.Limit(limit)
	}

	err := query.Find(&runs).Error
	if err != nil {
		return nil, err
	}

	return runs, nil
}

func LockCanvasRun(db *gorm.DB, workflowID, runID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun

	err := db.
		Scopes(lockCanvasRunsForUpdate).
		Where("workflow_id = ?", workflowID).
		Where("id = ?", runID).
		First(&run).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}

		return nil, err
	}

	return &run, nil
}

func (r *CanvasRun) DeleteChain(db *gorm.DB) (*RunDeletionSummary, error) {
	summary := &RunDeletionSummary{}

	// In-flight factory steps would stay pending/running after run_id is
	// set to NULL and hold a parallelism slot forever. Finish those as
	// cancelled first. Finished history rows stay; the FK SET NULL keeps
	// them after this run is removed.
	if err := abortInFlightFactoryStepForDeletedRun(db, r.ID); err != nil {
		return nil, err
	}

	var executionIDs []uuid.UUID
	err := db.
		Model(&CanvasNodeExecution{}).
		Where("run_id = ?", r.ID).
		Pluck("id", &executionIDs).
		Error
	if err != nil {
		return nil, err
	}

	if len(executionIDs) > 0 {
		count, err := deleteRows(db, &CanvasNodeRequest{}, "execution_id IN ?", executionIDs)
		if err != nil {
			return nil, err
		}
		summary.NodeRequests = count

		count, err = deleteRows(db, &CanvasNodeExecutionKV{}, "execution_id IN ?", executionIDs)
		if err != nil {
			return nil, err
		}
		summary.NodeExecutionKVs = count

		count, err = deleteRows(db, &CanvasEvent{}, "execution_id IN ?", executionIDs)
		if err != nil {
			return nil, err
		}
		summary.Events += count

		count, err = deleteRows(db, &CanvasNodeExecution{}, "run_id = ?", r.ID)
		if err != nil {
			return nil, err
		}
		summary.NodeExecutions = count
	}

	count, err := deleteRows(db, &CanvasNodeQueueItem{}, "run_id = ?", r.ID)
	if err != nil {
		return nil, err
	}
	summary.NodeQueueItems = count

	count, err = deleteRows(db, &CanvasEvent{}, "run_id = ?", r.ID)
	if err != nil {
		return nil, err
	}
	summary.Events += count

	if err := db.Model(&FactoryPullRequest{}).
		Where("active_mutation_run_id = ?", r.ID).
		Update("active_mutation_run_id", nil).Error; err != nil {
		return nil, err
	}

	if _, err := deleteRows(db, &FactoryPullRequestRun{}, "run_id = ?", r.ID); err != nil {
		return nil, err
	}

	count, err = deleteRows(db, &CanvasRun{}, "id = ?", r.ID)
	if err != nil {
		return nil, err
	}
	summary.Runs = count

	return summary, nil
}

func deleteRows(db *gorm.DB, model any, query string, args ...any) (int64, error) {
	result := db.Where(query, args...).Delete(model)
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}

func deleteRowsLimited(db *gorm.DB, model any, limit int, query string, args ...any) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}

	// PostgreSQL does not support DELETE ... LIMIT; select matching IDs first.
	subQuery := db.Model(model).Select("id").Where(query, args...).Limit(limit)
	result := db.Where("id IN (?)", subQuery).Delete(model)
	if result.Error != nil {
		return 0, result.Error
	}

	return result.RowsAffected, nil
}

func lockCanvasRunsForUpdate(tx *gorm.DB) *gorm.DB {
	return tx.Clauses(clause.Locking{
		Strength: "UPDATE",
		Table:    clause.Table{Name: "workflow_runs"},
		Options:  "SKIP LOCKED",
	})
}

func withoutRunQueueItems(tx *gorm.DB) *gorm.DB {
	return tx.Where(`
		NOT EXISTS (
			SELECT 1
			FROM workflow_node_queue_items
			WHERE workflow_node_queue_items.run_id = workflow_runs.id
		)
	`)
}

func withoutActiveRunExecutions(tx *gorm.DB) *gorm.DB {
	return tx.Where(`
		NOT EXISTS (
			SELECT 1
			FROM workflow_node_executions
			WHERE workflow_node_executions.run_id = workflow_runs.id
			AND workflow_node_executions.state IN ?
		)
	`, []string{CanvasNodeExecutionStatePending, CanvasNodeExecutionStateStarted, CanvasNodeExecutionStateCancelling})
}

func withoutPendingRunRequests(tx *gorm.DB) *gorm.DB {
	return tx.Where(`
		NOT EXISTS (
			SELECT 1
			FROM workflow_node_requests
			INNER JOIN workflow_node_executions ON workflow_node_requests.execution_id = workflow_node_executions.id
			WHERE workflow_node_executions.run_id = workflow_runs.id
			AND workflow_node_requests.state = ?
		)
	`, NodeExecutionRequestStatePending)
}

func oldestCanvasRunsFirst(tx *gorm.DB) *gorm.DB {
	return tx.Order("workflow_runs.finished_at ASC")
}

type CanvasRunFilters struct {
	States     []string
	Results    []string
	Search     string
	TriggerIDs []string
}

func ListCanvasRuns(tx *gorm.DB, workflowID uuid.UUID, limit int, beforeTime *time.Time, filters CanvasRunFilters) ([]CanvasRun, error) {
	var runs []CanvasRun
	query := tx.
		Where("workflow_id = ?", workflowID).
		Order("created_at DESC").
		Limit(limit)

	query = applyCanvasRunFilters(query, filters)

	if beforeTime != nil {
		query = query.Where("created_at < ?", beforeTime)
	}

	err := query.Find(&runs).Error
	if err != nil {
		return nil, err
	}

	return runs, nil
}

func CountCanvasRuns(tx *gorm.DB, workflowID uuid.UUID, filters CanvasRunFilters) (int64, error) {
	var count int64
	query := tx.
		Model(&CanvasRun{}).
		Where("workflow_id = ?", workflowID)

	query = applyCanvasRunFilters(query, filters)

	err := query.Count(&count).Error
	if err != nil {
		return 0, err
	}

	return count, nil
}

func applyCanvasRunFilters(query *gorm.DB, filters CanvasRunFilters) *gorm.DB {
	if len(filters.TriggerIDs) > 0 {
		query = query.Where("workflow_runs.node_id IN ?", filters.TriggerIDs)
	}
	if search := strings.TrimSpace(filters.Search); search != "" {
		rootEvents := query.Session(&gorm.Session{NewDB: true}).
			Table("workflow_events AS root_event").Select("1").
			Where("root_event.workflow_id = workflow_runs.workflow_id").
			Where("root_event.run_id = workflow_runs.id").
			Where("root_event.execution_id IS NULL").
			Where("strpos(lower(root_event.custom_name), lower(?)) > 0", search)
		query = query.Where("EXISTS (?)", rootEvents)
	}
	hasStates := len(filters.States) > 0
	hasResults := len(filters.Results) > 0

	switch {
	case hasStates && hasResults:
		return query.Where("(state IN ? OR result IN ?)", filters.States, filters.Results)
	case hasStates:
		return query.Where("state IN ?", filters.States)
	case hasResults:
		return query.Where("result IN ?", filters.Results)
	default:
		return query
	}
}

func ListExecutionsForRunsInTransaction(tx *gorm.DB, workflowID uuid.UUID, runIDs []uuid.UUID) ([]CanvasNodeExecution, error) {
	if len(runIDs) == 0 {
		return []CanvasNodeExecution{}, nil
	}

	var executions []CanvasNodeExecution
	err := tx.
		Where("workflow_id = ?", workflowID).
		Where("run_id IN ?", runIDs).
		Order("created_at ASC").
		Find(&executions).
		Error
	if err != nil {
		return nil, err
	}

	return executions, nil
}

func LockCanvasRunInTransaction(tx *gorm.DB, runID uuid.UUID) (*CanvasRun, error) {
	return lockCanvasRun(tx, runID, "")
}

// TryLockCanvasRun returns an error if another transaction holds the run lock.
func TryLockCanvasRun(tx *gorm.DB, runID uuid.UUID) (*CanvasRun, error) {
	return lockCanvasRun(tx, runID, "NOWAIT")
}

func lockCanvasRun(tx *gorm.DB, runID uuid.UUID, options string) (*CanvasRun, error) {
	var run CanvasRun
	err := tx.
		// Run finalization checks for open child work before marking the run
		// finished. Use FOR UPDATE, not FOR NO KEY UPDATE, so concurrent FK
		// inserts for events, queue items, or executions cannot appear between
		// the open-work check and the final state update.
		Clauses(clause.Locking{Strength: "UPDATE", Options: options}).
		Where("id = ?", runID).
		First(&run).
		Error
	if err != nil {
		return nil, err
	}

	return &run, nil
}

type OpenCanvasRunWork struct {
	HasActiveExecutions bool
	HasQueueItems       bool
	HasPendingEvents    bool
}

func (r *CanvasRun) FindOpenWork(tx *gorm.DB) (*OpenCanvasRunWork, error) {
	var result OpenCanvasRunWork
	err := tx.Raw(`
		SELECT
			EXISTS (
				SELECT 1
				FROM workflow_node_executions
				WHERE run_id = ?
				AND state IN (?, ?, ?)
			) AS has_active_executions,
			EXISTS (
				SELECT 1
				FROM workflow_node_queue_items
				WHERE run_id = ?
			) AS has_queue_items,
			EXISTS (
				SELECT 1
				FROM workflow_events
				WHERE run_id = ?
				AND state = ?
			) AS has_pending_events
	`,
		r.ID,
		CanvasNodeExecutionStatePending,
		CanvasNodeExecutionStateStarted,
		CanvasNodeExecutionStateCancelling,
		r.ID,
		r.ID,
		CanvasEventStatePending,
	).Scan(&result).Error
	if err != nil {
		return nil, err
	}

	return &result, nil
}

func (r *CanvasRun) CalculateResult(tx *gorm.DB) (string, error) {
	if r.State == CanvasRunStateCancelling {
		if r.Result == CanvasRunResultPassed {
			return CanvasRunResultPassed, nil
		}
		return CanvasRunResultCancelled, nil
	}

	if len(r.Errors) > 0 {
		return CanvasRunResultFailed, nil
	}

	var result struct {
		HasFailed                bool
		HasCancelled             bool
		HasUnconsumedFailedEvent bool
	}

	err := tx.Raw(`
		SELECT
			EXISTS (
				SELECT 1
				FROM workflow_node_executions
				WHERE run_id = ?
				AND result = ?
			) AS has_failed,
			EXISTS (
				SELECT 1
				FROM workflow_node_executions
				WHERE run_id = ?
				AND result = ?
			) AS has_cancelled,
			EXISTS (
				SELECT 1
				FROM workflow_events
				WHERE run_id = ?
				AND channel = ?
				AND NOT EXISTS (
					SELECT 1
					FROM workflow_node_executions
					WHERE run_id = ?
					AND (
						event_id = workflow_events.id
						OR (
							jsonb_typeof(metadata->'eventIDs') = 'array'
							AND metadata->'eventIDs' @> to_jsonb(workflow_events.id::text)
						)
					)
				)
			) AS has_unconsumed_failed_event
	`,
		r.ID,
		CanvasNodeExecutionResultFailed,
		r.ID,
		CanvasNodeExecutionResultCancelled,
		r.ID,
		core.FailedOutputChannel,
		r.ID,
	).Scan(&result).Error
	if err != nil {
		return "", err
	}

	if result.HasFailed || result.HasUnconsumedFailedEvent {
		return CanvasRunResultFailed, nil
	}

	if result.HasCancelled {
		return CanvasRunResultCancelled, nil
	}

	return CanvasRunResultPassed, nil
}

func ListPendingRuns(tx *gorm.DB) ([]CanvasRun, error) {
	var runs []CanvasRun
	err := tx.
		Where("state = ?", CanvasRunStatePending).
		Order("created_at ASC").
		Find(&runs).
		Error
	if err != nil {
		return nil, err
	}
	return runs, nil
}

func (r *CanvasRun) FindTargetNode(tx *gorm.DB) (*CanvasNode, error) {
	node, err := FindCanvasNode(tx, r.WorkflowID, r.NodeID)
	if err != nil {
		return nil, err
	}

	return node, nil
}

func (r *CanvasRun) Start(db *gorm.DB) error {
	return db.Model(r).Update("state", CanvasRunStateStarted).Error
}

const maxRunAncestorHops = 256 // safety cap for corrupted parent_run_id cycles in the DB

var (
	// Returned when the same app entrypoint is invoked twice in one chain, e.g.
	// A/run1 -> A/run2 -> A/run1.
	ErrSubRunEntrypointCycle = errors.New("sub-run entrypoint cycle detected")

	// Returned when invoke chains cross back into an app they already visited, e.g.
	// A -> B -> C -> A.
	ErrSubRunWorkflowCycle = errors.New("sub-run workflow cycle detected")

	// Returned when the chain crosses too many app boundaries without cycling, e.g.
	// A -> B -> C -> D -> ... -> Z when Z exceeds the configured limit.
	ErrSubRunCrossWorkflowDepthExceeded = errors.New("sub-run cross-workflow depth exceeded")
)

// ValidateSubRunCreationInTransaction guards sub-run creation before a pending run is
// inserted. All checks walk the parent_run_id chain from the caller's run upward.
//
// Same-app fan-out (forEach, loop, self-invoke into the same workflow) is allowed:
// those create sibling sub-runs and do not deepen the cross-app chain.
//
// Checks (in order):
//  1. Entrypoint cycle — A/run1 -> A/run2 -> A/run1
//  2. Workflow cycle   — A -> B -> C -> A
//  3. Cross-app depth  — A -> B -> C -> D -> ... -> Z (too many app hops)
func ValidateSubRunCreation(
	tx *gorm.DB,
	parentRunID uuid.UUID,
	targetWorkflowID uuid.UUID,
	targetNodeID string,
	maxCrossWorkflowDepth int,
) error {
	if parentRunID == uuid.Nil {
		return nil
	}

	ancestors, err := collectRunAncestors(tx, parentRunID)
	if err != nil {
		return err
	}

	// Entrypoint cycle: same app AND same run (or other entry) node already
	// appears in the chain.
	//
	// Catches ping-pong inside one app, e.g. A/run1 -> A/run2 -> A/run1.
	// Does not count forEach/loop siblings: they share a parent run, so earlier
	// siblings are not ancestors of the next create.
	if targetNodeID != "" && entrypointInRuns(ancestors, targetWorkflowID, targetNodeID) {
		return fmt.Errorf("%w: workflow %s node %s already appears in the run chain",
			ErrSubRunEntrypointCycle, targetWorkflowID, targetNodeID)
	}

	// Workflow cycle: crossing back into an app that was already visited after
	// leaving it.
	//
	// Catches A -> B -> C -> A. Skipped when the parent run is already in the
	// target app (same-workflow sub-runs), e.g. forEach in A creating another
	// A/run item.
	if workflowCycleInAncestors(ancestors, targetWorkflowID) {
		return fmt.Errorf("%w: workflow %s already appears in the run chain",
			ErrSubRunWorkflowCycle, targetWorkflowID)
	}

	// Cross-workflow depth: how many times the chain switches apps on the way to
	// the new target. Same-app hops do not increase this count.
	//
	// Catches long chains like A -> B -> C -> D -> ... -> Z when depth reaches
	// maxCrossWorkflowDepth, even if Z is a new app (no cycle).
	// A -> B -> C has depth 3; A -> A -> A (self-invoke) has depth 0.
	depth := crossWorkflowDepthForSubRun(ancestors, targetWorkflowID)
	if depth >= maxCrossWorkflowDepth {
		return fmt.Errorf("%w: depth is %d (max %d)",
			ErrSubRunCrossWorkflowDepthExceeded, depth, maxCrossWorkflowDepth)
	}

	return nil
}

// collectRunAncestors loads the parent run and every ancestor in one
// query, ordered nearest-first: [parent, grandparent, ..., root].
func collectRunAncestors(tx *gorm.DB, runID uuid.UUID) ([]CanvasRun, error) {
	var ancestors []CanvasRun
	err := tx.Raw(`
		WITH RECURSIVE ancestors AS (
			SELECT id, workflow_id, node_id, parent_run_id, 1 AS depth
			FROM workflow_runs
			WHERE id = ?
			UNION ALL
			SELECT wr.id, wr.workflow_id, wr.node_id, wr.parent_run_id, a.depth + 1
			FROM workflow_runs wr
			INNER JOIN ancestors a ON wr.id = a.parent_run_id
			WHERE a.depth < ?
		)
		SELECT id, workflow_id, node_id, parent_run_id
		FROM ancestors
		ORDER BY depth ASC
	`, runID, maxRunAncestorHops).Scan(&ancestors).Error
	if err != nil {
		return nil, err
	}

	if len(ancestors) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	if len(ancestors) == maxRunAncestorHops {
		return nil, fmt.Errorf("run ancestor chain exceeded %d hops", maxRunAncestorHops)
	}

	return ancestors, nil
}

// entrypointInRuns reports whether (workflow, node) already appears in the chain.
// Example match: prior sub-run was A/run1 and the new target is A/run1.
func entrypointInRuns(runs []CanvasRun, workflowID uuid.UUID, nodeID string) bool {
	for _, run := range runs {
		if run.WorkflowID == workflowID && run.NodeID == nodeID {
			return true
		}
	}
	return false
}

// workflowCycleInAncestors detects cross-back into a previously visited app.
//
// Example: chain is C -> B -> A and the new target is A — A is found in older
// ancestors, so this returns true.
//
// ancestors[0] is the parent run. It is excluded when the parent is already in
// the target app, so same-workflow fan-out (forEach in A -> A/item) still works.
func workflowCycleInAncestors(ancestors []CanvasRun, targetWorkflowID uuid.UUID) bool {
	if len(ancestors) == 0 || ancestors[0].WorkflowID == targetWorkflowID {
		return false
	}

	for _, run := range ancestors[1:] {
		if run.WorkflowID == targetWorkflowID {
			return true
		}
	}

	return false
}

// crossWorkflowDepthForSubRun counts app-boundary crossings from the parent run
// up through the root, plus the hop into the new target when that is a different app.
//
// Examples: A -> B -> C targeting D gives depth 4; A -> A -> A (self-invoke) gives 0.
func crossWorkflowDepthForSubRun(ancestors []CanvasRun, targetWorkflowID uuid.UUID) int {
	if len(ancestors) == 0 {
		return 0
	}

	depth := 0
	if ancestors[0].WorkflowID != targetWorkflowID {
		depth++
	}

	for i := 0; i < len(ancestors)-1; i++ {
		if ancestors[i].WorkflowID != ancestors[i+1].WorkflowID {
			depth++
		}
	}

	return depth
}

func ListChildRunsByParentExecutions(tx *gorm.DB, parentWorkflowID uuid.UUID, parentExecutionIDs []uuid.UUID) ([]CanvasRun, error) {
	if len(parentExecutionIDs) == 0 {
		return []CanvasRun{}, nil
	}

	var runs []CanvasRun
	err := tx.
		Where("parent_workflow_id = ?", parentWorkflowID).
		Where("parent_execution_id IN ?", parentExecutionIDs).
		Find(&runs).
		Error
	if err != nil {
		return nil, err
	}

	return runs, nil
}

type RunCancellationDrainResult struct {
	RequestedExecutionIDs []uuid.UUID
	DeletedQueueItems     []CanvasNodeQueueItem
	SupersededEvents      []CanvasEvent
	ChildRuns             []*RunCancellationResult
}

type RunCancellationResult struct {
	Run             *CanvasRun
	Drain           *RunCancellationDrainResult
	NewlyCancelling bool
}

type runTerminationOptions struct {
	result      string
	limit       int
	lockOptions string
}

// RequestCompletion stops unfinished work while preserving a successful run result.
func (r *CanvasRun) RequestCompletion(tx *gorm.DB, completedBy *uuid.UUID) (*RunCancellationResult, error) {
	return r.requestTermination(tx, completedBy, runTerminationOptions{result: CanvasRunResultPassed})
}

func (r *CanvasRun) RequestCancellation(tx *gorm.DB, cancelledBy *uuid.UUID) (*RunCancellationResult, error) {
	return r.requestTermination(tx, cancelledBy, runTerminationOptions{})
}

// RequestUnfinishedRunCancellation fails without waiting on busy runs, including
// descendants. Callers must roll back and retry the deletion on lock contention.
func (c *Canvas) RequestUnfinishedRunCancellation(tx *gorm.DB, cancelledBy *uuid.UUID) ([]*RunCancellationResult, error) {
	var runs []CanvasRun
	if err := tx.Where("workflow_id = ? AND state <> ?", c.ID, CanvasRunStateFinished).Order("id").Find(&runs).Error; err != nil {
		return nil, err
	}
	results := make([]*RunCancellationResult, 0, len(runs))
	for i := range runs {
		result, err := runs[i].requestTermination(tx, cancelledBy, runTerminationOptions{lockOptions: "NOWAIT"})
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

// RequestCancellationBatch uses the normal lifecycle for one run. Organization
// cancellation scans every run (including descendants) independently, avoiding
// an unbounded recursive traversal while holding the organization lock.
func (r *CanvasRun) RequestCancellationBatch(tx *gorm.DB) (*RunCancellationResult, error) {
	return r.requestRunTerminationWithOptions(tx, nil, runTerminationOptions{limit: SuspensionWorkBatchSize})
}

func (r *CanvasRun) requestTermination(tx *gorm.DB, stoppedBy *uuid.UUID, options runTerminationOptions) (*RunCancellationResult, error) {
	descendants, err := listDescendantRuns(tx, r.ID)
	if err != nil {
		return nil, err
	}

	runs := make([]*CanvasRun, 0, 1+len(descendants))
	runs = append(runs, r)
	for i := range descendants {
		runs = append(runs, &descendants[i])
	}
	slices.SortFunc(runs, func(a, b *CanvasRun) int {
		return bytes.Compare(a.ID[:], b.ID[:])
	})

	var result *RunCancellationResult
	children := make([]*RunCancellationResult, 0, len(descendants))
	for _, run := range runs {
		runOptions := options
		if run.ID != r.ID {
			runOptions.result = ""
		}
		terminated, err := run.requestRunTerminationWithOptions(tx, stoppedBy, runOptions)
		if err != nil {
			return nil, err
		}
		if run.ID == r.ID {
			result = terminated
			continue
		}
		if terminated.Drain == nil {
			continue
		}
		children = append(children, terminated)
	}
	if len(children) == 0 {
		return result, nil
	}
	if result.Drain == nil {
		result.Drain = &RunCancellationDrainResult{}
	}
	result.Drain.ChildRuns = append(result.Drain.ChildRuns, children...)
	return result, nil
}

func listDescendantRuns(tx *gorm.DB, runID uuid.UUID) ([]CanvasRun, error) {
	var descendants []CanvasRun
	err := tx.Raw(`
		WITH RECURSIVE descendants AS (
			SELECT id FROM workflow_runs WHERE parent_run_id = ?
			UNION
			SELECT r.id FROM workflow_runs r JOIN descendants d ON r.parent_run_id = d.id
		)
		SELECT r.* FROM workflow_runs r JOIN descendants d ON r.id = d.id
		WHERE r.id <> ? ORDER BY r.id
	`, runID, runID).Scan(&descendants).Error
	return descendants, err
}

func (r *CanvasRun) requestRunTermination(tx *gorm.DB, stoppedBy *uuid.UUID, requestedResult string) (*RunCancellationResult, error) {
	return r.requestRunTerminationWithOptions(tx, stoppedBy, runTerminationOptions{result: requestedResult})
}

func (r *CanvasRun) requestRunTerminationWithOptions(tx *gorm.DB, stoppedBy *uuid.UUID, options runTerminationOptions) (*RunCancellationResult, error) {
	locked, err := lockCanvasRun(tx, r.ID, options.lockOptions)
	if err != nil {
		return nil, err
	}
	*r = *locked

	if r.State == CanvasRunStateFinished {
		return &RunCancellationResult{Run: r}, nil
	}
	// Explicit cancellation has precedence once the run starts stopping.
	requestedResult := options.result
	cancellationHasPrecedence := r.State == CanvasRunStateCancelling && r.Result != CanvasRunResultPassed
	if cancellationHasPrecedence && requestedResult == CanvasRunResultPassed {
		requestedResult = ""
	}

	drain, err := r.drainForCancellation(tx, stoppedBy, options.limit)
	if err != nil {
		return nil, err
	}

	result := &RunCancellationResult{Run: r, Drain: drain}
	if r.State != CanvasRunStateCancelling {
		if err := r.MarkAsCancelling(tx, stoppedBy); err != nil {
			return nil, err
		}
		result.NewlyCancelling = true
	}

	if err := r.setRequestedResult(tx, requestedResult); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *CanvasRun) setRequestedResult(tx *gorm.DB, requestedResult string) error {
	if r.Result == requestedResult {
		return nil
	}

	now := time.Now()
	r.Result = requestedResult
	r.UpdatedAt = &now
	return tx.Model(r).
		Updates(map[string]any{
			"result":     requestedResult,
			"updated_at": &now,
		}).
		Error
}

func (r *CanvasRun) DrainForCancellation(tx *gorm.DB, cancelledBy *uuid.UUID) (*RunCancellationDrainResult, error) {
	return r.drainForCancellation(tx, cancelledBy, 0)
}

func (r *CanvasRun) drainForCancellation(tx *gorm.DB, cancelledBy *uuid.UUID, limit int) (*RunCancellationDrainResult, error) {
	var executions []CanvasNodeExecution
	query := tx.Where("run_id = ? AND state IN ?", r.ID, []string{CanvasNodeExecutionStatePending, CanvasNodeExecutionStateStarted}).Order("id")
	if limit > 0 {
		query = query.Limit(limit)
	}
	err := query.Find(&executions).Error
	if err != nil {
		return nil, err
	}

	requestedExecutionIDs, err := cancelNodeExecutions(tx, executions, cancelledBy)
	if err != nil {
		return nil, err
	}

	deletedQueueItems, err := r.deleteQueueItems(tx, limit)
	if err != nil {
		return nil, err
	}

	supersededEvents, err := r.supersedePendingEvents(tx, limit)
	if err != nil {
		return nil, err
	}

	return &RunCancellationDrainResult{
		RequestedExecutionIDs: requestedExecutionIDs,
		DeletedQueueItems:     deletedQueueItems,
		SupersededEvents:      supersededEvents,
	}, nil
}

func (r *CanvasRun) SupersedePendingEvents(tx *gorm.DB) ([]CanvasEvent, error) {
	return r.supersedePendingEvents(tx, 0)
}

func (r *CanvasRun) supersedePendingEvents(tx *gorm.DB, limit int) ([]CanvasEvent, error) {
	var events []CanvasEvent
	query := tx.
		Where("run_id = ?", r.ID).
		Where("state = ?", CanvasEventStatePending).
		Order("id")
	if limit > 0 {
		query = query.Limit(limit)
	}
	err := query.Find(&events).Error

	if err != nil {
		return nil, err
	}

	if len(events) == 0 {
		return events, nil
	}

	err = tx.
		Model(&CanvasEvent{}).
		Where("id IN ?", canvasEventIDs(events)).
		Update("state", CanvasEventStateRouted).
		Error
	if err != nil {
		return nil, err
	}

	return events, nil
}

type CanvasRunKey struct {
	WorkflowID uuid.UUID
	RunID      uuid.UUID
}

func FindCanvasRunsByKeys(tx *gorm.DB, keys []CanvasRunKey) ([]CanvasRun, error) {
	if len(keys) == 0 {
		return []CanvasRun{}, nil
	}

	seen := make(map[CanvasRunKey]struct{}, len(keys))
	unique := make([]CanvasRunKey, 0, len(keys))
	for _, key := range keys {
		if key.WorkflowID == uuid.Nil || key.RunID == uuid.Nil {
			continue
		}

		if _, ok := seen[key]; ok {
			continue
		}

		seen[key] = struct{}{}
		unique = append(unique, key)
	}

	if len(unique) == 0 {
		return []CanvasRun{}, nil
	}

	query := tx.Model(&CanvasRun{}).Where("1 = 0")
	for _, key := range unique {
		query = query.Or("workflow_id = ? AND id = ?", key.WorkflowID, key.RunID)
	}

	var runs []CanvasRun
	if err := query.Find(&runs).Error; err != nil {
		return nil, err
	}

	return runs, nil
}

func CollectParentRunKeys(runs []CanvasRun) []CanvasRunKey {
	keys := make([]CanvasRunKey, 0)
	for _, run := range runs {
		if run.ParentRunID == nil || run.ParentWorkflowID == nil {
			continue
		}

		keys = append(keys, CanvasRunKey{
			WorkflowID: *run.ParentWorkflowID,
			RunID:      *run.ParentRunID,
		})
	}

	return keys
}

func (r *CanvasRun) ListExecutionsInStates(tx *gorm.DB, states []string) ([]CanvasNodeExecution, error) {
	var executions []CanvasNodeExecution
	err := tx.
		Where("workflow_id = ?", r.WorkflowID).
		Where("run_id = ?", r.ID).
		Where("state IN ?", states).
		Find(&executions).
		Error
	if err != nil {
		return nil, err
	}

	return executions, nil
}

func (r *CanvasRun) DeleteQueueItems(tx *gorm.DB) ([]CanvasNodeQueueItem, error) {
	return r.deleteQueueItems(tx, 0)
}

func (r *CanvasRun) deleteQueueItems(tx *gorm.DB, limit int) ([]CanvasNodeQueueItem, error) {
	var deletedQueueItems []CanvasNodeQueueItem
	ids := tx.Model(&CanvasNodeQueueItem{}).Select("id").Where("workflow_id = ? AND run_id = ?", r.WorkflowID, r.ID).Order("id")
	if limit > 0 {
		ids = ids.Limit(limit)
	}
	err := tx.
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}, {Name: "node_id"}, {Name: "run_id"}, {Name: "workflow_id"}}}).
		Where("id IN (?)", ids).
		Delete(&deletedQueueItems).
		Error
	if err != nil {
		return nil, err
	}

	return deletedQueueItems, nil
}

func canvasEventIDs(events []CanvasEvent) []uuid.UUID {
	ids := make([]uuid.UUID, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	return ids
}

func (r *CanvasRun) MarkAsCancelling(tx *gorm.DB, cancelledBy *uuid.UUID) error {
	now := time.Now()
	r.State = CanvasRunStateCancelling
	r.CancelledAt = &now
	r.CancelledBy = cancelledBy
	r.UpdatedAt = &now

	return tx.Model(r).
		Updates(map[string]any{
			"state":        CanvasRunStateCancelling,
			"cancelled_at": &now,
			"cancelled_by": cancelledBy,
			"updated_at":   &now,
		}).
		Error
}

const MaxRunErrorsCount = 50

var ErrRunErrorsTooLarge = errors.New("run errors exceed maximum size")
var ErrRunErrorsTooMany = errors.New("run errors exceed maximum count")
var ErrRunErrorMessageRequired = errors.New("run error message is required")

type RunError struct {
	Message string `json:"message"`
}

func (r *CanvasRun) ErrorMessages() []string {
	if len(r.Errors) == 0 {
		return nil
	}

	messages := make([]string, 0, len(r.Errors))
	for _, runError := range r.Errors {
		messages = append(messages, runError.Message)
	}

	return messages
}

/*
 * Appends a new error into the run errors slice.
 * Locks the run with FOR NO KEY UPDATE so concurrent appends do not
 * overwrite each other, while child FK inserts on the run can proceed.
 */
func (r *CanvasRun) AddError(tx *gorm.DB, message string, maxSize int) error {
	if message == "" {
		return ErrRunErrorMessageRequired
	}

	return tx.Transaction(func(tx *gorm.DB) error {
		if err := tx.
			Clauses(clause.Locking{Strength: lockingForUpdateNoKey}).
			Where("id = ?", r.ID).
			First(r).
			Error; err != nil {
			return err
		}

		if len(r.Errors) >= MaxRunErrorsCount {
			return fmt.Errorf("%w: %d (max %d)", ErrRunErrorsTooMany, len(r.Errors), MaxRunErrorsCount)
		}

		next := append(slices.Clone(r.Errors), RunError{Message: message})
		encoded, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("marshal run errors: %w", err)
		}

		if len(encoded) > maxSize {
			return fmt.Errorf("%w: %d bytes (max %d)", ErrRunErrorsTooLarge, len(encoded), maxSize)
		}

		r.Errors = next
		return tx.Model(r).Update("errors", r.Errors).Error
	})
}
