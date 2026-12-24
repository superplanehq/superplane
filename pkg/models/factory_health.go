package models

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

type FactoryHealthData struct {
	Tasks       []FactoryHealthTask
	Runs        []FactoryHealthRun
	Automations map[uuid.UUID]string
}

type FactoryHealthTask struct {
	ID         uuid.UUID
	Number     int64
	Key        string
	Title      string
	OwnerID    *uuid.UUID
	OwnerName  string
	Labels     []string `gorm:"serializer:json"`
	WaitingFor string
	CreatedAt  time.Time
	Events     []FactoryHealthEvent    `gorm:"serializer:json"`
	Executions []FactoryHealthInterval `gorm:"serializer:json"`
}

type FactoryHealthEvent struct {
	At     time.Time
	State  string
	Result string
}

type FactoryHealthInterval struct {
	StartedAt  time.Time
	FinishedAt time.Time
}

type FactoryHealthRun struct {
	ID           uuid.UUID
	FinishedAt   time.Time
	AutomationID uuid.UUID
	TaskID       *uuid.UUID
	Failed       bool
	Failure      string
	CostMicros   int64
}

// LoadHealth reads runs finished in [from, until) and task histories through
// the cutoff. A task can have started before either comparison period.
func (f *Factory) LoadHealth(tx *gorm.DB, from, until time.Time, includeLabels bool) (*FactoryHealthData, error) {
	args := f.metricArgs(from, until, includeLabels)
	args["passed"] = CanvasRunResultPassed
	args["nodeFailed"] = CanvasNodeExecutionResultFailed
	args["running"] = FactoryWorkOrderExecutionStatusRunning

	data := &FactoryHealthData{}
	if err := tx.Raw(factoryHealthRunsSQL, args).Scan(&data.Runs).Error; err != nil {
		return nil, fmt.Errorf("read workspace health runs: %w", err)
	}
	// Runs can finish after their task closed. Keep its filter metadata.
	linked := make([]uuid.UUID, 0)
	for _, run := range data.Runs {
		if run.TaskID != nil {
			linked = append(linked, *run.TaskID)
		}
	}
	args["linked"] = pq.Array(linked)
	if err := tx.Raw(factoryHealthTasksSQL, args).Scan(&data.Tasks).Error; err != nil {
		return nil, fmt.Errorf("read workspace health tasks: %w", err)
	}
	for i := range data.Tasks {
		data.Tasks[i].Key = f.WorkOrderKey(data.Tasks[i].Number)
	}
	automations, err := f.metricAutomations(tx, from)
	if err != nil {
		return nil, err
	}
	data.Automations = automations
	return data, nil
}

// A component can emit a failure even if its execution passed. Only project
// known outcomes and numeric exit codes. Provider messages can contain secrets.
// GitHub gives each observed check a key. It adds a pending placeholder with
// an empty key for each selected check that never appeared.
const factoryHealthFailureEventSQL = `
SELECT CASE
	WHEN e.channel = 'failed' AND e.data->>'type' ~ '^runner[A-Za-z]{0,24}[.]finished$'
		AND jsonb_typeof(e.data#>'{data,exit_code}') = 'number'
		AND e.data#>>'{data,exit_code}' ~ '^[1-9][0-9]{0,2}$'
		THEN 'Runner exited with code ' || (e.data#>>'{data,exit_code}')
	WHEN e.channel = 'timedOut' AND e.data->>'type' = 'github.pullRequestChecks' THEN
		CASE
			WHEN e.data#>'{data,selectedChecks}' @> '[{"status":"pending","key":""}]'
				THEN 'Expected CI check missing'
			WHEN e.data#>'{data,selectedChecks}' @> '[{"status":"pending"}]'
				THEN 'CI check still pending'
			ELSE 'Timed out waiting for CI checks'
		END
	WHEN e.channel = 'limitReached' AND e.data->>'type' IN ('pullRequest.activityAdded', 'pullRequest.activityUpdated')
		THEN 'Automatic fixes reached the attempt limit'
END
FROM workflow_events e
WHERE e.run_id = r.id AND e.workflow_id = r.automation_id AND e.execution_id IS NOT NULL
	AND e.channel IN ('failed', 'timedOut', 'limitReached')
ORDER BY e.created_at DESC, e.id DESC LIMIT 1
`

// A shared child canvas bills its nearest workspace run. Stop at another
// workspace automation because it has its own result and charges.
const factoryHealthRunsSQL = `
WITH RECURSIVE runs AS (` + factoryMetricRunsSQL + ` WHERE r.result IN (@passed, @failed)),
charged_runs AS (
	SELECT id, id AS root_id, 0 AS depth FROM runs
	UNION ALL
	SELECT c.id, r.root_id, r.depth + 1
	FROM charged_runs r JOIN workflow_runs c ON c.parent_run_id = r.id
	JOIN workflows w ON w.id = c.workflow_id
	WHERE r.depth < @maxDepth AND w.factory_id IS NULL AND w.organization_id = @organization
), costs AS (
	SELECT r.root_id, SUM(e.cost_micros) AS cost_micros
	FROM charged_runs r JOIN workspace_usage_events e ON e.canvas_run_id = r.id
	WHERE e.organization_id = @organization AND e.factory_id = @workspace AND e.occurred_at < @end
		AND e.occurred_at >= (SELECT LEAST(@start, MIN(started_at) AT TIME ZONE 'UTC') FROM runs)
	GROUP BY r.root_id
)
SELECT r.id, r.finished_at, r.automation_id, r.task_id, r.failed, COALESCE(c.cost_micros, 0) AS cost_micros,
	CASE WHEN r.failed THEN COALESCE(
		CASE r.failure_reason
			WHEN 'no_hosted_credit' THEN 'No hosted credits'
			WHEN 'hosted_subscription_required' THEN 'Hosted subscription required'
			WHEN 'payment_past_due' THEN 'Payment past due'
			WHEN 'subscription_paused' THEN 'Subscription paused'
			WHEN 'workspace_budget_empty' THEN 'Workspace budget exhausted'
		END,
		(SELECT n.name || ' failed' FROM workflow_node_executions x
		 JOIN workflow_nodes n ON n.workflow_id = x.workflow_id AND n.node_id = x.node_id
		 WHERE x.run_id = r.id AND x.workflow_id = r.automation_id AND x.result = @nodeFailed
		 ORDER BY x.updated_at DESC, x.id LIMIT 1),
		(` + factoryHealthFailureEventSQL + `),
		'Run failed'
	) END AS failure
FROM runs r LEFT JOIN costs c ON c.root_id = r.id
ORDER BY r.finished_at DESC, r.id DESC
`

// Status notes are current only. Reconstruct historical states from events.
// Keep all linked intervals, including work before the start of the report.
const factoryHealthTasksSQL = `
WITH tasks AS (
	SELECT id, title, number, created_at, labels_revision, status_note, source_run_id
	FROM factory_work_orders
	WHERE organization_id = @organization AND factory_id = @workspace
		AND ((created_at < @end AND (state <> @closed OR updated_at >= @start))
			 OR id = ANY(CAST(@linked AS uuid[])))
), links AS (
	SELECT t.id AS task_id, t.source_run_id AS run_id FROM tasks t WHERE t.source_run_id IS NOT NULL
	UNION ALL
	SELECT t.id, a.run_id FROM tasks t JOIN factory_work_order_attached_runs a ON a.work_order_id = t.id
	UNION ALL
	SELECT t.id, a.run_id FROM tasks t JOIN factory_work_order_refinement_runs a ON a.work_order_id = t.id
	UNION ALL
	SELECT t.id, p.run_id FROM tasks t JOIN factory_pull_requests pr ON pr.work_order_id = t.id
	JOIN factory_pull_request_runs p ON p.pull_request_id = pr.id
), intervals AS (
	SELECT t.id AS task_id, COALESCE(r.created_at AT TIME ZONE 'UTC', x.created_at) AS started_at,
		COALESCE(r.finished_at AT TIME ZONE 'UTC', x.finished_at) AS finished_at
	FROM tasks t JOIN factory_work_order_executions x ON x.work_order_id = t.id
	LEFT JOIN workflow_runs r ON r.id = x.run_id
	WHERE x.organization_id = @organization AND x.factory_id = @workspace
	UNION
	SELECT l.task_id, r.created_at AT TIME ZONE 'UTC', r.finished_at AT TIME ZONE 'UTC'
	FROM links l JOIN workflow_runs r ON r.id = l.run_id
	UNION
	SELECT t.id, r.created_at AT TIME ZONE 'UTC', r.finished_at AT TIME ZONE 'UTC'
	FROM workflows w JOIN workflow_runs r ON r.workflow_id = w.id
	JOIN tasks t ON t.id::text = r.factory_context->>'workOrderId'
	WHERE w.organization_id = @organization AND w.factory_id = @workspace
		AND r.created_at < @end AND r.created_at >= (SELECT MIN(created_at) AT TIME ZONE 'UTC' FROM tasks)
), work AS (
	SELECT task_id, json_agg(json_build_object('StartedAt', started_at, 'FinishedAt', finished_at)
		ORDER BY started_at) AS executions
	FROM intervals WHERE finished_at IS NOT NULL AND started_at < @end
	GROUP BY task_id
)
SELECT t.id, t.title, t.number, t.created_at, owner.id AS owner_id, owner.name AS owner_name,
	` + metricTaskLabelsSQL + `,
	(SELECT json_agg(json_build_object('At', e.created_at, 'State', e.data->>'toState',
		'Result', e.data->>'toResult') ORDER BY e.created_at, e.id)
	 FROM factory_work_order_events e
	 WHERE e.work_order_id = t.id AND e.type = @status AND e.created_at < @end) AS events,
	(SELECT note->>'headline'
	 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(t.status_note) = 'array' THEN t.status_note ELSE '[]'::jsonb END) note
	 WHERE @end >= NOW() AND (note->>'showOnlyWhenWaiting' IS DISTINCT FROM 'true' OR NOT EXISTS (
		SELECT 1 FROM factory_work_order_executions x WHERE x.work_order_id = t.id AND x.status = @running
	 ))
	 ORDER BY note->>'updatedAt' DESC LIMIT 1) AS waiting_for,
	work.executions
FROM tasks t LEFT JOIN work ON work.task_id = t.id
` + metricTaskOwnerSQL + `
`
