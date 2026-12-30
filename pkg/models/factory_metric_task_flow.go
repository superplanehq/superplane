package models

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type FactoryMetricTaskVisit struct {
	Key      string
	Name     string
	Position int
	// A task still in this column has no completed duration.
	Duration *time.Duration
}

type metricTaskHistory struct {
	TaskID     uuid.UUID
	Events     []metricTaskEvent    `gorm:"serializer:json"`
	Dispatches []metricTaskDispatch `gorm:"serializer:json"`
}

type metricTaskEvent struct {
	At         time.Time
	State      string
	DispatchID uuid.UUID
	Key        string
	Initial    bool
	LineID     uuid.UUID
	AppID      uuid.UUID
}

type metricTaskDispatch struct {
	ID, LineID uuid.UUID
	Stages     []FactoryLineStage
	Started    time.Time
	PassedAt   *time.Time
	Current    string
	Steps      []metricTaskStep
	Plan       []FactoryLineStep
}

type metricTaskStep struct {
	Key    string
	Name   string
	Index  int
	At     time.Time
	Direct bool
}

// LoadMetricTaskFlow follows only the tasks selected for the creation table.
// Later movements and closures matter even when they fall outside its window.
func (f *Factory) LoadMetricTaskFlow(tx *gorm.DB, tasks map[uuid.UUID]*FactoryMetricVelocityTask) ([]FactoryLineStage, error) {
	lines, err := f.ListLines(tx.Select("stages", "steps"))
	if err != nil {
		return nil, fmt.Errorf("read workspace columns: %w", err)
	}
	var board []FactoryLineStage
	if len(lines) > 0 {
		board, err = lines[0].executionStages(tx)
		if err != nil {
			return nil, fmt.Errorf("read workspace board stages: %w", err)
		}
		lines[0].Stages = board
	}
	if len(tasks) == 0 {
		return board, nil
	}
	args := map[string]any{
		"organization": f.OrganizationID, "workspace": f.ID, "tasks": pq.Array(slices.Collect(maps.Keys(tasks))),
		"status": factory.EventTypeOrderStatusUpdated, "entered": factory.EventTypeOrderColumnEntered,
		"queued": factory.EventTypeLineStepExecutionQueued, "closed": FactoryWorkOrderStateClosed,
		"draft": FactoryWorkOrderStateDraft, "verify": CanvasColumnKeyVerify, "passed": CanvasRunResultPassed,
	}
	var history []metricTaskHistory
	if err := tx.Raw(metricTaskFlowSQL, args).Scan(&history).Error; err != nil {
		return nil, fmt.Errorf("read task flow: %w", err)
	}
	columns := metricTaskColumns(lines, history)
	for _, row := range history {
		row.apply(tasks[row.TaskID], columns)
	}
	return board, nil
}

// Use the board's current names and order, retaining removed columns only
// when they occur in dispatch snapshots. Legacy steps predate stage keys.
func metricTaskColumns(lines []FactoryLine, history []metricTaskHistory) map[string]FactoryMetricTaskVisit {
	columns := map[string]FactoryMetricTaskVisit{}
	add := func(key, name string, position int) {
		if _, exists := columns[key]; !exists && key != "" && key != CanvasColumnKeyDone {
			columns[key] = FactoryMetricTaskVisit{Key: key, Name: name, Position: position}
		}
	}
	for _, line := range lines {
		for i, stage := range line.Stages {
			add(stage.Key, stage.Name, i)
		}
	}
	for _, row := range history {
		for _, dispatch := range row.Dispatches {
			for i, stage := range dispatch.Stages {
				add(stage.Key, stage.Name, i)
			}
			for _, step := range dispatch.Steps {
				add(step.Key, step.Name, step.Index+1)
			}
		}
	}
	add(CanvasColumnKeyBacklog, "Backlog", 0)
	add(CanvasColumnKeyVerify, "Verify", len(columns)+1)
	return columns
}

// Keep the chronological visits separate from the chart's forward-only path.
// Status changes stop the clock at closure and restart it at reopening.
type metricTaskPoint struct {
	At                       time.Time
	Key                      string
	State                    string
	unknownStart, unknownEnd bool
}

func (h metricTaskHistory) timeline(created time.Time) []metricTaskPoint {
	var points []metricTaskPoint
	entries := make(map[uuid.UUID][]metricTaskEvent)
	var queues []metricTaskEvent
	for _, event := range h.Events {
		switch {
		case event.State != "":
			points = append(points, metricTaskPoint{At: event.At, State: event.State})
		case event.DispatchID != uuid.Nil:
			entries[event.DispatchID] = append(entries[event.DispatchID], event)
		default:
			queues = append(queues, event)
		}
	}

	if len(h.Dispatches) == 0 || !h.Dispatches[0].directToVerify() {
		points = append(points, metricTaskPoint{Key: CanvasColumnKeyBacklog, At: created})
	}
	for i, d := range h.Dispatches {
		// Queue events predate dispatch IDs. Only consider events before
		// the next dispatch starts on this task.
		end := len(queues)
		if i+1 < len(h.Dispatches) {
			end = sort.Search(len(queues), func(j int) bool { return !queues[j].At.Before(h.Dispatches[i+1].Started) })
		}
		moves := d.movements(entries[d.ID], queues[:end])
		points = append(points, moves...)
		queues = queues[end:]
	}
	slices.SortStableFunc(points, func(a, b metricTaskPoint) int { return a.At.Compare(b.At) })
	return points
}

func (h metricTaskHistory) apply(task *FactoryMetricVelocityTask, columns map[string]FactoryMetricTaskVisit) {
	task.Visits, task.TimeToClose = nil, nil
	var current metricTaskPoint
	var closedAt time.Time
	var inactive time.Duration
	for _, point := range h.timeline(task.CreatedAt) {
		if !closedAt.IsZero() {
			if point.State == "" || point.State == FactoryWorkOrderStateClosed {
				continue
			}
			inactive += point.At.Sub(closedAt)
			closedAt = time.Time{}
			if point.State == FactoryWorkOrderStateOpen {
				point.Key = current.Key
			}
			current = metricTaskPoint{}
		}
		if point.State == FactoryWorkOrderStateDraft {
			point.Key = CanvasColumnKeyBacklog
		}
		if point.Key != "" && point.Key == current.Key {
			current.unknownEnd = current.unknownEnd || point.unknownEnd
			continue
		}
		if current.Key != "" && !current.unknownStart && !current.unknownEnd && !point.unknownStart {
			task.Visits[len(task.Visits)-1].Duration = new(point.At.Sub(current.At))
		}
		if point.State == FactoryWorkOrderStateClosed {
			closedAt = point.At
			continue
		}
		current = point
		if column, ok := columns[point.Key]; ok {
			task.Visits = append(task.Visits, column)
		} else {
			current.Key = ""
		}
	}
	if task.State == FactoryWorkOrderStateClosed && !closedAt.IsZero() && !closedAt.Before(task.CreatedAt) {
		task.TimeToClose = new(closedAt.Sub(task.CreatedAt) - inactive)
	}
}

// A direct handoff stores a passed, zero-length placeholder execution.
// The dispatch itself can subsequently move to another column.
func (d metricTaskDispatch) directToVerify() bool {
	return len(d.Steps) > 0 && d.Steps[0].Direct
}

func (d metricTaskDispatch) movements(entries, queues []metricTaskEvent) []metricTaskPoint {
	var points []metricTaskPoint
	if len(entries) == 0 || !entries[0].Initial {
		var cutoff time.Time
		if len(entries) != 0 {
			cutoff = entries[0].At
		}
		points = d.historicalMovements(queues, cutoff)
	}
	for _, event := range entries {
		if event.Key != CanvasColumnKeyDone && event.Key != CanvasColumnKeyBacklog {
			points = append(points, metricTaskPoint{Key: event.Key, At: event.At})
		}
	}
	// A rollout or flag change can interrupt tracking mid-dispatch.
	// The current column confirms the visit, but cannot date the move.
	if len(entries) > 0 && d.Current != "" && entries[len(entries)-1].Key != d.Current {
		if len(points) > 0 {
			points[len(points)-1].unknownEnd = true
		}
		if d.Current != CanvasColumnKeyDone && d.Current != CanvasColumnKeyBacklog {
			points = append(points, metricTaskPoint{Key: d.Current, At: entries[len(entries)-1].At, unknownStart: true})
		}
	}
	return points
}

// Execution times are a fallback only before the first recorded move.
// Never use the dispatch update time as the start of a manual wait.
func (d metricTaskDispatch) historicalMovements(queues []metricTaskEvent, cutoff time.Time) []metricTaskPoint {
	var points []metricTaskPoint
	for _, step := range d.Steps {
		if !cutoff.IsZero() && !step.At.Before(cutoff) {
			break
		}
		key := step.Key
		if step.Direct {
			key = CanvasColumnKeyVerify
		}
		points = append(points, metricTaskPoint{Key: key, At: step.At})
	}
	for _, q := range queues {
		if q.LineID != d.LineID || q.At.Before(d.Started) || (!cutoff.IsZero() && !q.At.Before(cutoff)) {
			continue
		}
		key := d.queuedColumn(q.AppID)
		points = append(points, metricTaskPoint{Key: key, At: q.At, unknownStart: key == ""})
	}
	slices.SortStableFunc(points, func(a, b metricTaskPoint) int { return a.At.Compare(b.At) })
	if len(points) == 0 {
		if !cutoff.IsZero() || d.Current == CanvasColumnKeyDone || d.Current == CanvasColumnKeyBacklog {
			return []metricTaskPoint{{At: d.Started}}
		}
		return []metricTaskPoint{{Key: d.Current, At: d.Started}}
	}
	// An empty manual stage can stop the task before its first execution.
	// Only include the initial queue wait if the first stage is known.
	if len(d.Stages) < 2 || d.directToVerify() || d.Stages[1].Key == points[0].Key {
		points[0].At = d.Started
	} else {
		points = append([]metricTaskPoint{{At: d.Started}}, points...)
	}
	last := &points[len(points)-1]
	switch {
	case !cutoff.IsZero(), d.Current == CanvasColumnKeyDone, d.Current == CanvasColumnKeyBacklog:
		// The dispatch overwrote its prior column. A task can have waited
		// for manual review after the last known execution.
		last.unknownEnd = last.Key != CanvasColumnKeyVerify
	case d.Current != "" && d.Current != last.Key:
		manual := metricTaskPoint{Key: d.Current, At: last.At, unknownStart: true}
		if d.stoppedForReview(*last) {
			manual.At = *d.PassedAt
			manual.unknownStart = false
		}
		points = append(points, manual)
	}
	return points
}

// The finalizer finishes a passed dispatch as it enters a manual column
// without steps. Only use that boundary for an adjacent automatic handoff.
func (d metricTaskDispatch) stoppedForReview(last metricTaskPoint) bool {
	if d.PassedAt == nil || d.PassedAt.Before(last.At) || last.Key == "" {
		return false
	}
	for i, stage := range d.Stages {
		if stage.Key != d.Current || i == 0 || stage.AutoAdvanceEnabled() {
			continue
		}
		previous := d.Stages[i-1]
		return previous.Key == last.Key && previous.AutoAdvanceEnabled() &&
			!slices.ContainsFunc(d.Plan, func(step FactoryLineStep) bool { return step.StageKey == d.Current })
	}
	return false
}

func (d metricTaskDispatch) queuedColumn(appID uuid.UUID) string {
	var key string
	for index, step := range d.Plan {
		if step.AppID != appID {
			continue
		}
		candidate := step.StageKey
		if candidate == "" {
			candidate = fmt.Sprintf("phase-%d", index)
		}
		if key != "" && key != candidate {
			return ""
		}
		key = candidate
	}
	return key
}

const metricTaskFlowSQL = `
SELECT t.id AS task_id,
	(SELECT json_agg(json_build_object(
		'At', e.created_at, 'State', e.data->>'toState', 'DispatchID', e.data->>'dispatchId',
		'Key', e.data->>'columnKey', 'Initial', e.data->'initial',
		'LineID', e.data#>>'{line,id}', 'AppID', e.data#>>'{app,id}'
	) ORDER BY e.created_at, e.id)
	FROM factory_work_order_events e
	WHERE e.work_order_id = t.id AND (e.type IN (@entered, @queued) OR
		(e.type = @status AND e.data->>'fromState' <> '' AND
			(e.data->>'toState' IN (@draft, @closed) OR e.data->>'fromState' = @closed)))
	) AS events,
	(SELECT json_agg(json_build_object(
		'ID', d.id, 'LineID', d.line_id, 'Started', d.created_at, 'Stages', d.stages,
		'PassedAt', CASE WHEN d.result = @passed THEN d.finished_at END,
		'Current', CASE WHEN d.current_stage_key = '' AND d.result = @passed THEN @verify ELSE d.current_stage_key END,
		'Plan', (SELECT json_agg(json_build_object('app_id', s->>'app_id', 'stage_key',s->>'stage_key'))
			FROM jsonb_array_elements(d.steps) s),
		'Steps', (
			SELECT json_agg(json_build_object('At', e.created_at, 'Index', e.step_index,
				'Key', COALESCE(NULLIF(d.steps->e.step_index->>'stage_key', ''), 'phase-' || e.step_index),
				'Name', COALESCE(NULLIF(d.steps->e.step_index->>'stage_name', ''), e.step_name),
				'Direct', e.run_id IS NULL AND e.result = @passed AND e.created_at = d.created_at
					AND e.finished_at = e.created_at
			) ORDER BY e.created_at, e.step_index)
			FROM factory_work_order_executions e
			WHERE e.line_dispatch_id = d.id AND e.work_order_id = t.id
		)
	) ORDER BY d.created_at, d.id)
	FROM factory_work_order_line_dispatches d
	WHERE d.work_order_id = t.id AND d.organization_id = t.organization_id AND d.factory_id = t.factory_id
	) AS dispatches
FROM factory_work_orders t
WHERE t.organization_id = @organization AND t.factory_id = @workspace AND t.id = ANY(CAST(@tasks AS uuid[]))`
