package models

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	factorymodel "github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type factoryRunInitiatorKey struct{}

// WithFactoryRunInitiator records the user who starts runs in ctx. Use a
// context value: nested hook creates start new statements without gorm settings.
func WithFactoryRunInitiator(ctx context.Context, user User) context.Context {
	return context.WithValue(ctx, factoryRunInitiatorKey{}, user)
}

var ErrFactoryStageRunCursor = errors.New("invalid run cursor")

// FactoryRunContext records the displayed placement at admission, not today's canvas placement.
type FactoryRunContext struct {
	CursorChoices   map[string]CursorChoice `json:"cursorChoices,omitempty"`
	PlanningSession bool                    `json:"planningSession,omitempty"`
	FactoryID       string                  `json:"factoryId"`
	LineID          string                  `json:"lineId,omitempty"`
	StageKey        string                  `json:"stageKey"`
	StageName       string                  `json:"stageName"`
	AutomationName  string                  `json:"automationName"`
	TemplateID      string                  `json:"templateId,omitempty"`
	Trigger         string                  `json:"trigger"`
	InitiatorID     string                  `json:"initiatorId,omitempty"`
	InitiatorName   string                  `json:"initiatorName,omitempty"`
	// CursorOwnerID captures the confirmed workspace owner for taskless
	// triggers before concurrent changes or event input can affect the run.
	CursorOwnerID string `json:"cursorOwnerId,omitempty"`
	// WorkOrderID marks a run that started for a task. The task card shows its progress.
	WorkOrderID string `json:"workOrderId,omitempty"`
}

type FactoryStageRunFilters struct {
	FactoryID    uuid.UUID
	LineID       string
	StageKey     string
	AutomationID string
	Status       string
	Search       string
	Cursor       string
	Limit        int
	// By default the task timeline excludes line steps and planning sessions.
	WorkOrderID      uuid.UUID
	TaskHistory      bool
	WorkspaceHistory bool
	Since            time.Time
	Before           time.Time
}

type FactoryStageActiveRun struct {
	CanvasRun   `gorm:"embedded"`
	ActiveCount int64
}

type FactoryStageRunTask struct {
	FactoryWorkOrder `gorm:"embedded"`
	InvocationID     uuid.UUID
	StageKey         string
}

type factoryStageRunCursor struct {
	CreatedAt time.Time `json:"createdAt"`
	ID        uuid.UUID `json:"id"`
}

func (r *CanvasRun) BeforeCreate(tx *gorm.DB) error {
	if r.FactoryContext != nil || r.ParentRunID != nil {
		return nil
	}
	canvas := r.canvas
	if canvas == nil {
		canvas = &Canvas{}
		if err := tx.Select("id", "organization_id", "factory_id", "name", "column_key", "display_column_key").Where("id = ?", r.WorkflowID).First(canvas).Error; err != nil {
			return err
		}
	}
	if canvas.FactoryID == nil {
		return nil
	}
	version := r.version
	if version == nil {
		version = &CanvasVersion{}
		if err := tx.Select("nodes").Where("id = ?", r.VersionID).First(version).Error; err != nil {
			return err
		}
	}
	key := ""
	if canvas.ColumnKey != nil {
		key = *canvas.ColumnKey
	}
	templateID := FactoryAppTemplateID(version.Nodes)
	if key == "" {
		switch {
		case templateID == "backlog" || templateID == "scheduled-intake" || templateID == "issue-intake" || strings.HasPrefix(templateID, "intake:"):
			key = "backlog"
		case templateID == "risk-score" || templateID == "visual-evidence" || templateID == "review-request" || strings.HasPrefix(templateID, "pr-feedback:"):
			key = "verify"
		case templateID == "pr-closure":
			key = "done"
		}
	}
	if canvas.DisplayColumnKey != "" {
		key = canvas.DisplayColumnKey
	}
	if key == "implement" {
		key = "phase-0"
	}
	if key == "" {
		return nil
	}
	context := FactoryRunContext{FactoryID: canvas.FactoryID.String(), StageKey: key, StageName: key, AutomationName: canvas.Name, TemplateID: templateID, Trigger: "Automatic"}
	// A script-only trigger can also create tasks through the runner tools.
	if templateID == FactoryAppTemplateCustomAutomationID && cursorWorkspaceTrigger(version.Nodes, r.NodeID) {
		factory, err := FindFactory(tx, canvas.OrganizationID, *canvas.FactoryID)
		if err != nil {
			return err
		}
		if factory.SubscriptionProvider() == SubscriptionProviderCursor {
			context.CursorOwnerID = factory.OnboardingConfigValue().CodexDefaultOwnerID
		}
	}
	for _, node := range version.Nodes {
		if node.ID == r.NodeID && node.Ref.Trigger != nil {
			switch node.Ref.Trigger.Name {
			case "schedule":
				context.Trigger = "Scheduled"
			case "start":
				context.Trigger = "Manual"
			case "onWebhook":
				context.Trigger = "Webhook"
			}
		}
	}
	if user, ok := tx.Statement.Context.Value(factoryRunInitiatorKey{}).(User); ok {
		context.Trigger, context.InitiatorID, context.InitiatorName = "Manual", user.ID.String(), user.Name
	}
	var lines []FactoryLine
	if err := tx.Where("factory_id = ?", *canvas.FactoryID).Find(&lines).Error; err != nil {
		return err
	}
	for _, line := range lines {
		for _, stage := range line.StagesValue() {
			if stage.Key == context.StageKey {
				context.StageName = stage.Name
				break
			}
		}
	}
	r.FactoryContext = factoryRunContext(context)
	return nil
}

// CaptureFactoryEventContext uses the admitted event's task identity for line scope.
// Request attribution stays outside the automation's user-controlled payload.
func (r *CanvasRun) CaptureFactoryEventContext(tx *gorm.DB, data JSONValue) error {
	if r.FactoryContext == nil {
		return nil
	}
	type eventWorkOrder struct {
		ID string `json:"id"`
	}
	var event struct {
		Type string `json:"type"`
		Data struct {
			WorkOrder      eventWorkOrder `json:"workOrder"`
			SnakeWorkOrder eventWorkOrder `json:"work_order"`
		} `json:"data"`
	}
	encoded, err := data.MarshalJSON()
	if err != nil {
		return err
	}
	if err := json.Unmarshal(encoded, &event); err != nil {
		// Arbitrary trigger payloads do not have to use the factory event envelope.
		return nil
	}
	context := r.FactoryContext.Data()
	if context.InitiatorID == "" {
		switch event.Type {
		case "manual.run":
			context.Trigger = "Manual"
		case "scheduler.tick":
			context.Trigger = "Scheduled"
		}
	}
	workOrderID := event.Data.WorkOrder.ID
	if workOrderID == "" {
		workOrderID = event.Data.SnakeWorkOrder.ID
	}
	if id, err := uuid.Parse(workOrderID); err == nil {
		var orders int64
		if err := tx.Model(&FactoryWorkOrder{}).Where("id = ? AND factory_id = ?", id, context.FactoryID).Count(&orders).Error; err != nil {
			return err
		}
		if orders > 0 {
			context.WorkOrderID = id.String()
		}
		var dispatch FactoryWorkOrderLineDispatch
		err := tx.Where("work_order_id = ? AND factory_id = ?", id, context.FactoryID).Order("created_at DESC, id DESC").First(&dispatch).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			context.LineID = dispatch.LineID.String()
		}
	}
	r.FactoryContext = factoryRunContext(context)
	return tx.Model(r).Update("factory_context", r.FactoryContext).Error
}

// SetFactoryStage captures the dispatch snapshot before the run has an event or execution.
func (r *CanvasRun) SetFactoryStage(tx *gorm.DB, factoryID, lineID, workOrderID uuid.UUID, stageKey, stageName string) error {
	if err := r.BeforeCreate(tx); err != nil {
		return err
	}
	context := FactoryRunContext{FactoryID: factoryID.String(), AutomationName: "Automation", Trigger: "Automatic"}
	if r.FactoryContext != nil {
		context = r.FactoryContext.Data()
	}
	context.LineID, context.StageKey, context.StageName = lineID.String(), stageKey, stageName
	context.WorkOrderID = workOrderID.String()
	var canvas Canvas
	if err := tx.Select("display_column_key", "name").Where("id = ?", r.WorkflowID).First(&canvas).Error; err != nil {
		return err
	}
	context.AutomationName = canvas.Name
	if canvas.DisplayColumnKey != "" {
		context.StageKey, context.StageName = canvas.DisplayColumnKey, canvas.DisplayColumnKey
	}
	r.FactoryContext = factoryRunContext(context)
	return nil
}

func ListFactoryStageRuns(tx *gorm.DB, filters FactoryStageRunFilters) ([]CanvasRun, int64, string, error) {
	query := factoryStageRunQuery(tx, filters)
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return nil, 0, "", err
	}
	if filters.Cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(filters.Cursor)
		var cursor factoryStageRunCursor
		if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.ID == uuid.Nil || cursor.CreatedAt.IsZero() {
			return nil, 0, "", ErrFactoryStageRunCursor
		}
		query = query.Where("(created_at, id) < (?, ?)", cursor.CreatedAt, cursor.ID)
	}
	var runs []CanvasRun
	if err := query.Order("created_at DESC, id DESC").Limit(filters.Limit + 1).Find(&runs).Error; err != nil {
		return nil, 0, "", err
	}
	next := ""
	if len(runs) > filters.Limit {
		runs = runs[:filters.Limit]
		last := runs[len(runs)-1]
		data, _ := json.Marshal(factoryStageRunCursor{CreatedAt: *last.CreatedAt, ID: last.ID})
		next = base64.RawURLEncoding.EncodeToString(data)
	}
	return runs, count, next, nil
}

// ListFactoryStageActiveRuns lists taskless runs. Task cards already show runs that started for a task.
func ListFactoryStageActiveRuns(tx *gorm.DB, factoryID uuid.UUID, lineID string) ([]FactoryStageActiveRun, error) {
	query := factoryStageRunQuery(tx, FactoryStageRunFilters{FactoryID: factoryID, LineID: lineID, Status: "active"}).
		Where("COALESCE(factory_context->>'workOrderId', '') = ''").
		Where("NOT EXISTS (SELECT 1 FROM factory_planning_sessions s WHERE s.canvas_run_id = workflow_runs.id)").
		Where("NOT EXISTS (SELECT 1 FROM factory_work_order_refinement_runs r WHERE r.run_id = workflow_runs.id)").
		// Discussion handlers resolve the task after the root event starts the run.
		Where(`NOT EXISTS (
			SELECT 1 FROM factory_pr_feedback_handlers h
			WHERE h.canvas_id = workflow_runs.workflow_id AND h.factory_id = ?
		)`, factoryID).
		Where(`NOT EXISTS (
			SELECT 1 FROM factory_pull_request_runs r
			JOIN factory_pull_requests p ON p.id = r.pull_request_id
			WHERE r.run_id = workflow_runs.id AND p.factory_id = ?
		)`, factoryID).
		Select("workflow_runs.*, COUNT(*) OVER (PARTITION BY factory_context->>'stageKey') AS active_count, ROW_NUMBER() OVER (PARTITION BY factory_context->>'stageKey' ORDER BY created_at, id) AS position")
	var runs []FactoryStageActiveRun
	err := tx.Table("(?) AS active", query).Where("position <= 3").Order("created_at, id").Scan(&runs).Error
	return runs, err
}

// FindFactoryStageRunForTrace also accepts runs that predate placement snapshots.
func FindFactoryStageRunForTrace(tx *gorm.DB, factory *Factory, runID uuid.UUID) (*CanvasRun, error) {
	var run CanvasRun
	err := factoryRunScope(tx, factory.ID, true).
		Where("id = ? AND workflow_id IN (SELECT id FROM workflows WHERE organization_id = ?)", runID, factory.OrganizationID).
		First(&run).Error
	return &run, err
}

func FindFactoryIDForStageRun(tx *gorm.DB, organizationID, id uuid.UUID) (uuid.UUID, error) {
	// Check the queue first because admission removes the queue item as it creates the run.
	var queued FactoryWorkOrderQueueItem
	err := tx.Select("factory_id").Where("id = ? AND organization_id = ?", id, organizationID).Take(&queued).Error
	if err == nil {
		return queued.FactoryID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, err
	}
	rejected, err := FindRejectedStepAdmission(tx, organizationID, id)
	if err == nil {
		return rejected.FactoryID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, err
	}

	var owner struct{ FactoryID string }
	err = tx.Model(&CanvasRun{}).
		Joins("JOIN workflows w ON w.id = workflow_runs.workflow_id").
		Select("COALESCE(NULLIF(workflow_runs.factory_context->>'factoryId', ''), w.factory_id::text, '') AS factory_id").
		Where("workflow_runs.id = ? AND w.organization_id = ?", id, organizationID).
		Take(&owner).Error
	if err != nil {
		return uuid.Nil, err
	}
	factoryID, err := uuid.Parse(owner.FactoryID)
	if err != nil || factoryID == uuid.Nil {
		return uuid.Nil, gorm.ErrRecordNotFound
	}
	return factoryID, nil
}

func ListFactoryStageRunTaskIDs(tx *gorm.DB, factory *Factory, runID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	scope := factoryRunScope(tx, factory.ID, true).Select("id, parent_run_id, factory_context, workflow_id, version_id, node_id").
		Where("workflow_id IN (SELECT id FROM workflows WHERE organization_id = ?)", factory.OrganizationID)
	links := factoryStageRunTaskLinks(tx, factory.ID, uuid.Nil)
	err := tx.Raw(`
		WITH RECURSIVE scoped_runs AS NOT MATERIALIZED (?), linked_runs AS (
			SELECT * FROM scoped_runs WHERE id = ?
			UNION
			SELECT parent.* FROM scoped_runs parent
			JOIN linked_runs child ON parent.id = child.parent_run_id
		)
		SELECT id FROM factory_work_orders WHERE factory_id = ? AND (
			id IN (SELECT work_order_id FROM (?) links WHERE run_id = ? OR inheritable) OR
			id::text IN (SELECT factory_context->>'workOrderId' FROM linked_runs)
		) ORDER BY id`, scope, runID, factory.ID, links, runID).Scan(&ids).Error
	return ids, err
}

func ListFactoryStageRunTasks(tx *gorm.DB, factoryID uuid.UUID, runs []CanvasRun) ([]FactoryStageRunTask, error) {
	ids := make([]uuid.UUID, len(runs))
	for i, run := range runs {
		ids[i] = run.ID
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// Keep each invocation's descendants even when another requested run is in its subtree.
	var tasks []FactoryStageRunTask
	if err := tx.Raw(`
		WITH RECURSIVE descendants AS (
			SELECT id AS invocation_id, id AS run_id FROM workflow_runs WHERE id IN ?
			UNION
			SELECT parent.invocation_id, child.id FROM workflow_runs child
			JOIN descendants parent ON child.parent_run_id = parent.run_id
		)
		SELECT task.*, d.invocation_id FROM descendants d
		JOIN factory_work_orders task ON task.source_run_id = d.run_id
		WHERE task.factory_id = ? ORDER BY task.created_at, task.id`, ids, factoryID).Scan(&tasks).Error; err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return tasks, nil
	}
	orderIDs := make([]uuid.UUID, len(tasks))
	for i := range tasks {
		orderIDs[i] = tasks[i].ID
	}
	var dispatches []FactoryWorkOrderLineDispatch
	if err := tx.Select("DISTINCT ON (work_order_id) work_order_id, current_stage_key").Where("work_order_id IN ?", orderIDs).Order("work_order_id, created_at DESC, id DESC").Find(&dispatches).Error; err != nil {
		return nil, err
	}
	stages := map[uuid.UUID]string{}
	for _, dispatch := range dispatches {
		stages[dispatch.WorkOrderID] = dispatch.CurrentStageKey
	}
	for i := range tasks {
		task := &tasks[i]
		switch task.State {
		case FactoryWorkOrderStateDraft:
			task.StageKey = "backlog"
		case FactoryWorkOrderStateClosed:
			task.StageKey = "done"
		default:
			task.StageKey = stages[task.ID]
		}
	}
	return tasks, nil
}

func ListFactoryStageRunAutomations(tx *gorm.DB, filters FactoryStageRunFilters) ([]Canvas, error) {
	var rows []Canvas
	err := factoryStageRunQuery(tx, FactoryStageRunFilters{FactoryID: filters.FactoryID, LineID: filters.LineID, StageKey: filters.StageKey}).Select("DISTINCT ON (workflow_id) workflow_id AS id, factory_context->>'automationName' AS name").Order("workflow_id, created_at DESC, id DESC").Scan(&rows).Error
	return rows, err
}

// FactoryRunForNotification resolves internal work to its visible invocation.
func FactoryRunForNotification(tx *gorm.DB, runID uuid.UUID) (*CanvasRun, error) {
	for depth := 0; depth < 100; depth++ {
		var run CanvasRun
		if err := tx.Where("id = ?", runID).First(&run).Error; err != nil {
			return nil, err
		}
		if run.FactoryContext != nil {
			return &run, nil
		}
		if run.ParentRunID == nil {
			return nil, nil
		}
		runID = *run.ParentRunID
	}
	return nil, errors.New("factory run ancestry exceeds maximum depth")
}

func factoryRunContext(context FactoryRunContext) *datatypes.JSONType[FactoryRunContext] {
	value := datatypes.NewJSONType(context)
	return &value
}

func factoryStageRunQuery(tx *gorm.DB, filters FactoryStageRunFilters) *gorm.DB {
	query := factoryRunScope(tx, filters.FactoryID, filters.WorkspaceHistory || filters.TaskHistory)
	if filters.WorkspaceHistory && (filters.Status == "" || filters.Status == "all" || filters.Status == "active" || filters.Status == "queued") {
		query = tx.Model(&CanvasRun{}).Table("(?) AS workflow_runs", tx.Raw(`? UNION ALL ?`, query, queuedStageRuns(tx, filters)))
	}
	if filters.LineID != "" {
		query = query.Where("COALESCE(factory_context->>'lineId', '') IN ('', ?)", filters.LineID)
	}
	if filters.StageKey != "" {
		query = query.Where("factory_context->>'stageKey' = ?", filters.StageKey)
	}
	if filters.AutomationID != "" {
		query = query.Where("workflow_id = ?", filters.AutomationID)
	}
	if filters.WorkOrderID != uuid.Nil {
		if filters.TaskHistory {
			query = query.Where("factory_context->>'workOrderId' = ? OR id IN (?)", filters.WorkOrderID.String(), factoryStageTaskRunTree(tx, filters.FactoryID, filters.WorkOrderID))
		} else {
			query = query.
				Where("(factory_context->>'workOrderId' = ? OR EXISTS (SELECT 1 FROM factory_work_order_attached_runs a WHERE a.run_id = workflow_runs.id AND a.work_order_id = ?))", filters.WorkOrderID.String(), filters.WorkOrderID).
				Where("NOT EXISTS (SELECT 1 FROM factory_work_order_executions e WHERE e.run_id = workflow_runs.id)").
				Where("NOT EXISTS (SELECT 1 FROM factory_planning_sessions s WHERE s.canvas_run_id = workflow_runs.id)")
		}
	}
	if !filters.Since.IsZero() {
		query = query.Where("created_at >= ?", filters.Since)
	}
	if !filters.Before.IsZero() {
		query = query.Where("created_at < ?", filters.Before)
	}
	if filters.Search != "" {
		term := "%" + strings.ToLower(filters.Search) + "%"
		query = query.Where("(LOWER(factory_context->>'automationName') LIKE ? OR LOWER(factory_context->>'initiatorName') LIKE ? OR id::text LIKE ?)", term, term, term)
	}
	switch filters.Status {
	case "", "all":
	case "active":
		query = query.Where("state IN ?", []string{CanvasRunStatePending, CanvasRunStateStarted, CanvasRunStateCancelling})
	case "queued":
		query = query.Where("(state = ? OR (state = ? AND NOT EXISTS (SELECT 1 FROM workflow_node_executions e WHERE e.run_id = workflow_runs.id)))", CanvasRunStatePending, CanvasRunStateStarted)
	case "running":
		query = query.Where("state = ? AND EXISTS (SELECT 1 FROM workflow_node_executions e WHERE e.run_id = workflow_runs.id)", CanvasRunStateStarted)
	case "cancelling":
		query = query.Where("state = ?", CanvasRunStateCancelling)
	default:
		query = query.Where("state = ? AND result = ?", CanvasRunStateFinished, map[string]string{"completed": CanvasRunResultPassed, "failed": CanvasRunResultFailed, "cancelled": CanvasRunResultCancelled}[filters.Status])
	}
	return query
}

func queuedStageRuns(tx *gorm.DB, filters FactoryStageRunFilters) *gorm.DB {
	// Project the receipt as a pending run for history only. Admission replaces
	// the receipt with a persisted run in the same transaction, using the same ID.
	return tx.Raw(`
		SELECT receipt.*
		FROM factory_work_order_queue_items q
		JOIN factories f ON f.id = q.factory_id AND f.organization_id = q.organization_id
		JOIN workflows w ON w.id = q.app_id AND w.organization_id = q.organization_id
		JOIN factory_work_order_line_dispatches d ON d.id = q.line_dispatch_id
		LEFT JOIN LATERAL (SELECT s AS stage FROM jsonb_array_elements(d.stages) s WHERE s->>'key' = q.stage_key LIMIT 1) stage ON true
		LEFT JOIN LATERAL (SELECT s AS stage FROM jsonb_array_elements(d.stages) s WHERE s->>'key' = stage.stage->>'agent_display_key' LIMIT 1) display ON true
		CROSS JOIN LATERAL jsonb_populate_record(NULL::workflow_runs, jsonb_build_object(
			'id', q.id, 'workflow_id', q.app_id, 'state', CAST(@pending AS text),
			'created_at', q.created_at AT TIME ZONE 'UTC', 'updated_at', q.created_at AT TIME ZONE 'UTC',
			'factory_context', jsonb_build_object(
				'factoryId', q.factory_id, 'workOrderId', q.work_order_id, 'lineId', q.line_id,
				'automationName', q.step_name, 'trigger', 'Automatic',
				'stageKey', COALESCE(display.stage->>'key', q.stage_key),
				'stageName', COALESCE(display.stage->>'name', stage.stage->>'name', q.stage_key)
			)
		)) receipt
		WHERE q.factory_id = @factory`, sql.Named("factory", filters.FactoryID), sql.Named("pending", CanvasRunStatePending))
}

func factoryStageTaskRunTree(tx *gorm.DB, factoryID, workOrderID uuid.UUID) *gorm.DB {
	scope := factoryRunScope(tx, factoryID, true).Select("id, parent_run_id, factory_context, workflow_id, version_id, node_id")
	links := factoryStageRunTaskLinks(tx, factoryID, workOrderID)
	// Walk up from task creation separately so ancestors do not pull in siblings.
	return tx.Raw(`
		WITH RECURSIVE linked_runs AS NOT MATERIALIZED (?), task_runs AS (
			SELECT id FROM linked_runs
			WHERE factory_context->>'workOrderId' = ? OR id IN (SELECT run_id FROM (?) links WHERE inheritable)
			UNION
			SELECT child.id FROM linked_runs child
			JOIN task_runs parent ON child.parent_run_id = parent.id
		), creation_ancestry AS (
			SELECT run.id, run.parent_run_id FROM linked_runs run
			JOIN factory_work_orders task ON task.source_run_id = run.id
			WHERE task.factory_id = ? AND task.id = ?
			UNION
			SELECT parent.id, parent.parent_run_id FROM linked_runs parent
			JOIN creation_ancestry child ON parent.id = child.parent_run_id
		)
		SELECT id FROM task_runs
		UNION
		SELECT id FROM creation_ancestry`, scope, workOrderID.String(), links, factoryID, workOrderID)
}

func factoryRunScope(tx *gorm.DB, factoryID uuid.UUID, includeHistorical bool) *gorm.DB {
	query := tx.Model(&CanvasRun{})
	if !includeHistorical {
		return query.Where("factory_context->>'factoryId' = ?", factoryID.String())
	}
	return query.Where(`factory_context->>'factoryId' = ? OR (
		COALESCE(factory_context->>'factoryId', '') = '' AND EXISTS (
			SELECT 1 FROM workflows w WHERE w.id = workflow_runs.workflow_id AND w.factory_id = ?
		)
	)`, factoryID.String(), factoryID)
}

// Look up task links in the caller's linked_runs CTE. Shared creators link to
// each task directly, but creation alone does not link their descendants.
func factoryStageRunTaskLinks(tx *gorm.DB, factoryID, taskID uuid.UUID) *gorm.DB {
	return tx.Raw(`
		SELECT o.source_run_id AS run_id, o.id AS work_order_id, NOT EXISTS (
			SELECT 1 FROM factory_work_orders shared
			WHERE shared.source_run_id = o.source_run_id AND shared.factory_id = o.factory_id AND shared.id <> o.id
		) AS inheritable
		FROM factory_work_orders o
		WHERE o.factory_id = @factory AND (@task = @nil OR o.id = @task) AND o.source_run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT run_id, work_order_id, true FROM factory_work_order_executions
		WHERE factory_id = @factory AND (@task = @nil OR work_order_id = @task) AND run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT run_id, work_order_id, true FROM factory_work_order_attached_runs
		WHERE (@task = @nil OR work_order_id = @task) AND run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT r.run_id, p.work_order_id, true FROM factory_pull_request_runs r
		JOIN factory_pull_requests p ON p.id = r.pull_request_id
		WHERE p.factory_id = @factory AND (@task = @nil OR p.work_order_id = @task) AND r.run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT run_id, work_order_id, true FROM factory_work_order_refinement_runs
		WHERE (@task = @nil OR work_order_id = @task) AND run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT s.canvas_run_id, link.work_order_id, true FROM factory_planning_sessions s
		JOIN factory_planning_session_work_orders link ON link.session_id = s.id
		WHERE s.factory_id = @factory AND (@task = @nil OR link.work_order_id = @task) AND s.canvas_run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT canvas_run_id, draft_work_order_id, true FROM factory_planning_sessions
		WHERE factory_id = @factory AND (@task = @nil OR draft_work_order_id = @task) AND canvas_run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT source_run_id, work_order_id, true FROM factory_work_order_comments
		WHERE factory_id = @factory AND (@task = @nil OR work_order_id = @task) AND source_run_id IN (SELECT id FROM linked_runs)
		UNION ALL
		SELECT r.id, e.work_order_id, true FROM factory_work_order_events e
		JOIN factory_work_orders o ON o.id = e.work_order_id
		JOIN linked_runs r ON r.id::text = e.data#>>'{run,id}'
		WHERE o.factory_id = @factory AND (@task = @nil OR o.id = @task)
		-- Initial labels, creation, and copied promotion references repeat the source-run link above.
		AND NOT (
			o.source_run_id IS NOT DISTINCT FROM r.id AND (
				e.type = @statusUpdated AND (
					e.data->>'fromState' IS NOT DISTINCT FROM '' OR (
						e.data->>'fromState' IS NOT DISTINCT FROM @draft AND e.data->>'toState' IS NOT DISTINCT FROM @open
						AND NOT COALESCE(e.data->>'runAttributed' = 'true', e.data->>'automation' IS NOT NULL)
					)
				) OR e.type = @labelsUpdated AND COALESCE(e.data->>'initial' = 'true', (
					-- For old events, keep an ambiguous first add by the creator direct-only.
					e.data->'removed' IS NULL AND NOT EXISTS (
						SELECT 1 FROM factory_work_order_events earlier
						WHERE earlier.work_order_id = e.work_order_id AND earlier.type = @labelsUpdated
						AND (earlier.created_at, earlier.id) < (e.created_at, e.id)
					)
				))
			)
		)
		UNION ALL
		SELECT run_id, work_order_id, true FROM (@onTaskLinks) on_task
		WHERE (@task = @nil OR work_order_id = @task)
		UNION ALL
		SELECT decisions.run_id, o.id, true FROM (@decisions) decisions
		JOIN factory_work_orders o ON o.id = decisions.work_order_id
		WHERE o.factory_id = @factory AND (@task = @nil OR o.id = @task)
	`, sql.Named("factory", factoryID), sql.Named("task", taskID), sql.Named("nil", uuid.Nil),
		sql.Named("statusUpdated", factorymodel.EventTypeOrderStatusUpdated),
		sql.Named("labelsUpdated", factorymodel.EventTypeOrderLabelsUpdated),
		sql.Named("draft", FactoryWorkOrderStateDraft), sql.Named("open", FactoryWorkOrderStateOpen),
		sql.Named("onTaskLinks", factoryStageRunOnTaskLinks(tx, tx.Raw("SELECT * FROM linked_runs"), factoryID)),
		sql.Named("decisions", latestDuplicateTaskDecisions(tx)))
}

// IsFactoryStageRunOnTask distinguishes task input from tasks created by the run.
func IsFactoryStageRunOnTask(tx *gorm.DB, factory *Factory, run *CanvasRun) (bool, error) {
	var matched bool
	runs := tx.Model(&CanvasRun{}).Where("id = ? AND workflow_id = ?", run.ID, run.WorkflowID)
	err := tx.Raw("SELECT EXISTS (?)", factoryStageRunOnTaskLinks(tx, runs, factory.ID)).Scan(&matched).Error
	return matched, err
}

func factoryStageRunOnTaskLinks(tx, runs *gorm.DB, factoryID uuid.UUID) *gorm.DB {
	return tx.Raw(`
		SELECT r.id AS run_id, o.id AS work_order_id FROM (?) r
		JOIN workflow_events e ON e.run_id = r.id AND e.workflow_id = r.workflow_id AND e.node_id = r.node_id
		JOIN workflows w ON w.id = r.workflow_id
		JOIN workflow_versions v ON v.id = r.version_id AND v.workflow_id = r.workflow_id
		JOIN factory_work_orders o ON o.organization_id = w.organization_id AND o.id = ?
		WHERE o.factory_id = ? AND COALESCE(r.factory_context->>'workOrderId', '') = ''
		AND e.execution_id IS NULL AND e.data->>'type' = ?
		AND EXISTS (
			SELECT 1 FROM jsonb_array_elements(v.nodes) node
			WHERE node->>'id' = r.node_id AND node->>'type' = 'trigger'
			-- Match Node.ComponentName: use the first nonempty name.
			AND COALESCE(NULLIF(node#>>'{ref,component,name}', ''), NULLIF(node#>>'{ref,trigger,name}', ''),
				node#>>'{ref,widget,name}') = 'onWorkOrder'
		)
	`, runs, recordedTaskUUID(gorm.Expr("e.data#>>'{data,workOrder,id}'")), factoryID, workOrderCreatedPayloadType)
}

func recordedTaskUUID(candidate clause.Expr) clause.Expr {
	// PostgreSQL accepts optional braces and hyphens between groups of four hex digits.
	// Check before casting so malformed JSON is harmless on PostgreSQL 14 as well.
	const groups = `[0-9a-f]{4}(-?[0-9a-f]{4}){7}`
	return gorm.Expr("CASE WHEN ? ~* ? THEN (?)::uuid END", candidate, `^(`+groups+`|[{]`+groups+`[}])$`, candidate)
}

func latestDuplicateTaskDecisions(tx *gorm.DB) *gorm.DB {
	// Only the last attempt for each input to a Create Task node counts.
	return tx.Raw(`
		SELECT e.run_id, @taskID AS work_order_id
		FROM workflow_node_executions e
		JOIN workflow_runs r ON r.id = e.run_id AND r.workflow_id = e.workflow_id
		JOIN workflow_versions v ON v.id = r.version_id AND v.workflow_id = r.workflow_id
		WHERE e.run_id IN (SELECT id FROM linked_runs) AND e.node_id <> '' AND e.result = @passed
		AND @taskID <> @nil
		AND EXISTS (
			SELECT 1 FROM jsonb_array_elements(v.nodes) node
			WHERE node->>'id' = e.node_id AND node#>>'{ref,component,name}' = 'createWorkOrder'
		)
		AND NOT EXISTS (
			SELECT 1 FROM workflow_node_executions later
			WHERE later.run_id = e.run_id AND later.workflow_id = e.workflow_id AND later.node_id = e.node_id
			AND later.event_id = e.event_id
			AND (later.created_at, later.id) > (e.created_at, e.id)
		)`, sql.Named("taskID", recordedTaskUUID(gorm.Expr("e.metadata->>?", CanvasNodeExecutionExistingTaskIDKey))),
		sql.Named("passed", CanvasNodeExecutionResultPassed), sql.Named("nil", uuid.Nil))
}
