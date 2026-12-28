package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FactoryWorkOrderStateDraft  = "draft"
	FactoryWorkOrderStateOpen   = "open"
	FactoryWorkOrderStateClosed = "closed"

	FactoryWorkOrderResultCompleted      = "completed"
	FactoryWorkOrderResultRejected       = "rejected"
	FactoryWorkOrderResultFailed         = "failed"
	FactoryWorkOrderResultArchived       = "archived"
	FactoryWorkOrderResultPRClosed       = "pr_closed"
	FactoryWorkOrderResultManualRejected = "manual_rejected"

	DefaultMCPClientName = "MCP client"
)

var (
	ErrFactoryWorkOrderNotFound     = errors.New("factory work order not found")
	ErrFactoryWorkOrderInvalidState = errors.New("invalid work order state transition")
)

var (
	factoryWorkOrderStates = []string{
		FactoryWorkOrderStateDraft,
		FactoryWorkOrderStateOpen,
		FactoryWorkOrderStateClosed,
	}

	// Draft tasks can be rejected or archived. Open tasks can also complete,
	// fail, or close with their pull request.
	factoryWorkOrderCloseResultsByFromState = map[string][]string{
		FactoryWorkOrderStateDraft: {FactoryWorkOrderResultRejected, FactoryWorkOrderResultManualRejected, FactoryWorkOrderResultArchived},
		FactoryWorkOrderStateOpen: {
			FactoryWorkOrderResultCompleted,
			FactoryWorkOrderResultRejected,
			FactoryWorkOrderResultManualRejected,
			FactoryWorkOrderResultFailed,
			FactoryWorkOrderResultArchived,
			FactoryWorkOrderResultPRClosed,
		},
	}

	// Allowed transitions. `open → draft` is "back to draft"; `closed →
	// open` is reopen; `closed → draft` is send to backlog; `draft → closed`
	// is reject or archive before dispatch. See TransitionOnDispatch
	// for the draft → open promotion.
	factoryWorkOrderAllowedTransitions = map[string][]string{
		FactoryWorkOrderStateDraft:  {FactoryWorkOrderStateOpen, FactoryWorkOrderStateClosed},
		FactoryWorkOrderStateOpen:   {FactoryWorkOrderStateClosed, FactoryWorkOrderStateDraft},
		FactoryWorkOrderStateClosed: {FactoryWorkOrderStateOpen, FactoryWorkOrderStateDraft},
	}
)

type FactoryWorkOrder struct {
	ID              uuid.UUID
	OrganizationID  uuid.UUID
	FactoryID       uuid.UUID
	Number          int64
	Title           string
	Description     string
	RefinementModel *string
	PendingHandOff  *datatypes.JSONType[PendingHandOff] `gorm:"column:pending_handoff"`
	State           string
	Result          string
	CreatedByID     *uuid.UUID
	SourceRunID     *uuid.UUID
	OriginURL       *string
	OriginLabel     *string
	Repository      *string
	DefaultBranch   *string
	VCSProvider     *string // Git host saved with the repository. Empty means a legacy GitHub row.
	AutoStartLineID *uuid.UUID
	MCPClientID     *string
	MCPClientName   *string
	// StatusNote is the jsonb array of current-wait announcements (see
	// FactoryWorkOrderStatusNote). Cleared on every state transition.
	StatusNote datatypes.JSON
	CreatedAt  time.Time
	UpdatedAt  time.Time

	CreatedBy      *User                      `gorm:"foreignKey:CreatedByID"`
	LabelsRevision int64                      `gorm:"->"`
	Labels         []FactoryTaskLabel         `gorm:"-"`
	Assignees      []FactoryWorkOrderAssignee `gorm:"foreignKey:WorkOrderID"`
}

func (FactoryWorkOrder) TableName() string {
	return "factory_work_orders"
}

// WorkOrderMCPClient is the MCP OAuth client that handed this task off.
type WorkOrderMCPClient struct {
	ID   string
	Name string
}

// URLPath is the canonical UI permalink of the work order, relative to the
// server base URL. `factoryRouteSegment` is the workspace URL segment
// (`key-urlId`). Callers that only hold the order must load the factory
// that owns it and pass Factory.RouteSegment().
func (o *FactoryWorkOrder) URLPath(factoryRouteSegment string) string {
	return fmt.Sprintf("/%s/workspaces/%s/work-order/%d", o.OrganizationID, factoryRouteSegment, o.Number)
}

func (o *FactoryWorkOrder) IsOpen() bool {
	return o.State == FactoryWorkOrderStateOpen
}

func (o *FactoryWorkOrder) IsClosed() bool {
	return o.State == FactoryWorkOrderStateClosed
}

// IsDispatchable reports whether the work order can be dispatched;
// the first dispatch from `draft` also promotes it to `open`.
func (o *FactoryWorkOrder) IsDispatchable() bool {
	return o.State == FactoryWorkOrderStateDraft || o.State == FactoryWorkOrderStateOpen
}

func (o *FactoryWorkOrder) Origin() *WorkOrderOrigin {
	if o == nil || o.OriginURL == nil {
		return nil
	}

	url := strings.TrimSpace(*o.OriginURL)
	if url == "" {
		return nil
	}

	label := ""
	if o.OriginLabel != nil {
		label = strings.TrimSpace(*o.OriginLabel)
	}
	if title := datadogWorkOrderOriginLabel(url, label, o.Title); title != "" {
		label = title
	}
	if label == "" {
		label = OriginLabelFromURL(url)
	}

	return &WorkOrderOrigin{URL: url, Label: label}
}

func (o *FactoryWorkOrder) MCPClient() *WorkOrderMCPClient {
	if o == nil {
		return nil
	}

	id := ""
	if o.MCPClientID != nil {
		id = strings.TrimSpace(*o.MCPClientID)
	}
	name := ""
	if o.MCPClientName != nil {
		name = strings.TrimSpace(*o.MCPClientName)
	}
	if id == "" && name == "" {
		return nil
	}
	if name == "" {
		name = DefaultMCPClientName
	}
	return &WorkOrderMCPClient{ID: id, Name: name}
}

func (o *FactoryWorkOrder) SetRefinementModel(tx *gorm.DB, model string) error {
	model = strings.TrimSpace(model)
	if model == "" && o.RefinementModel == nil {
		return nil
	}
	var selected *string
	if model != "" {
		provider, err := o.SubscriptionProvider(tx)
		if err != nil {
			return err
		}
		if provider == SubscriptionProviderCursor {
			owner, err := o.RequireSubscriptionOwnerFor(tx, provider, true)
			if err != nil {
				return err
			}
			if _, err := ResolveFactorySubscriptionModel(tx, provider, o.OrganizationID, o.FactoryID, owner, model); err != nil {
				return err
			}
		}
		selected = &model
	}
	if err := tx.Model(o).Omit(clause.Associations).Update("refinement_model", selected).Error; err != nil {
		return err
	}
	o.RefinementModel = selected
	return nil
}

func (o *FactoryWorkOrder) SetMCPClient(tx *gorm.DB, id, name string) error {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultMCPClientName
	}

	o.MCPClientID = &id
	o.MCPClientName = &name
	return tx.Model(o).Updates(map[string]any{
		"mcp_client_id":   id,
		"mcp_client_name": name,
		"updated_at":      time.Now(),
	}).Error
}

type FactoryWorkOrderAssignee struct {
	WorkOrderID uuid.UUID `gorm:"primaryKey"`
	UserID      uuid.UUID `gorm:"primaryKey"`
	CreatedAt   time.Time

	User *User `gorm:"foreignKey:UserID"`
}

func (FactoryWorkOrderAssignee) TableName() string {
	return "factory_work_order_assignees"
}

// FactoryWorkOrderStatusUpdate captures a requested transition through the
// shared status FSM. Actor / Automation / Run + App are optional attribution
// fields that populate the emitted `order.status.updated` event.
type FactoryWorkOrderStatusUpdate struct {
	ToState         string
	Result          string
	Actor           *uuid.UUID
	Automation      *factory.AutomationRef
	Run             *factory.RunRef
	App             *factory.AppRef
	SkipSame        bool // when true, no-op transitions to the current state succeed silently
	OnRunsCancelled func([]*RunCancellationResult)
}

// NOTE: this is only OK to be used in the workers.
// For APIs, always use the factory.FindWorkOrder method.
func FindUnscopedWorkOrder(db *gorm.DB, id uuid.UUID) (*FactoryWorkOrder, error) {
	var order FactoryWorkOrder
	err := db.Where("id = ?", id).First(&order).Error
	if err != nil {
		return nil, err
	}
	if err := loadTaskLabels(db, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

// ListWorkOrdersBySourceRunIDs returns the work order each run created, keyed
// by run id. A run creates at most one work order.
func ListWorkOrdersBySourceRunIDs(tx *gorm.DB, factoryID uuid.UUID, runIDs []uuid.UUID) (map[uuid.UUID]FactoryWorkOrder, error) {
	ordersByRunID := make(map[uuid.UUID]FactoryWorkOrder, len(runIDs))
	if len(runIDs) == 0 {
		return ordersByRunID, nil
	}

	var orders []FactoryWorkOrder
	err := tx.
		Where("factory_id = ?", factoryID).
		Where("source_run_id IN ?", runIDs).
		Find(&orders).
		Error
	if err != nil {
		return nil, err
	}

	for _, order := range orders {
		if order.SourceRunID != nil {
			ordersByRunID[*order.SourceRunID] = order
		}
	}

	return ordersByRunID, nil
}

func ResolveFactoryWorkOrderCreatorAutomations(
	tx *gorm.DB,
	orders []FactoryWorkOrder,
) (map[uuid.UUID]*factory.AutomationRef, error) {
	orderIDsByRunID := map[uuid.UUID][]uuid.UUID{}
	runIDs := make([]uuid.UUID, 0, len(orders))
	for i := range orders {
		if orders[i].SourceRunID == nil {
			continue
		}

		runID := *orders[i].SourceRunID
		if _, exists := orderIDsByRunID[runID]; !exists {
			runIDs = append(runIDs, runID)
		}
		orderIDsByRunID[runID] = append(orderIDsByRunID[runID], orders[i].ID)
	}

	if len(runIDs) == 0 {
		return map[uuid.UUID]*factory.AutomationRef{}, nil
	}

	var runs []CanvasRun
	if err := tx.Where("id IN ?", runIDs).Find(&runs).Error; err != nil {
		return nil, err
	}

	canvasIDs, nodeKeys := collectCreatorAutomationKeys(runs)
	canvasesByID, err := loadCreatorAutomationCanvases(tx, canvasIDs)
	if err != nil {
		return nil, err
	}
	nodesByKey, err := loadCreatorAutomationNodes(tx, canvasIDs, nodeKeys)
	if err != nil {
		return nil, err
	}

	result := make(map[uuid.UUID]*factory.AutomationRef, len(orders))
	for i := range runs {
		run := &runs[i]
		ref := &factory.AutomationRef{
			AppID:  run.WorkflowID,
			NodeID: run.NodeID,
		}
		ref.AppName = canvasesByID[run.WorkflowID].Name
		ref.TemplateID = canvasesByID[run.WorkflowID].TemplateID
		ref.NodeName = nodesByKey[creatorAutomationNodeKey{CanvasID: run.WorkflowID, NodeID: run.NodeID}]

		for _, orderID := range orderIDsByRunID[run.ID] {
			result[orderID] = ref
		}
	}

	return result, nil
}

func (o *FactoryWorkOrder) UpdateContent(tx *gorm.DB, title *string, description *string) error {
	if title == nil && description == nil {
		return nil
	}

	updates := map[string]any{}
	if title != nil {
		o.Title = *title
		updates["title"] = *title
	}
	if description != nil {
		o.Description = *description
		updates["description"] = *description
	}

	now := time.Now()
	o.UpdatedAt = now
	updates["updated_at"] = now
	return tx.Model(o).Omit(clause.Associations).Updates(updates).Error
}

func (o *FactoryWorkOrder) UpdateAssignees(tx *gorm.DB, assigneeIDs []uuid.UUID, updatedBy uuid.UUID) error {
	return tx.Transaction(func(tx *gorm.DB) error { return o.updateAssignees(tx, assigneeIDs, updatedBy) })
}

// AssignStarter applies the draft Start exception without changing manual
// owner edits or handoffs.
func (o *FactoryWorkOrder) AssignStarter(tx *gorm.DB, userID uuid.UUID) error {
	return o.updateAssigneesWithStart(tx, []uuid.UUID{userID}, userID, true)
}

// UpdateStatus is the single writer for the work order lifecycle: it
// validates the transition, updates the row, and records an
// `order.status.updated` event enriched with the caller's attribution
// (actor / automation / run + app). On the initial `draft → open` we also
// snapshot the originating run/app from `o.SourceRunID`, so the timeline
// can always trace an order back to the run that created it. When a
// person opens an unassigned draft, they become the owner.
//
// The bool return reports whether a transition was actually recorded:
// `true` on a real state change, `false` when SkipSame swallowed a no-op
// (target state equals current state). Callers that fan out an
// `order.status.updated` event downstream must check this so a re-run
// doesn't emit a phantom transition — see FactoryContext.
func (o *FactoryWorkOrder) UpdateStatus(db *gorm.DB, update FactoryWorkOrderStatusUpdate) (bool, error) {
	toState := update.ToState
	if !slices.Contains(factoryWorkOrderStates, toState) {
		return false, fmt.Errorf("%w: unknown state %q", ErrFactoryWorkOrderInvalidState, toState)
	}

	if o.State == toState {
		if update.SkipSame {
			return false, nil
		}

		return false, fmt.Errorf("%w: work order is already %s", ErrFactoryWorkOrderInvalidState, toState)
	}

	fromState := o.State
	if !slices.Contains(factoryWorkOrderAllowedTransitions[fromState], toState) {
		return false, fmt.Errorf("%w: cannot move from %s to %s", ErrFactoryWorkOrderInvalidState, fromState, toState)
	}

	nextResult := ""
	if toState == FactoryWorkOrderStateClosed {
		allowed := factoryWorkOrderCloseResultsByFromState[fromState]
		if !slices.Contains(allowed, update.Result) {
			return false, fmt.Errorf(
				"%w: closing from %s requires result in %v (got %q)",
				ErrFactoryWorkOrderInvalidState, fromState, allowed, update.Result,
			)
		}
		nextResult = update.Result
	}

	fromResult := o.Result
	now := time.Now()

	err := db.Transaction(func(tx *gorm.DB) error {
		if fromState == FactoryWorkOrderStateDraft && toState == FactoryWorkOrderStateOpen {
			if err := o.RequireExecutionOwner(tx, true); err != nil {
				return err
			}
		}
		// Reverting `open → draft` while a line dispatch is still active would
		// desync the FSM from the executor. Mirror the dispatch guard here.
		if fromState == FactoryWorkOrderStateOpen && toState == FactoryWorkOrderStateDraft {
			if err := o.ensureNoActiveLineDispatch(tx); err != nil {
				return err
			}
		}

		o.State = toState
		o.Result = nextResult
		o.UpdatedAt = now
		// A transition invalidates the current-wait announcement: the
		// note must always describe the state the order is in now.
		o.StatusNote = nil

		err := tx.
			Model(o).
			Updates(map[string]any{
				"state":       o.State,
				"result":      o.Result,
				"status_note": nil,
				"updated_at":  o.UpdatedAt,
			}).
			Error
		if err != nil {
			return err
		}

		if fromState == FactoryWorkOrderStateDraft {
			if err := o.endAnalysisSessionForTransition(tx, update.Actor, update.Run, toState); err != nil {
				return err
			}
			if toState == FactoryWorkOrderStateOpen {
				if err := o.cancelUnfinishedPlanningRuns(tx, update.Actor); err != nil {
					return err
				}
			}
		}

		// A closing order abandons any traversal still waiting in a step's
		// queue; a queued dispatch has no run to finish it later.
		if toState == FactoryWorkOrderStateClosed {
			if err := o.dropQueuedLineWork(tx); err != nil {
				return err
			}
			if err := ExpireOpenTaskChatQuestionsForTask(tx, o.ID); err != nil {
				return err
			}
			if err := o.cancelRuns(tx, update); err != nil {
				return err
			}
		}

		if fromState == FactoryWorkOrderStateDraft && toState == FactoryWorkOrderStateOpen && update.Actor != nil {
			if err := o.assignStarterIfUnassigned(tx, *update.Actor); err != nil {
				return err
			}
		}

		run, app := update.Run, update.App
		var runAttributed *bool
		if fromState == FactoryWorkOrderStateDraft && toState == FactoryWorkOrderStateOpen && o.SourceRunID != nil {
			// Snapshot the originating canvas run so downstream consumers can
			// trace back to the trigger without needing to load the order.
			sourceRun, sourceApp, err := o.loadSourceRunRefs(tx)
			if err != nil {
				return err
			}
			// Explicit caller-provided refs win, otherwise use the snapshot.
			if run == nil {
				run = sourceRun
			}
			if app == nil {
				app = sourceApp
			}
			explicit := update.Run != nil
			runAttributed = &explicit
		}

		return o.RecordStatusUpdated(tx, statusUpdatedRecord{
			Actor:         update.Actor,
			Automation:    update.Automation,
			Run:           run,
			RunAttributed: runAttributed,
			App:           app,
			FromState:     fromState,
			ToState:       toState,
			FromResult:    fromResult,
			ToResult:      nextResult,
		})
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

func (o *FactoryWorkOrder) cancelUnfinishedPlanningRuns(tx *gorm.DB, actor *uuid.UUID) error {
	runs, err := o.unfinishedPlanningRuns(tx)
	if err != nil {
		return err
	}
	for i := range runs {
		run := &runs[i]
		if run.State != CanvasRunStateCancelling {
			// Keep the result of a legacy session that requested completion.
			if _, err := run.requestTermination(tx, actor, runTerminationOptions{lockOptions: "NOWAIT"}); err != nil {
				return err
			}
		}
		if run.State != CanvasRunStateFinished {
			if err := cancelRunnerTasksForRun(tx, run.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *FactoryWorkOrder) endAnalysisSessionForTransition(tx *gorm.DB, actor *uuid.UUID, caller *factory.RunRef, toState string) error {
	var session FactoryPlanningSession
	err := tx.
		Where("organization_id = ? AND factory_id = ? AND draft_work_order_id = ?", o.OrganizationID, o.FactoryID, o.ID).
		Where("kind = ?", PlanningSessionKindWorkOrderAnalysis).
		First(&session).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := session.End(tx); err != nil {
		return err
	}
	if session.CanvasRunID == nil {
		return nil
	}
	run, err := FindUnscopedCanvasRun(tx, *session.CanvasRunID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if toState == FactoryWorkOrderStateOpen {
		if _, err = run.RequestCompletion(tx, actor); err != nil {
			return err
		}
		return cancelRunnerTasksForRun(tx, run.ID)
	}
	// The run that closed the draft must finish its own step.
	if caller != nil && run.ID == caller.ID {
		return nil
	}

	if _, err = run.RequestCancellation(tx, actor); err != nil {
		return err
	}
	return cancelRunnerTasksForRun(tx, run.ID)
}

// cancelRunnerTasksForRun releases a runner that is still working on a
// planning run. The subscription lease stays on that task until it stops.
func cancelRunnerTasksForRun(tx *gorm.DB, runID uuid.UUID) error {
	var taskIDs []string
	err := tx.Table("workflow_node_execution_kvs AS kv").
		Joins("JOIN workflow_node_executions AS execution ON execution.id = kv.execution_id AND execution.workflow_id = kv.workflow_id AND execution.node_id = kv.node_id").
		Where("execution.run_id = ? AND kv.key = ?", runID, "task_id").
		Pluck("kv.value", &taskIDs).Error
	if err != nil {
		return err
	}
	now := time.Now()
	for _, raw := range taskIDs {
		taskID, parseErr := uuid.Parse(strings.TrimSpace(raw))
		if parseErr != nil {
			continue
		}
		task, findErr := FindRunnerTask(tx, taskID)
		if findErr != nil {
			continue
		}
		if cancelErr := task.RequestCancel(tx, now); cancelErr != nil && !errors.Is(cancelErr, ErrRunnerTaskNotCompletable) && !errors.Is(cancelErr, ErrRunnerTaskNotReservable) {
			return cancelErr
		}
	}
	return nil
}

// loadSourceRunRefs resolves the originating canvas run + app for an order
// created from a canvas run. Only called when o.SourceRunID is non-nil.
func (o *FactoryWorkOrder) loadSourceRunRefs(tx *gorm.DB) (*factory.RunRef, *factory.AppRef, error) {
	run, err := FindUnscopedCanvasRun(tx, *o.SourceRunID)
	if err != nil {
		return nil, nil, err
	}

	runRef := &factory.RunRef{ID: run.ID, State: run.State}
	if run.Result != "" {
		result := run.Result
		runRef.Result = &result
	}
	return runRef, &factory.AppRef{ID: run.WorkflowID}, nil
}

// shortcut: legacy rejected records may be archives; classify them before making them visible.
func (o *FactoryWorkOrder) IsArchived() bool {
	return o.State == FactoryWorkOrderStateClosed && (o.Result == FactoryWorkOrderResultArchived || o.Result == FactoryWorkOrderResultRejected)
}

// Close is kept for backwards compatibility with existing handlers. New code
// should call UpdateStatus directly.
func (o *FactoryWorkOrder) Close(db *gorm.DB, result string, closedBy *uuid.UUID) (*FactoryWorkOrder, error) {
	if o.IsClosed() {
		return o, nil
	}

	if _, err := o.UpdateStatus(db, FactoryWorkOrderStatusUpdate{
		ToState:  FactoryWorkOrderStateClosed,
		Result:   result,
		Actor:    closedBy,
		SkipSame: true,
	}); err != nil {
		return nil, err
	}

	return o, nil
}

func (o *FactoryWorkOrder) ClaimAutoStart(tx *gorm.DB, lineID uuid.UUID) (bool, error) {
	if o == nil || lineID == uuid.Nil {
		return false, nil
	}

	now := time.Now()
	result := tx.Model(&FactoryWorkOrder{}).
		Where("id = ? AND state = ? AND auto_start_line_id IS NULL", o.ID, FactoryWorkOrderStateDraft).
		Updates(map[string]any{
			"auto_start_line_id": lineID,
			"updated_at":         now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	o.AutoStartLineID = &lineID
	o.UpdatedAt = now
	return true, nil
}

func (o *FactoryWorkOrder) ClearAutoStart(tx *gorm.DB) (bool, error) {
	if o == nil || o.AutoStartLineID == nil {
		return false, nil
	}

	lineID := *o.AutoStartLineID
	now := time.Now()
	result := tx.Model(&FactoryWorkOrder{}).
		Where("id = ? AND auto_start_line_id = ?", o.ID, lineID).
		Updates(map[string]any{
			"auto_start_line_id": gorm.Expr("NULL"),
			"updated_at":         now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	o.AutoStartLineID = nil
	o.UpdatedAt = now
	return result.RowsAffected > 0, nil
}

func (o *FactoryWorkOrder) LockForUpdate(tx *gorm.DB) error {
	var locked FactoryWorkOrder
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", o.ID).
		First(&locked).
		Error
	if err != nil {
		return err
	}
	if o.Labels == nil {
		locked.LabelsRevision = 0
	} else if err := loadTaskLabels(tx, &locked); err != nil {
		return err
	}
	*o = locked
	return nil
}

// TransitionOnDispatch promotes a draft order to open; open is a no-op.
// Any other state rejects the dispatch.
func (o *FactoryWorkOrder) TransitionOnDispatch(tx *gorm.DB, actor *uuid.UUID) error {
	if o.State == FactoryWorkOrderStateOpen {
		return nil
	}

	if o.State != FactoryWorkOrderStateDraft {
		return fmt.Errorf("%w: work order must be draft or open to dispatch", ErrFactoryWorkOrderInvalidState)
	}

	_, err := o.UpdateStatus(tx, FactoryWorkOrderStatusUpdate{
		ToState: FactoryWorkOrderStateOpen,
		Actor:   actor,
	})
	return err
}

// AddAssignee adds one person to the owners and keeps the others. It reports
// whether the list changed; it is a no-op when the person is already
// assigned. Used when someone takes part in refining a draft: a reply in the
// chat makes them an owner.
func (o *FactoryWorkOrder) AddAssignee(tx *gorm.DB, userID uuid.UUID, actor uuid.UUID) (bool, error) {
	subscription, err := o.UsesMemberSubscription(tx)
	if err != nil || subscription {
		return false, err
	}
	assignees, err := o.ListAssignees(tx)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(assignees, func(assignee FactoryWorkOrderAssignee) bool { return assignee.UserID == userID }) {
		return false, nil
	}
	o.Assignees = assignees
	ids := append(o.AssigneeIDs(), userID)
	if err := o.UpdateAssignees(tx, ids, actor); err != nil {
		return false, err
	}
	return true, nil
}

func (o *FactoryWorkOrder) assignStarterIfUnassigned(tx *gorm.DB, actor uuid.UUID) error {
	subscription, err := o.UsesMemberSubscription(tx)
	if err != nil || subscription {
		return err
	}
	if err := tx.Preload("User").Where("work_order_id = ?", o.ID).Find(&o.Assignees).Error; err != nil {
		return err
	}
	if len(o.Assignees) > 0 {
		return nil
	}
	if err := o.UpdateAssignees(tx, []uuid.UUID{actor}, actor); err != nil {
		return err
	}
	return tx.Preload("User").Where("work_order_id = ?", o.ID).Find(&o.Assignees).Error
}

func (o *FactoryWorkOrder) ReplaceAssignees(tx *gorm.DB, assigneeIDs []uuid.UUID) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := o.validateSubscriptionAssignment(tx, assigneeIDs); err != nil {
			return err
		}
		return o.replaceAssignees(tx, assigneeIDs)
	})
}

func (o *FactoryWorkOrder) replaceAssignees(tx *gorm.DB, assigneeIDs []uuid.UUID) error {
	// Credential admission locks the work order before reading its assignees.
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Take(&FactoryWorkOrder{}, "id = ?", o.ID).Error; err != nil {
		return err
	}
	if err := tx.Where("work_order_id = ?", o.ID).Delete(&FactoryWorkOrderAssignee{}).Error; err != nil {
		return err
	}

	if len(assigneeIDs) == 0 {
		return nil
	}

	now := time.Now()
	assignees := make([]FactoryWorkOrderAssignee, 0, len(assigneeIDs))
	for i, assigneeID := range assigneeIDs {
		assignees = append(assignees, FactoryWorkOrderAssignee{
			WorkOrderID: o.ID,
			UserID:      assigneeID,
			CreatedAt:   now.Add(time.Duration(i) * time.Millisecond),
		})
	}

	return tx.Create(&assignees).Error
}

func (o *FactoryWorkOrder) ListAssignees(tx *gorm.DB) ([]FactoryWorkOrderAssignee, error) {
	assignees := []FactoryWorkOrderAssignee{}
	err := tx.
		Preload("User").
		Where("work_order_id = ?", o.ID).
		Order("created_at ASC").
		Find(&assignees).
		Error
	if err != nil {
		return nil, err
	}

	return assignees, nil
}

func (o *FactoryWorkOrder) visibleEvents(tx *gorm.DB) *gorm.DB {
	query := tx.Model(&FactoryWorkOrderEvent{}).Where("work_order_id = ?", o.ID)
	// Exclude label events before the page limit and count when labels are unavailable.
	if o.Labels == nil {
		return query.Where("type <> ?", factory.EventTypeOrderLabelsUpdated)
	}
	return query
}

func (o *FactoryWorkOrder) ListEvents(tx *gorm.DB, limit int, before *time.Time) ([]FactoryWorkOrderEvent, error) {
	query := o.visibleEvents(tx)

	if limit > 0 {
		query = query.Limit(limit)
	}

	if before != nil {
		query = query.Where("created_at < ?", before)
	}

	var events []FactoryWorkOrderEvent
	err := query.
		Order("created_at DESC").
		Order("id DESC").
		Find(&events).
		Error
	if err != nil {
		return nil, err
	}

	return events, nil
}

func (o *FactoryWorkOrder) CountEvents(tx *gorm.DB) (int64, error) {
	var count int64

	err := o.visibleEvents(tx).Count(&count).Error
	if err != nil {
		return 0, err
	}

	return count, nil
}

// BacklogEntryID identifies the latest transition into Backlog, not later edits.
func (o *FactoryWorkOrder) BacklogEntryID(tx *gorm.DB) (string, error) {
	var event FactoryWorkOrderEvent
	err := tx.Where("work_order_id = ? AND type = ? AND data->>'toState' = ?", o.ID, factory.EventTypeOrderStatusUpdated, FactoryWorkOrderStateDraft).
		Order("created_at DESC, id DESC").First(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return o.ID.String(), nil
	}
	if err != nil {
		return "", err
	}
	return event.ID.String(), nil
}

func (o *FactoryWorkOrder) Ref() *factory.WorkOrderRef {
	return &factory.WorkOrderRef{
		ID:    o.ID,
		Title: o.Title,
	}
}

// statusUpdatedRecord bundles the attribution + transition fields for
// `order.status.updated`. Keeps RecordStatusUpdated's signature small so
// callers (UpdateStatus, CreateWorkOrder) read cleanly at the call site.
type statusUpdatedRecord struct {
	Actor         *uuid.UUID
	Automation    *factory.AutomationRef
	Run           *factory.RunRef
	RunAttributed *bool
	App           *factory.AppRef
	FromState     string
	ToState       string
	FromResult    string
	ToResult      string
}

func (o *FactoryWorkOrder) RecordStatusUpdated(tx *gorm.DB, r statusUpdatedRecord) error {
	data := factory.WorkOrderStatusUpdated{
		Order:         o.Ref(),
		Automation:    r.Automation,
		Run:           r.Run,
		RunAttributed: r.RunAttributed,
		App:           r.App,
		FromState:     r.FromState,
		ToState:       r.ToState,
		FromResult:    r.FromResult,
		ToResult:      r.ToResult,
	}
	if r.Actor != nil {
		data.User = &factory.UserRef{ID: *r.Actor}
	}

	return o.recordEvent(tx, factory.EventTypeOrderStatusUpdated, data)
}

func (o *FactoryWorkOrder) RecordArtifactAdded(
	tx *gorm.DB,
	artifact *factory.ArtifactRef,
	actor *uuid.UUID,
	automation *factory.AutomationRef,
	run *factory.RunRef,
) error {
	data := factory.WorkOrderArtifactAdded{
		Order:      o.Ref(),
		Artifact:   artifact,
		Automation: automation,
		Run:        run,
	}
	if actor != nil {
		data.User = &factory.UserRef{ID: *actor}
	}

	return o.recordEvent(tx, factory.EventTypeOrderArtifactAdded, data)
}

func (o *FactoryWorkOrder) RecordArtifactsCleared(tx *gorm.DB, count int, actor *uuid.UUID) error {
	data := factory.WorkOrderArtifactsCleared{
		Order: o.Ref(),
		Count: count,
	}
	if actor != nil {
		data.User = &factory.UserRef{ID: *actor}
	}

	return o.recordEvent(tx, factory.EventTypeOrderArtifactsCleared, data)
}

func (o *FactoryWorkOrder) RecordPullRequestAdded(
	tx *gorm.DB,
	pullRequest *factory.PullRequestRef,
	automation *factory.AutomationRef,
	run *factory.RunRef,
) error {
	return o.recordEvent(tx, factory.EventTypeOrderPullRequestAdded, factory.WorkOrderPullRequestAdded{
		Order:       o.Ref(),
		PullRequest: pullRequest,
		Automation:  automation,
		Run:         run,
	})
}

func (o *FactoryWorkOrder) RecordPullRequestUpdated(
	tx *gorm.DB,
	pullRequest *factory.PullRequestRef,
	automation *factory.AutomationRef,
	run *factory.RunRef,
) error {
	return o.recordEvent(tx, factory.EventTypeOrderPullRequestUpdated, factory.WorkOrderPullRequestUpdated{
		Order:       o.Ref(),
		PullRequest: pullRequest,
		Automation:  automation,
		Run:         run,
	})
}

func (o *FactoryWorkOrder) RecordAssigneesUpdated(
	tx *gorm.DB,
	updatedBy uuid.UUID,
	assigned []factory.UserRef,
	unassigned []factory.UserRef,
) error {
	if len(assigned) == 0 && len(unassigned) == 0 {
		return nil
	}

	data := factory.WorkOrderAssigneesUpdated{
		Order:      o.Ref(),
		User:       &factory.UserRef{ID: updatedBy},
		Assigned:   assigned,
		Unassigned: unassigned,
	}

	return o.recordEvent(tx, factory.EventTypeOrderAssigneesUpdated, data)
}

func (o *FactoryWorkOrder) AssigneeIDs() []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(o.Assignees))
	for _, assignee := range o.Assignees {
		ids = append(ids, assignee.UserID)
	}

	return ids
}

func (o *FactoryWorkOrder) updateAssignees(tx *gorm.DB, assigneeIDs []uuid.UUID, updatedBy uuid.UUID) error {
	return o.updateAssigneesWithStart(tx, assigneeIDs, updatedBy, false)
}

func (o *FactoryWorkOrder) updateAssigneesWithStart(tx *gorm.DB, assigneeIDs []uuid.UUID, updatedBy uuid.UUID, start bool) error {
	if err := o.validateSubscriptionAssignmentWithStart(tx, assigneeIDs, start); err != nil {
		return err
	}
	previous, err := o.ListAssignees(tx)
	if err != nil {
		return err
	}
	o.Assignees = previous
	previousAssignees := o.AssigneeIDs()

	if err := o.replaceAssignees(tx, assigneeIDs); err != nil {
		return err
	}

	// Omit associations: `o.Assignees` is stale after ReplaceAssignees, and
	// GORM would otherwise re-save it as part of this update, reverting the
	// change we just made.
	now := time.Now()
	o.UpdatedAt = now
	if err := tx.Model(o).Omit(clause.Associations).Update("updated_at", now).Error; err != nil {
		return err
	}

	// Keep the in-memory association in sync with what was just written.
	o.Assignees = make([]FactoryWorkOrderAssignee, 0, len(assigneeIDs))
	for _, assigneeID := range assigneeIDs {
		o.Assignees = append(o.Assignees, FactoryWorkOrderAssignee{WorkOrderID: o.ID, UserID: assigneeID})
	}

	assigned, unassigned := assigneeDiff(previousAssignees, assigneeIDs)
	return o.RecordAssigneesUpdated(tx, updatedBy, assigned, unassigned)
}

func (o *FactoryWorkOrder) recordEvent(tx *gorm.DB, eventType string, payload any) error {
	event, err := newWorkOrderEvent(o.ID, eventType, payload)
	if err != nil {
		return err
	}
	return tx.Create(event).Error
}

func newWorkOrderEvent(orderID uuid.UUID, eventType string, payload any) (*FactoryWorkOrderEvent, error) {
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &FactoryWorkOrderEvent{
		ID:          uuid.New(),
		WorkOrderID: orderID,
		Type:        eventType,
		Data:        datatypes.JSON(jsonData),
		CreatedAt:   time.Now(),
	}, nil
}

// IsValidWorkOrderCommentAuthorKind reports whether the given author kind is
// accepted by RecordCommentAdded / API handlers.
func IsValidWorkOrderCommentAuthorKind(kind string) bool {
	switch kind {
	case factory.CommentAuthorKindUser,
		factory.CommentAuthorKindAutomation:
		return true
	}
	return false
}

func assigneeDiff(previousIDs, nextIDs []uuid.UUID) (assigned, unassigned []factory.UserRef) {
	previous := make(map[uuid.UUID]struct{}, len(previousIDs))
	for _, id := range previousIDs {
		previous[id] = struct{}{}
	}

	next := make(map[uuid.UUID]struct{}, len(nextIDs))
	for _, id := range nextIDs {
		next[id] = struct{}{}
	}

	for id := range next {
		if _, ok := previous[id]; !ok {
			assigned = append(assigned, factory.UserRef{ID: id})
		}
	}

	for id := range previous {
		if _, ok := next[id]; !ok {
			unassigned = append(unassigned, factory.UserRef{ID: id})
		}
	}

	return assigned, unassigned
}

type creatorAutomationNodeKey struct {
	CanvasID uuid.UUID
	NodeID   string
}

func collectCreatorAutomationKeys(runs []CanvasRun) ([]uuid.UUID, []creatorAutomationNodeKey) {
	canvasSet := map[uuid.UUID]struct{}{}
	nodeSet := map[creatorAutomationNodeKey]struct{}{}
	for i := range runs {
		canvasSet[runs[i].WorkflowID] = struct{}{}
		if runs[i].NodeID != "" {
			nodeSet[creatorAutomationNodeKey{CanvasID: runs[i].WorkflowID, NodeID: runs[i].NodeID}] = struct{}{}
		}
	}

	canvasIDs := make([]uuid.UUID, 0, len(canvasSet))
	for id := range canvasSet {
		canvasIDs = append(canvasIDs, id)
	}
	nodeKeys := make([]creatorAutomationNodeKey, 0, len(nodeSet))
	for key := range nodeSet {
		nodeKeys = append(nodeKeys, key)
	}
	return canvasIDs, nodeKeys
}

type creatorAutomationCanvas struct {
	Name       string
	TemplateID string
}

func loadCreatorAutomationCanvases(tx *gorm.DB, canvasIDs []uuid.UUID) (map[uuid.UUID]creatorAutomationCanvas, error) {
	var canvases []Canvas
	if err := tx.Unscoped().Where("id IN ?", canvasIDs).Find(&canvases).Error; err != nil {
		return nil, err
	}
	versions, err := FindLiveCanvasVersions(tx, canvases)
	if err != nil {
		return nil, err
	}

	result := make(map[uuid.UUID]creatorAutomationCanvas, len(canvases))
	for i := range canvases {
		canvas := creatorAutomationCanvas{Name: canvases[i].Name}
		if version := versions[canvases[i].ID]; version != nil {
			canvas.TemplateID = FactoryAppTemplateID(version.Nodes)
		}
		result[canvases[i].ID] = canvas
	}
	return result, nil
}

func loadCreatorAutomationNodes(
	tx *gorm.DB,
	canvasIDs []uuid.UUID,
	keys []creatorAutomationNodeKey,
) (map[creatorAutomationNodeKey]string, error) {
	if len(keys) == 0 {
		return map[creatorAutomationNodeKey]string{}, nil
	}

	nodeIDs := make([]string, 0, len(keys))
	for i := range keys {
		nodeIDs = append(nodeIDs, keys[i].NodeID)
	}

	var nodes []CanvasNode
	err := tx.
		Where("workflow_nodes.workflow_id IN ?", canvasIDs).
		Where("workflow_nodes.node_id IN ?", nodeIDs).
		Find(&nodes).
		Error
	if err != nil {
		return nil, err
	}

	result := make(map[creatorAutomationNodeKey]string, len(nodes))
	for i := range nodes {
		key := creatorAutomationNodeKey{CanvasID: nodes[i].WorkflowID, NodeID: nodes[i].NodeID}
		result[key] = nodes[i].Name
	}
	return result, nil
}
