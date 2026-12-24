package models

import (
	"fmt"
	"maps"
	"slices"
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
	ID        uuid.UUID
	Number    int64
	Key       string
	Title     string
	OwnerID   *uuid.UUID
	OwnerName string
	Labels    []string `gorm:"serializer:json"`
	CreatedAt time.Time
	Archived  bool
	Events    []FactoryHealthEvent `gorm:"serializer:json"`
}

type FactoryHealthEvent struct {
	At     time.Time
	State  string
	Result string
}

type FactoryHealthRun struct {
	ID           uuid.UUID
	ParentRunID  *uuid.UUID
	FinishedAt   time.Time
	AutomationID uuid.UUID
	TaskID       *uuid.UUID
	Failed       bool
	Failure      string
	CostMicros   int64
}

// LoadHealth reads runs finished in [from, until) and task states for both periods.
func (f *Factory) LoadHealth(tx *gorm.DB, from, until time.Time, includeLabels bool) (*FactoryHealthData, error) {
	args := f.metricArgs(from, until, includeLabels)
	args["nodeFailed"] = CanvasNodeExecutionResultFailed

	data := &FactoryHealthData{}
	if err := tx.Raw(factoryHealthRunsSQL, args).Scan(&data.Runs).Error; err != nil {
		return nil, fmt.Errorf("read workspace health runs: %w", err)
	}
	var children []FactorySpendRun
	for _, run := range data.Runs {
		if run.TaskID == nil && run.ParentRunID != nil {
			children = append(children, FactorySpendRun{ID: run.ID, ParentRunID: run.ParentRunID})
		}
	}
	if err := f.linkMetricRunTasks(tx, children); err != nil {
		return nil, fmt.Errorf("link workspace health runs to tasks: %w", err)
	}
	inherited := make(map[uuid.UUID]*uuid.UUID, len(children))
	for _, run := range children {
		inherited[run.ID] = run.TaskID
	}
	// Runs can finish after their task closed. Keep its filter metadata.
	linked := make(map[uuid.UUID]struct{})
	for i := range data.Runs {
		run := &data.Runs[i]
		if run.TaskID == nil {
			run.TaskID = inherited[run.ID]
		}
		if run.TaskID != nil {
			linked[*run.TaskID] = struct{}{}
		}
	}
	args["linked"] = pq.Array(slices.Collect(maps.Keys(linked)))
	args["archived"] = FactoryWorkOrderResultArchived
	args["legacyArchive"] = FactoryWorkOrderResultRejected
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
WITH RECURSIVE runs AS (` + factoryMetricRunsSQL + `),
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
SELECT r.id, r.parent_run_id, r.finished_at, r.automation_id, r.task_id, r.failed, COALESCE(c.cost_micros, 0) AS cost_micros,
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

// The last status before the comparison period gives the initial state.
// Keep later transitions so each cutoff can resolve its own state and result.
const factoryHealthTasksSQL = `
SELECT t.id, t.title, t.number, t.created_at, owner.id AS owner_id, owner.name AS owner_name,
	t.state = @closed AND t.result IN (@archived, @legacyArchive) AS archived,
	` + metricTaskLabelsSQL + `,
	(SELECT json_agg(json_build_object('At', e.created_at, 'State', e.data->>'toState',
		'Result', e.data->>'toResult') ORDER BY e.created_at, e.id)
	 FROM (
		(SELECT id, created_at, data FROM factory_work_order_events
		 WHERE work_order_id = t.id AND type = @status AND created_at < @start
		 ORDER BY created_at DESC, id DESC LIMIT 1)
		UNION ALL
		SELECT id, created_at, data FROM factory_work_order_events
		WHERE work_order_id = t.id AND type = @status AND created_at >= @start AND created_at < @end
	 ) e) AS events
FROM factory_work_orders t
` + metricTaskOwnerSQL + `
WHERE t.organization_id = @organization AND t.factory_id = @workspace AND t.created_at < @end
	AND (t.state <> @closed OR t.updated_at >= @start OR t.id = ANY(CAST(@linked AS uuid[])))
`
