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
	Owners    []FactoryMetricOwner `gorm:"serializer:json"`
	Labels    []string             `gorm:"serializer:json"`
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
	ID            uuid.UUID
	FinishedAt    time.Time
	AutomationID  uuid.UUID
	TaskID        *uuid.UUID
	Failed        bool
	Failure       string
	FailureNodeID string
	CostMicros    int64
}

type FactoryHealthFailure struct {
	FactoryHealthRun `gorm:"embedded"`
	TaskKey          string
	AutomationName   string
}

type FactoryHealthFailureFilter struct {
	Labels        []string
	OwnerIDs      []string
	AutomationIDs []string
	Now           time.Time
	FinishedOn    *time.Time
	BeforeTime    time.Time
	BeforeID      uuid.UUID
	Limit         int
}

// LoadHealth reads runs finished in [from, until) and task states for both periods.
func (f *Factory) LoadHealth(tx *gorm.DB, from, until time.Time, includeLabels bool) (*FactoryHealthData, error) {
	args := f.metricArgs(from, until, includeLabels)
	args["nodeFailed"] = CanvasNodeExecutionResultFailed

	data := &FactoryHealthData{}
	if err := tx.Raw(factoryHealthRunsSQL, args).Scan(&data.Runs).Error; err != nil {
		return nil, fmt.Errorf("read workspace health runs: %w", err)
	}
	// Runs can finish after their task closed. Keep its filter metadata.
	linked := make(map[uuid.UUID]struct{})
	for _, run := range data.Runs {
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

// ListHealthFailures returns the next page of failed runs, newest first.
// Resolve charges and task links over the same interval as the full report.
func (f *Factory) ListHealthFailures(tx *gorm.DB, from, until time.Time, filters FactoryHealthFailureFilter) ([]FactoryHealthFailure, error) {
	args := f.metricArgs(from.Add(-until.Sub(from)), until, len(filters.Labels) > 0)
	args["nodeFailed"] = CanvasNodeExecutionResultFailed
	// Narrow only the run finish times. An earlier charge can be the only link to a task.
	args["runFrom"] = from.UTC()
	args["runUntil"] = filters.Now.UTC()
	if filters.FinishedOn != nil {
		day := filters.FinishedOn.UTC()
		args["runFrom"] = day
		if next := day.AddDate(0, 0, 1); next.Before(filters.Now) {
			args["runUntil"] = next
		}
	}
	args["automations"] = pq.Array(filters.AutomationIDs)
	args["owners"] = pq.Array(filters.OwnerIDs)
	args["selectedLabels"] = pq.Array(filters.Labels)
	args["beforeTime"] = filters.BeforeTime.UTC()
	args["beforeID"] = filters.BeforeID
	args["limit"] = filters.Limit

	query := `
	SELECT p.*, t.number AS task_number, COALESCE(NULLIF(` + metricAutomationNameSQL + `, ''), 'Unknown automation') AS automation_name
	FROM (WITH RECURSIVE runs AS (` + filters.pageRunsSQL() + `),` + factoryHealthRunDetailsSQL + `) p
	LEFT JOIN factory_work_orders t ON t.id = p.task_id AND t.organization_id = @organization
		AND t.factory_id = @workspace AND t.created_at < @end
	LEFT JOIN workflows w ON w.id = p.automation_id AND w.organization_id = @organization
		AND w.factory_id = @workspace AND (w.deleted_at IS NULL OR w.deleted_at >= @start)
	ORDER BY p.finished_at DESC, p.id DESC`
	var rows []struct {
		FactoryHealthFailure `gorm:"embedded"`
		TaskNumber           *int64
	}
	if err := tx.Raw(query, args).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read workspace failed runs: %w", err)
	}
	failures := make([]FactoryHealthFailure, len(rows))
	for i, row := range rows {
		failures[i] = row.FactoryHealthFailure
		if row.TaskNumber != nil {
			failures[i].TaskKey = f.WorkOrderKey(*row.TaskNumber)
		}
	}
	return failures, nil
}

func (filters FactoryHealthFailureFilter) pageRunsSQL() string {
	const page = " ORDER BY r.finished_at DESC, r.id DESC LIMIT @limit "
	query := factoryMetricFinishedRunsSQL + `
		AND r.result = @failed AND r.finished_at >= @runFrom AND r.finished_at < @runUntil`
	if !filters.BeforeTime.IsZero() {
		query += " AND (r.finished_at, r.id) < (@beforeTime, @beforeID)"
	}
	if len(filters.AutomationIDs) > 0 {
		query += " AND r.workflow_id::text = ANY(CAST(@automations AS text[]))"
	}
	// Without task filters, limit the page before resolving run attribution.
	if len(filters.OwnerIDs) == 0 && len(filters.Labels) == 0 {
		return query + page + factoryMetricRunAttributionSQL
	}
	query = `SELECT r.* FROM (` + query + factoryMetricRunAttributionSQL + `) r
		JOIN factory_work_orders t ON t.id = r.task_id AND t.organization_id = @organization
			AND t.factory_id = @workspace AND t.created_at < @end`
	if len(filters.Labels) > 0 {
		query += ` AND t.labels_revision > 0 AND EXISTS (
			SELECT 1 FROM factory_work_order_labels m
			JOIN factory_task_labels l ON l.id = m.label_id AND l.factory_id = m.factory_id
			WHERE m.work_order_id = t.id AND m.factory_id = @workspace
				AND l.name = ANY(CAST(@selectedLabels AS text[]))
		)`
	}
	if len(filters.OwnerIDs) > 0 {
		query += ` WHERE (
			SELECT COALESCE(bool_or(u.id::text = ANY(CAST(@owners AS text[]))), 'unassigned' = ANY(CAST(@owners AS text[])))
			` + metricTaskAssigneesFromSQL + metricTaskAssigneesWhereSQL + `
		)`
	}
	return query + page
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

const factoryHealthRunsSQL = `
WITH RECURSIVE runs AS (` + factoryMetricRunsSQL + `),` + factoryHealthRunDetailsSQL + `
ORDER BY r.finished_at DESC, r.id DESC
`

// A line charge belongs to its nearest failed workspace run up to the line run.
// Only the final join to runs limits owners to the requested dates and page.
const factoryHealthRunDetailsSQL = `
direct_runs AS (
	SELECT id, id AS root_id, 0 AS depth FROM runs
	UNION ALL
	SELECT c.id, r.root_id, r.depth + 1
	FROM direct_runs r JOIN workflow_runs c ON c.parent_run_id = r.id
	JOIN workflows w ON w.id = c.workflow_id
	WHERE r.depth < @maxDepth AND w.factory_id IS NULL AND w.organization_id = @organization
), failure_descendants AS (
	SELECT id, 0 AS depth FROM runs WHERE failed
	UNION
	SELECT c.id, r.depth + 1
	FROM failure_descendants r JOIN workflow_runs c ON c.parent_run_id = r.id
	JOIN workflows w ON w.id = c.workflow_id
	WHERE r.depth < @maxDepth AND w.organization_id = @organization
		AND (w.factory_id = @workspace OR w.factory_id IS NULL)
), workspace_charges AS (
	-- A run can start before the period. Bound the ledger scan by the
	-- earliest start on this page, then check each owner in costs.
	SELECT id, canvas_run_id, work_order_execution_id, occurred_at, cost_micros
	FROM workspace_usage_events
	WHERE organization_id = @organization AND factory_id = @workspace AND occurred_at < @end
		AND occurred_at >= LEAST(@start, (SELECT MIN(started_at) AT TIME ZONE 'UTC' FROM runs))
), line_charge_candidates AS (
	SELECT e.id, e.canvas_run_id, x.run_id AS line_run_id, e.occurred_at, e.cost_micros
	FROM runs r JOIN factory_work_order_executions x ON x.run_id = r.id
	JOIN workspace_charges e ON e.work_order_execution_id = x.id
	WHERE x.organization_id = @organization AND x.factory_id = @workspace
	UNION
	SELECT e.id, e.canvas_run_id, x.run_id, e.occurred_at, e.cost_micros
	FROM failure_descendants r JOIN workspace_charges e ON e.canvas_run_id = r.id
	LEFT JOIN factory_work_order_executions x ON x.id = e.work_order_execution_id
	WHERE e.work_order_execution_id IS NOT NULL
		AND (x.id IS NULL OR (x.organization_id = @organization AND x.factory_id = @workspace))
), charges AS (
	SELECT COALESCE(failure.id, e.line_run_id) AS root_id, e.occurred_at, e.cost_micros
	FROM line_charge_candidates e LEFT JOIN LATERAL (` + factoryHealthChargeFailureSQL + `) failure ON TRUE
	UNION ALL
	SELECT r.root_id, e.occurred_at, e.cost_micros
	FROM direct_runs r JOIN workspace_charges e ON e.canvas_run_id = r.id
	WHERE e.work_order_execution_id IS NULL
), costs AS (
	SELECT root_id, SUM(cost_micros) AS cost_micros
	FROM charges JOIN runs billed ON billed.id = root_id
	WHERE occurred_at >= LEAST(@start, billed.started_at AT TIME ZONE 'UTC')
	GROUP BY root_id
)
SELECT r.id, r.finished_at, r.automation_id, r.task_id, r.failed, COALESCE(c.cost_micros, 0) AS cost_micros,
	CASE WHEN r.failed THEN COALESCE(
		billing.reason,
		node.name || ' failed',
		(` + factoryHealthFailureEventSQL + `),
		'Run failed'
	) END AS failure,
	node.node_id AS failure_node_id
FROM runs r LEFT JOIN costs c ON c.root_id = r.id
CROSS JOIN LATERAL (
	SELECT CASE r.failure_reason
		WHEN 'no_hosted_credit' THEN 'No hosted credits'
		WHEN 'hosted_subscription_required' THEN 'Hosted subscription required'
		WHEN 'payment_past_due' THEN 'Payment past due'
		WHEN 'subscription_paused' THEN 'Subscription paused'
		WHEN 'workspace_budget_empty' THEN 'Workspace budget exhausted'
	END AS reason
) billing
LEFT JOIN LATERAL (
	SELECT x.node_id, n.value->>'name' AS name
	FROM workflow_versions v
	CROSS JOIN LATERAL jsonb_array_elements(v.nodes) AS n(value)
	JOIN workflow_node_executions x ON x.run_id = r.id AND x.workflow_id = v.workflow_id
		AND x.node_id = n.value->>'id' AND x.result = @nodeFailed
	WHERE r.failed AND billing.reason IS NULL AND v.id = r.version_id AND v.workflow_id = r.automation_id
		AND NULLIF(n.value->>'name', '') IS NOT NULL
	ORDER BY x.updated_at DESC, x.id LIMIT 1
) node ON TRUE
`

const factoryHealthChargeFailureSQL = `
WITH RECURSIVE ancestors AS (
	SELECT r.id, r.parent_run_id, w.factory_id, r.state, r.result, 0 AS depth
	FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
	WHERE r.id = e.canvas_run_id AND w.organization_id = @organization
		AND (w.factory_id = @workspace OR w.factory_id IS NULL)
	UNION ALL
	SELECT r.id, r.parent_run_id, w.factory_id, r.state, r.result, a.depth + 1
	FROM ancestors a JOIN workflow_runs r ON r.id = a.parent_run_id
	JOIN workflows w ON w.id = r.workflow_id
	WHERE a.id IS DISTINCT FROM e.line_run_id AND a.depth < @maxDepth AND w.organization_id = @organization
		AND (w.factory_id = @workspace OR w.factory_id IS NULL)
)
SELECT id FROM ancestors
WHERE factory_id = @workspace AND state = @finished AND result = @failed
ORDER BY depth LIMIT 1
`

// Health and Velocity need the state at the comparison period boundary
// and every transition through the end of the selected period.
const metricStatusWindowSQL = `
		(SELECT id, created_at, data FROM factory_work_order_events
		 WHERE work_order_id = t.id AND type = @status AND created_at < @start
		 ORDER BY created_at DESC, id DESC LIMIT 1)
		UNION ALL
		SELECT id, created_at, data FROM factory_work_order_events
		WHERE work_order_id = t.id AND type = @status AND created_at >= @start AND created_at < @end`

const factoryHealthTasksSQL = `
SELECT t.id, t.title, t.number, t.created_at, ` + metricTaskOwnersSQL + `,
	t.state = @closed AND t.result IN (@archived, @legacyArchive) AS archived,
	` + metricTaskLabelsSQL + `,
	(SELECT json_agg(json_build_object('At', e.created_at, 'State', e.data->>'toState',
		'Result', e.data->>'toResult') ORDER BY e.created_at, e.id)
	 FROM (` + metricStatusWindowSQL + `) e) AS events
FROM factory_work_orders t
WHERE t.organization_id = @organization AND t.factory_id = @workspace AND t.created_at < @end
	AND (t.state <> @closed OR t.updated_at >= @start OR t.id = ANY(CAST(@linked AS uuid[])))
`
