package models

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CanvasEventStatePending = "pending"
	CanvasEventStateRouted  = "routed"
)

type CanvasEvent struct {
	ID          uuid.UUID `gorm:"primaryKey;default:uuid_generate_v4()"`
	WorkflowID  uuid.UUID
	NodeID      string
	Channel     string
	CustomName  *string
	DedupKey    *string
	Data        JSONValue
	ExecutionID *uuid.UUID
	RunID       uuid.UUID
	SourceRunID *uuid.UUID
	State       string
	CreatedAt   *time.Time
}

// ExecutionOutputChannel is a compact projection for run lists. It does not load
// event payloads, which can be large for agent and integration outputs.
type ExecutionOutputChannel struct {
	ExecutionID uuid.UUID
	Channel     string
}

type ExecutionCompletionOutput struct {
	ExecutionID      uuid.UUID
	CreatedAt        *time.Time
	CompletionStatus string
	FailureMessage   string
}

func (e *CanvasEvent) TableName() string {
	return "workflow_events"
}

func (e *CanvasEvent) BeforeCreate(tx *gorm.DB) error {
	if e.RunID != uuid.Nil {
		return nil
	}

	if e.ExecutionID != nil {
		var execution CanvasNodeExecution
		err := tx.
			Select("run_id").
			Where("id = ?", *e.ExecutionID).
			First(&execution).
			Error
		if err != nil {
			return err
		}

		e.RunID = execution.RunID
		return nil
	}

	run, err := CreateCanvasRunInTransaction(tx, e.WorkflowID, e.NodeID, CanvasRunStateStarted, "")
	if err != nil {
		return err
	}

	e.RunID = run.ID
	return run.CaptureFactoryEventContext(tx, e.Data)
}

// CreateDeduplicatedRootEvent creates one root event for a stable external
// identity. The advisory lock and indexed lookup keep concurrent webhook and
// API starts idempotent without coupling deduplication to run state.
// When reused, event receives the existing event and its run reference.
func (n *CanvasNode) CreateDeduplicatedRootEvent(tx *gorm.DB, event *CanvasEvent, key string) (bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return true, tx.Create(event).Error
	}

	event.DedupKey = &key
	created := false
	err := tx.Transaction(func(inner *gorm.DB) error {
		lockKey := "canvas-event:" + n.WorkflowID.String() + ":" + n.NodeID + ":" + key
		if err := inner.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
			return err
		}

		var existing CanvasEvent
		err := inner.
			Where("workflow_id = ? AND node_id = ? AND dedup_key = ?", n.WorkflowID, n.NodeID, key).
			Order("created_at DESC, id DESC").First(&existing).Error
		if err == nil {
			*event = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := inner.Create(event).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

// RootEventScope selects the earlier root events of one subject, for example
// one pull request.
type RootEventScope struct {
	// KeyPrefix is the dedup key prefix that the caller writes. The new key
	// must start with it.
	KeyPrefix string
	// OtherKeyPrefixes match dedup keys that other start paths wrote for the
	// same subject.
	OtherKeyPrefixes []string
	// UnkeyedPayload matches legacy events that predate deduplication keys.
	UnkeyedPayload []EventPayloadMatch
}

type EventPayloadMatch struct {
	Path       []string
	Values     []string
	IgnoreCase bool
}

// CreateRootEventUnlessLatestInScope creates a root event with the dedup key
// unless the newest root event in the same scope makes it redundant.
// The skip function receives that newest event and decides. Unlike
// CreateDeduplicatedRootEvent, an older key can start again after a different
// key in the scope, for example when a pull request returns to an earlier
// target.
// When skipped, event receives the latest event that made it redundant.
func (n *CanvasNode) CreateRootEventUnlessLatestInScope(tx *gorm.DB, event *CanvasEvent, scope RootEventScope, key string, skip func(latest CanvasEvent) bool) (bool, error) {
	if scope.KeyPrefix == "" || !strings.HasPrefix(key, scope.KeyPrefix) {
		return false, fmt.Errorf("dedup key %q is not in scope %q", key, scope.KeyPrefix)
	}

	event.DedupKey = &key
	created := false
	err := tx.Transaction(func(inner *gorm.DB) error {
		lockKey := "canvas-event-scope:" + n.WorkflowID.String() + ":" + n.NodeID + ":" + scope.KeyPrefix
		if err := inner.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
			return err
		}

		latest, err := n.latestRootEventInScope(inner, scope)
		if err != nil {
			return err
		}
		if latest != nil && skip(*latest) {
			*event = *latest
			return nil
		}
		if err := inner.Create(event).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

func (n *CanvasNode) latestRootEventInScope(tx *gorm.DB, scope RootEventScope) (*CanvasEvent, error) {
	prefixes := append([]string{scope.KeyPrefix}, scope.OtherKeyPrefixes...)
	prefixMatch := tx.Session(&gorm.Session{NewDB: true}).Where("1 = 0")
	for _, prefix := range prefixes {
		if prefix == "" {
			continue
		}
		prefixMatch = prefixMatch.Or("left(dedup_key, ?) = ?", len([]rune(prefix)), prefix)
	}

	var candidates []CanvasEvent
	var keyed []CanvasEvent
	err := tx.
		Where("workflow_id = ? AND node_id = ? AND dedup_key IS NOT NULL", n.WorkflowID, n.NodeID).
		Where(prefixMatch).
		Order("created_at DESC, id DESC").
		Limit(1).
		Find(&keyed).Error
	if err != nil {
		return nil, err
	}
	candidates = append(candidates, keyed...)

	if len(scope.UnkeyedPayload) > 0 {
		// Legacy producers can identify their subject in the stored payload.
		var unkeyed []CanvasEvent
		query := tx.Where("workflow_id = ? AND node_id = ? AND dedup_key IS NULL", n.WorkflowID, n.NodeID)
		for _, match := range scope.UnkeyedPayload {
			expression := "data #>> ?"
			if match.IgnoreCase {
				expression = "lower(" + expression + ")"
			}
			query = query.Where(expression+" IN ?", "{"+strings.Join(match.Path, ",")+"}", match.Values)
		}
		err := query.Order("created_at DESC, id DESC").Limit(1).Find(&unkeyed).Error
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, unkeyed...)
	}

	var latest *CanvasEvent
	for i := range candidates {
		if latest == nil || newerCanvasEvent(candidates[i], *latest) {
			latest = &candidates[i]
		}
	}
	return latest, nil
}

func newerCanvasEvent(left, right CanvasEvent) bool {
	if left.CreatedAt == nil || right.CreatedAt == nil {
		return right.CreatedAt == nil && left.CreatedAt != nil
	}
	if !left.CreatedAt.Equal(*right.CreatedAt) {
		return left.CreatedAt.After(*right.CreatedAt)
	}
	return left.ID.String() > right.ID.String()
}

func FindCanvasEvents(tx *gorm.DB, ids []string) ([]CanvasEvent, error) {
	if len(ids) == 0 {
		return []CanvasEvent{}, nil
	}

	var events []CanvasEvent
	err := tx.
		Where("id IN ?", ids).
		Find(&events).
		Error

	if err != nil {
		return nil, err
	}

	return events, nil
}

func FindCanvasEventsForExecutions(tx *gorm.DB, executionIDs []string) ([]CanvasEvent, error) {
	if len(executionIDs) == 0 {
		return []CanvasEvent{}, nil
	}

	var events []CanvasEvent
	err := tx.
		Where("execution_id IN ?", executionIDs).
		Find(&events).
		Error

	if err != nil {
		return nil, err
	}

	return events, nil
}

func FindCanvasEventForCanvas(db *gorm.DB, canvasID uuid.UUID, id uuid.UUID) (*CanvasEvent, error) {
	var event CanvasEvent
	err := db.
		Where("workflow_id = ?", canvasID).
		Where("id = ?", id).
		First(&event).
		Error

	if err != nil {
		return nil, err
	}

	return &event, nil
}

func FindCanvasEvent(id uuid.UUID) (*CanvasEvent, error) {
	return FindCanvasEventInTransaction(database.Conn(), id)
}

func FindCanvasEventInTransaction(tx *gorm.DB, id uuid.UUID) (*CanvasEvent, error) {
	var event CanvasEvent
	err := tx.
		Where("id = ?", id).
		First(&event).
		Error

	if err != nil {
		return nil, err
	}

	return &event, nil
}

func ListCanvasEventsByIDsInTransaction(tx *gorm.DB, ids []uuid.UUID) ([]CanvasEvent, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var events []CanvasEvent
	err := tx.Where("id IN ?", ids).Find(&events).Error
	if err != nil {
		return nil, err
	}

	return events, nil
}

// ListRootEventsForRuns returns the event that started each run, keyed by run
// id. A root event is the one with no execution behind it.
func ListRootEventsForRuns(tx *gorm.DB, canvasID uuid.UUID, runIDs []uuid.UUID) (map[uuid.UUID]CanvasEvent, error) {
	eventsByRunID := make(map[uuid.UUID]CanvasEvent, len(runIDs))
	if len(runIDs) == 0 {
		return eventsByRunID, nil
	}

	var events []CanvasEvent
	err := tx.
		Where("workflow_id = ?", canvasID).
		Where("run_id IN ?", runIDs).
		Where("execution_id IS NULL").
		Find(&events).
		Error
	if err != nil {
		return nil, err
	}

	for _, event := range events {
		eventsByRunID[event.RunID] = event
	}

	return eventsByRunID, nil
}

func ListCanvasEvents(db *gorm.DB, canvasID uuid.UUID, nodeID string, limit int, before *time.Time) ([]CanvasEvent, error) {
	var events []CanvasEvent
	query := db.
		Where("workflow_id = ?", canvasID).
		Where("node_id = ?", nodeID)

	if limit > 0 {
		query = query.Limit(limit)
	}

	if before != nil {
		query = query.Where("created_at < ?", before)
	}

	err := query.Order("created_at DESC").Find(&events).Error
	if err != nil {
		return nil, err
	}

	return events, nil
}

func CanvasHasGitHubPullRequestEvent(
	tx *gorm.DB,
	canvasID uuid.UUID,
	nodeID, repository string,
	number int64,
) (bool, error) {
	var count int64
	err := tx.Model(&CanvasEvent{}).
		Where("workflow_id = ? AND node_id = ?", canvasID, nodeID).
		Where("data #>> '{data,repository,full_name}' = ?", repository).
		Where("data #>> '{data,pull_request,number}' = ?", strconv.FormatInt(number, 10)).
		Count(&count).
		Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func CountCanvasEvents(db *gorm.DB, canvasID uuid.UUID, nodeID string) (int64, error) {
	var count int64

	err := db.
		Model(&CanvasEvent{}).
		Where("workflow_id = ?", canvasID).
		Where("node_id = ?", nodeID).
		Count(&count).
		Error

	if err != nil {
		return 0, err
	}

	return count, nil
}

func ListPendingCanvasEvents() ([]CanvasEvent, error) {
	var events []CanvasEvent
	query := database.Conn().
		Table("workflow_events").
		Select("workflow_events.*").
		Where("workflow_events.state = ?", CanvasEventStatePending)

	err := withActiveCanvas(query, "workflow_events.workflow_id").
		Find(&events).
		Error

	if err != nil {
		return nil, err
	}

	return events, nil
}

func LockCanvasEvent(tx *gorm.DB, id uuid.UUID) (*CanvasEvent, error) {
	var event CanvasEvent

	query := tx.
		Table("workflow_events").
		Select("workflow_events.*").
		Clauses(clause.Locking{
			Strength: lockingForUpdateNoKey,
			Table:    clause.Table{Name: "workflow_events"},
			Options:  "SKIP LOCKED",
		}).
		Where("workflow_events.id = ?", id).
		Where("workflow_events.state = ?", CanvasEventStatePending)

	err := withActiveCanvas(query, "workflow_events.workflow_id").
		First(&event).
		Error

	if err != nil {
		return nil, err
	}

	return &event, nil
}

func (e *CanvasEvent) Routed() error {
	return e.RoutedInTransaction(database.Conn())
}

func (e *CanvasEvent) RoutedInTransaction(tx *gorm.DB) error {
	e.State = CanvasEventStateRouted
	return tx.Save(e).Error
}

// FindLastEventPerNode finds the most recent event for each node in a workflow.
// Only returns events for nodes that have not been deleted.
func FindLastEventPerNode(tx *gorm.DB, canvasID uuid.UUID) ([]CanvasEvent, error) {
	var events []CanvasEvent
	err := tx.
		Raw(`
			SELECT we.*
			FROM workflow_nodes wn
			INNER JOIN LATERAL (
				SELECT *
				FROM workflow_events
				WHERE workflow_id = wn.workflow_id
				  AND node_id = wn.node_id
				ORDER BY created_at DESC
				LIMIT 1
			) we ON true
			WHERE wn.workflow_id = ?
			  AND wn.deleted_at IS NULL
		`, canvasID).
		Scan(&events).
		Error

	if err != nil {
		return nil, err
	}

	return events, nil
}

func ListExecutionOutputChannels(tx *gorm.DB, canvasID uuid.UUID, executionIDs []uuid.UUID) ([]ExecutionOutputChannel, error) {
	channels := []ExecutionOutputChannel{}
	if len(executionIDs) == 0 {
		return channels, nil
	}
	err := tx.Model(&CanvasEvent{}).Distinct("execution_id", "channel").
		Where("workflow_id = ? AND execution_id IN ?", canvasID, executionIDs).
		Scan(&channels).Error
	return channels, err
}

// ListRunnerCompletionOutputs reads the recorded summary without loading the result payload.
func ListRunnerCompletionOutputs(tx *gorm.DB, canvasID uuid.UUID, executionIDs []uuid.UUID) ([]ExecutionCompletionOutput, error) {
	var outputs []ExecutionCompletionOutput
	if len(executionIDs) == 0 {
		return outputs, nil
	}
	err := tx.Model(&CanvasEvent{}).
		Select(`DISTINCT ON (execution_id) execution_id, created_at,
			COALESCE(data->'data'->>'status', '') AS completion_status,
			CASE WHEN channel = 'failed' AND jsonb_typeof(data->'data'->'error') = 'string'
			THEN data->'data'->>'error' ELSE '' END AS failure_message`).
		Where("workflow_id = ? AND execution_id IN ?", canvasID, executionIDs).
		Where("channel IN ('passed', 'failed') AND data->>'type' LIKE ?", "runner%.finished").
		Order("execution_id, created_at DESC NULLS LAST, id DESC").Scan(&outputs).Error
	return outputs, err
}
