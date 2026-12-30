package models

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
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
	ClosedAt   *time.Time
	Returns    []time.Time          `gorm:"serializer:json"`
	Dispatches []metricTaskDispatch `gorm:"serializer:json"`
}

type metricTaskDispatch struct {
	Stages   []FactoryLineStage
	Started  time.Time
	Updated  time.Time
	Finished *time.Time
	Current  string
	Steps    []metricTaskStep
}

type metricTaskStep struct {
	Key   string
	Name  string
	Index int
	At    time.Time
}

// LoadMetricTaskFlow follows the same creation cohort as the velocity table.
// The period limits task creation, not subsequent movements or closure.
func (f *Factory) LoadMetricTaskFlow(tx *gorm.DB, data *FactoryMetricVelocityData, from, until time.Time) error {
	lines, err := f.ListLines(tx.Select("stages", "steps"))
	if err != nil {
		return fmt.Errorf("read workspace columns: %w", err)
	}
	// The workspace board opens the first line. Legacy lines without saved
	// stages derive the board from their steps.
	if len(lines) > 0 {
		data.TaskColumns, err = lines[0].executionStages(tx)
		if err != nil {
			return fmt.Errorf("read workspace board stages: %w", err)
		}
		lines[0].Stages = data.TaskColumns
	}
	tasks := data.Tasks
	if len(tasks) == 0 {
		return nil
	}
	args := f.metricArgs(from, until, false)
	args["draft"] = FactoryWorkOrderStateDraft
	args["verify"] = CanvasColumnKeyVerify
	var history []metricTaskHistory
	if err := tx.Raw(metricTaskFlowSQL, args).Scan(&history).Error; err != nil {
		return fmt.Errorf("read task flow: %w", err)
	}

	columns := metricTaskColumns(lines, history)
	byID := make(map[uuid.UUID]*FactoryMetricVelocityTask, len(tasks))
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	for _, row := range history {
		if task := byID[row.TaskID]; task != nil {
			row.apply(task, columns)
		}
	}
	return nil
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

func (h metricTaskHistory) apply(task *FactoryMetricVelocityTask, columns map[string]FactoryMetricTaskVisit) {
	if task.State == FactoryWorkOrderStateDraft {
		task.Visits = []FactoryMetricTaskVisit{columns[CanvasColumnKeyBacklog]}
		return
	}
	type entry struct {
		column FactoryMetricTaskVisit
		at     time.Time
	}
	var entries []entry
	enter := func(key string, at time.Time) {
		if column, ok := columns[key]; ok && (h.ClosedAt == nil || !at.After(*h.ClosedAt)) {
			entries = append(entries, entry{column, at})
		}
	}
	if len(h.Dispatches) == 0 || !h.Dispatches[0].directToVerify() {
		enter(CanvasColumnKeyBacklog, task.CreatedAt)
	}
	for _, d := range h.Dispatches {
		d.visit(enter)
	}
	for _, returned := range h.Returns {
		enter(CanvasColumnKeyBacklog, returned)
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return a.at.Compare(b.at) })
	if h.ClosedAt != nil {
		task.TimeToClose = new(h.ClosedAt.Sub(task.CreatedAt))
	}
	var path []FactoryMetricTaskVisit
	elapsed := make(map[string]time.Duration)
	for i, e := range entries {
		column := e.column
		if i+1 < len(entries) {
			elapsed[column.Key] += entries[i+1].at.Sub(e.at)
		} else if h.ClosedAt != nil {
			elapsed[column.Key] += h.ClosedAt.Sub(e.at)
		}
		// A retry or a move back must not create a cycle. Keep the latest
		// forward path and accumulate the time spent across repeated visits.
		for len(path) > 0 {
			last := path[len(path)-1]
			if last.Position < column.Position || (last.Position == column.Position && last.Key < column.Key) {
				break
			}
			path = path[:len(path)-1]
		}
		path = append(path, column)
	}
	for i := range path {
		if duration, ok := elapsed[path[i].Key]; ok && (i < len(path)-1 || h.ClosedAt != nil) {
			path[i].Duration = &duration
		}
	}
	task.Visits = path
}

// RecordPassedStageWithoutRun creates a zero-length placeholder execution
// when a PR enters Verify directly. It never visited the automation column.
func (d metricTaskDispatch) directToVerify() bool {
	return d.Current == CanvasColumnKeyVerify && d.Finished != nil && d.Started.Equal(*d.Finished)
}

func (d metricTaskDispatch) visit(enter func(string, time.Time)) {
	if d.directToVerify() || len(d.Steps) == 0 {
		enter(d.Current, d.Started)
		return
	}
	for i, step := range d.Steps {
		at := step.At
		if i == 0 {
			// Include the initial queue wait in the first column.
			at = d.Started
		}
		enter(step.Key, at)
	}
	// Manual columns can hold a task without creating a step execution.
	if d.Current != d.Steps[len(d.Steps)-1].Key {
		enter(d.Current, d.Updated)
	}
}

const metricTaskFlowSQL = `
SELECT t.id AS task_id,
	CASE WHEN t.state = @closed THEN status.closed_at END AS closed_at,
	status.returns,
	(SELECT json_agg(json_build_object(
		'Started', d.created_at, 'Updated', d.updated_at, 'Finished', d.finished_at, 'Stages', d.stages,
		'Current', CASE WHEN d.current_stage_key = '' AND d.result = @passed THEN @verify ELSE d.current_stage_key END,
		'Steps', (
			SELECT json_agg(json_build_object('At', e.created_at, 'Index', e.step_index,
				'Key', COALESCE(NULLIF(d.steps->e.step_index->>'stage_key', ''), 'phase-' || e.step_index),
				'Name', COALESCE(NULLIF(d.steps->e.step_index->>'stage_name', ''), e.step_name)
			) ORDER BY e.created_at, e.step_index)
			FROM factory_work_order_executions e
			WHERE e.line_dispatch_id = d.id AND e.work_order_id = t.id
		)
	) ORDER BY d.created_at, d.id)
	FROM factory_work_order_line_dispatches d
	WHERE d.work_order_id = t.id AND d.organization_id = t.organization_id AND d.factory_id = t.factory_id
	) AS dispatches
FROM factory_work_orders t
LEFT JOIN LATERAL (
	SELECT max(created_at) FILTER (WHERE data->>'toState' = @closed) AS closed_at,
		json_agg(created_at) FILTER (WHERE data->>'toState' = @draft AND data->>'fromState' <> '') AS returns
	FROM factory_work_order_events
	WHERE work_order_id = t.id AND type = @status
) status ON TRUE
WHERE t.organization_id = @organization AND t.factory_id = @workspace
	AND t.created_at >= @start AND t.created_at < @end
ORDER BY t.created_at DESC, t.id`
