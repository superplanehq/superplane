package models

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type FactorySpendData struct {
	Tasks       []FactorySpendTask
	Usage       []FactorySpendUsage
	Runs        []FactorySpendRun
	Automations map[uuid.UUID]string
}

type FactorySpendTask struct {
	ID             uuid.UUID
	CreatedAt      time.Time
	ClosedAt       *time.Time
	ClosedGaps     []FactorySpendGap `gorm:"serializer:json"`
	Source         string
	Owners         []FactoryMetricOwner `gorm:"serializer:json"`
	OwnerAvatarURL string
	Labels         []string `gorm:"serializer:json"`
	OpeningMicros  int64
}

type FactoryMetricOwner struct {
	ID   uuid.UUID
	Name string
}

type FactorySpendGap struct {
	ClosedAt   time.Time
	ReopenedAt time.Time
}

type FactorySpendUsage struct {
	Date          string
	AutomationID  uuid.UUID
	TaskID        *uuid.UUID
	Model         string
	ModelMicros   int64
	ComputeMicros int64
}

type FactorySpendRun struct {
	ID           uuid.UUID
	FinishedAt   time.Time
	AutomationID uuid.UUID
	TaskID       *uuid.UUID
	Failed       bool
}

// LoadSpend reads [from, until) in UTC. Task balances before from let the
// report calculate lifetime cost without reading every historical charge.
func (f *Factory) LoadSpend(tx *gorm.DB, from, until time.Time, includeLabels bool) (*FactorySpendData, error) {
	args := f.metricArgs(from, until, includeLabels)

	data := &FactorySpendData{}
	if err := tx.Raw(factorySpendUsageSQL, args).Scan(&data.Usage).Error; err != nil {
		return nil, fmt.Errorf("read workspace charges: %w", err)
	}
	const runs = factoryMetricRunsSQL + " ORDER BY r.finished_at DESC, r.id DESC"
	if err := tx.Raw(runs, args).Scan(&data.Runs).Error; err != nil {
		return nil, fmt.Errorf("read workspace runs: %w", err)
	}
	args["linked"] = pq.Array(data.linkedTaskIDs())
	tasks, err := f.spendTasks(tx, args)
	if err != nil {
		return nil, fmt.Errorf("read workspace spend tasks: %w", err)
	}
	data.Tasks = tasks
	chargedAutomations := make(map[uuid.UUID]struct{})
	for _, usage := range data.Usage {
		if usage.AutomationID != uuid.Nil {
			chargedAutomations[usage.AutomationID] = struct{}{}
		}
	}
	data.Automations, err = f.metricAutomations(tx, from, slices.Collect(maps.Keys(chargedAutomations))...)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Runs and charges can arrive after a task closes. Filters still need its metadata.
func (data *FactorySpendData) linkedTaskIDs() []uuid.UUID {
	linked := make(map[uuid.UUID]struct{})
	for _, run := range data.Runs {
		if run.TaskID != nil {
			linked[*run.TaskID] = struct{}{}
		}
	}
	for _, usage := range data.Usage {
		if usage.TaskID != nil {
			linked[*usage.TaskID] = struct{}{}
		}
	}
	return slices.Collect(maps.Keys(linked))
}

func (f *Factory) metricArgs(from, until time.Time, includeLabels bool) map[string]any {
	return map[string]any{
		"organization": f.OrganizationID, "workspace": f.ID,
		"start": from.UTC(), "end": until.UTC(), "labels": includeLabels,
		"status": factory.EventTypeOrderStatusUpdated, "closed": FactoryWorkOrderStateClosed,
		"model": UsageKindModel, "compute": UsageKindCompute,
		"finished": CanvasRunStateFinished, "passed": CanvasRunResultPassed, "failed": CanvasRunResultFailed,
		"maxDepth":    maxFactoryExecutionRunAncestors - 1,
		"onTaskEvent": workOrderCreatedPayloadType,
	}
}

const metricAutomationNameSQL = `CASE WHEN w.deleted_at IS NULL THEN w.name
		ELSE regexp_replace(w.name, ' [(]deleted-[0-9]+[)]$', ' (deleted)') END`

func (f *Factory) metricAutomations(tx *gorm.DB, from time.Time, charged ...uuid.UUID) (map[uuid.UUID]string, error) {
	var automations []struct {
		ID   uuid.UUID
		Name string
	}
	// Keep names for deleted automations that still have charges in the period.
	err := tx.Table("workflows w").Select("id, "+metricAutomationNameSQL+" AS name").
		Where("organization_id = ? AND factory_id = ?", f.OrganizationID, f.ID).
		Where("deleted_at IS NULL OR deleted_at >= ? OR id = ANY(CAST(? AS uuid[]))", from.UTC(), pq.Array(charged)).
		Scan(&automations).Error
	if err != nil {
		return nil, fmt.Errorf("read workspace automations: %w", err)
	}
	names := make(map[uuid.UUID]string, len(automations))
	for _, automation := range automations {
		names[automation.ID] = automation.Name
	}
	return names, nil
}

// Aggregate before joining task metadata. Tasks can have multiple labels
// and assignees. A missing run must not remove a charge from the total.
// Only unmatched children need the nearest workspace ancestor, as in resolveUsageScope.
// Older charges can still resolve to a dispatch step after run retention.
const factorySpendUsageSQL = `
SELECT to_char(scope.occurred_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS date,
	COALESCE(scope.metric_automation_id, ` + spendUsageAutomationSQL + `) AS automation_id,
	` + spendUsageTaskSQL + ` AS task_id,
	CASE WHEN scope.usage_kind = @model THEN scope.model ELSE '' END AS model,
	SUM(CASE WHEN scope.usage_kind = @model THEN scope.cost_micros ELSE 0 END) AS model_micros,
	SUM(CASE WHEN scope.usage_kind = @compute THEN scope.cost_micros ELSE 0 END) AS compute_micros
FROM workspace_usage_events scope
LEFT JOIN workflow_runs r ON r.id = scope.canvas_run_id
WHERE scope.organization_id = @organization AND scope.factory_id = @workspace
	AND scope.occurred_at >= @start AND scope.occurred_at < @end
GROUP BY 1, 2, 3, 4
`

const spendUsageAutomationSQL = `COALESCE((
		SELECT w.id FROM workflows w WHERE w.id = r.workflow_id
			AND w.organization_id = scope.organization_id AND w.factory_id = scope.factory_id
	), CASE WHEN r.parent_run_id IS NOT NULL THEN (
		WITH RECURSIVE ancestors AS (
			SELECT p.workflow_id, p.parent_run_id, 1 AS depth
			FROM workflow_runs p WHERE p.id = r.parent_run_id
			UNION ALL
			SELECT p.workflow_id, p.parent_run_id, a.depth + 1
			FROM ancestors a JOIN workflow_runs p ON p.id = a.parent_run_id
			WHERE a.depth < @maxDepth
		)
		SELECT parent.id FROM ancestors a JOIN workflows parent ON parent.id = a.workflow_id
		WHERE parent.organization_id = scope.organization_id AND parent.factory_id = scope.factory_id
		ORDER BY a.depth LIMIT 1
	) END, (
		SELECT CASE WHEN pg_input_is_valid(step.app_id, 'uuid') THEN step.app_id::uuid END
		FROM factory_work_order_executions x
		JOIN factory_work_order_line_dispatches d ON d.id = x.line_dispatch_id
			AND d.organization_id = x.organization_id AND d.factory_id = x.factory_id
		CROSS JOIN LATERAL (SELECT d.steps->x.step_index->>'app_id' AS app_id) step
		WHERE x.id = scope.work_order_execution_id AND x.step_index >= 0
			AND x.organization_id = scope.organization_id AND x.factory_id = scope.factory_id
	))`

const workOrderAttachmentFromSQL = `
	FROM factory_work_order_attached_runs a
	JOIN factory_work_orders o ON o.id = a.work_order_id
`

const firstWorkOrderAttachmentSQL = "a.created_at, a.work_order_id"

const spendUsageTaskSQL = `COALESCE(scope.work_order_id, scope.metric_task_id, ` + spendRunTaskSQL + `)`

const spendRunTaskSQL = `COALESCE((
	SELECT a.work_order_id ` + workOrderAttachmentFromSQL + `
	WHERE a.run_id = r.id AND o.organization_id = scope.organization_id AND o.factory_id = scope.factory_id
	ORDER BY ` + firstWorkOrderAttachmentSQL + ` LIMIT 1
), CASE WHEN r.parent_run_id IS NOT NULL THEN (` + metricAncestorTaskSQL + `) END)
`

const metricAttachmentCandidatesSQL = `
	SELECT DISTINCT ON (a.run_id) a.run_id, a.work_order_id
	` + workOrderAttachmentFromSQL + `
	WHERE o.organization_id = @organization AND o.factory_id = @workspace
`

const metricAttachmentOrderSQL = " ORDER BY a.run_id, " + firstWorkOrderAttachmentSQL + " "

// All three reports count only passed and failed runs. Spend reads charges
// separately because cancelled runs can also incur costs. Attribute each run
// once to its initiating task, or the first task it created or attached to.
const factoryMetricRunsSQL = factoryMetricFinishedRunsSQL + factoryMetricRunAttributionSQL

const factoryMetricFinishedRunsSQL = `
WITH finished AS (
	SELECT r.id, r.parent_run_id, r.created_at, r.finished_at, r.workflow_id, r.node_id, r.version_id, r.result,
		r.factory_context->>'workOrderId' AS task
	FROM workflows w
	JOIN workflow_runs r ON r.workflow_id = w.id
	WHERE w.organization_id = @organization AND w.factory_id = @workspace
		AND r.state = @finished AND r.result IN (@passed, @failed)
		AND r.finished_at >= @start AND r.finished_at < @end
`

const factoryMetricRunAttributionSQL = `
), executions AS (
	SELECT DISTINCT ON (x.run_id) x.run_id, x.work_order_id, x.failure_reason
	FROM factory_work_order_executions x
	JOIN finished r ON r.id = x.run_id
	WHERE x.organization_id = @organization AND x.factory_id = @workspace
	ORDER BY x.run_id, x.created_at, x.id
), charged AS (
	SELECT DISTINCT ON (e.canvas_run_id) e.canvas_run_id, e.work_order_id
	FROM workspace_usage_events e
	JOIN finished r ON r.id = e.canvas_run_id
	WHERE e.organization_id = @organization AND e.factory_id = @workspace AND e.work_order_id IS NOT NULL
		AND e.occurred_at >= @start AND e.occurred_at < @end
	ORDER BY e.canvas_run_id, e.occurred_at, e.id
), pull_request_tasks AS (
	SELECT DISTINCT ON (p.run_id) p.run_id, pr.work_order_id
	FROM factory_pull_request_runs p
	JOIN finished r ON r.id = p.run_id
	JOIN factory_pull_requests pr ON pr.id = p.pull_request_id
	WHERE pr.organization_id = @organization AND pr.factory_id = @workspace
	ORDER BY p.run_id, p.created_at, p.pull_request_id
), attached_tasks AS (` + metricAttachmentCandidatesSQL + `
	AND a.run_id IN (SELECT id FROM finished)
	` + metricAttachmentOrderSQL + `)
SELECT r.id, r.finished_at, r.workflow_id AS automation_id, r.result = @failed AS failed,
	r.created_at AS started_at, r.version_id, r.result, x.failure_reason,
	COALESCE(
		x.work_order_id, initiating.id, c.work_order_id, pr.work_order_id, ref.work_order_id,
		(SELECT o.id FROM factory_work_orders o
		 WHERE o.source_run_id = r.id AND o.factory_id = @workspace AND o.organization_id = @organization
		 ORDER BY o.created_at, o.id LIMIT 1),
		attached.work_order_id,
		CASE WHEN r.parent_run_id IS NOT NULL THEN (` + metricAncestorTaskSQL + `) END,
		(` + metricOnTaskRootEventSQL + `)
	) AS task_id
FROM finished r
CROSS JOIN (SELECT CAST(@organization AS uuid) AS organization_id, CAST(@workspace AS uuid) AS factory_id) scope
LEFT JOIN executions x ON x.run_id = r.id
LEFT JOIN factory_work_orders initiating ON initiating.id = CASE WHEN pg_input_is_valid(r.task, 'uuid') THEN r.task::uuid END
	AND initiating.organization_id = scope.organization_id AND initiating.factory_id = scope.factory_id
LEFT JOIN charged c ON c.canvas_run_id = r.id
LEFT JOIN pull_request_tasks pr ON pr.run_id = r.id
LEFT JOIN factory_work_order_refinement_runs ref ON ref.run_id = r.id
LEFT JOIN attached_tasks attached ON attached.run_id = r.id
`

const metricOnTaskRootEventSQL = `
SELECT t.id
FROM workflow_events e
CROSS JOIN LATERAL (SELECT e.data#>>'{data,workOrder,id}' AS task_id) payload
JOIN factory_work_orders t ON t.id = CASE WHEN pg_input_is_valid(payload.task_id, 'uuid') THEN payload.task_id::uuid END
	AND t.organization_id = @organization AND t.factory_id = @workspace AND t.created_at < @end
WHERE e.run_id = r.id AND e.workflow_id = r.workflow_id AND e.node_id = r.node_id
	AND e.execution_id IS NULL AND e.data->>'type' = @onTaskEvent
ORDER BY e.created_at, e.id LIMIT 1
`

// Resolve child runs before task filters and pagination. Keep the inspector's
// task links ahead of waiting-run attachments, then prefer the nearest ancestor.
const metricAncestorTaskSQL = `
WITH RECURSIVE ancestors AS (
	SELECT p.id, p.parent_run_id, p.factory_context->>'workOrderId' AS task, 1 AS depth
	FROM workflow_runs p WHERE p.id = r.parent_run_id
	UNION ALL
	SELECT p.id, p.parent_run_id, p.factory_context->>'workOrderId', a.depth + 1
	FROM ancestors a JOIN workflow_runs p ON p.id = a.parent_run_id
	WHERE a.depth < @maxDepth
)
SELECT o.id
FROM ancestors ancestor
JOIN LATERAL (
	SELECT x.work_order_id, 1 AS priority FROM factory_work_order_executions x WHERE x.run_id = ancestor.id
	UNION ALL
	SELECT CASE WHEN pg_input_is_valid(ancestor.task, 'uuid') THEN ancestor.task::uuid END, 2
	UNION ALL
	SELECT pr.work_order_id, 3 FROM factory_pull_request_runs p
	JOIN factory_pull_requests pr ON pr.id = p.pull_request_id WHERE p.run_id = ancestor.id
	UNION ALL
	SELECT t.id, 4 FROM factory_work_orders t WHERE t.source_run_id = ancestor.id
	UNION ALL
	SELECT ref.work_order_id, 5 FROM factory_work_order_refinement_runs ref WHERE ref.run_id = ancestor.id
	UNION ALL
	SELECT s.draft_work_order_id, 5 FROM factory_planning_sessions s WHERE s.canvas_run_id = ancestor.id
	UNION ALL (
		SELECT a.work_order_id, 6 ` + workOrderAttachmentFromSQL + `
		WHERE a.run_id = ancestor.id AND o.organization_id = scope.organization_id AND o.factory_id = scope.factory_id
		ORDER BY ` + firstWorkOrderAttachmentSQL + ` LIMIT 1
	)
) link ON TRUE
JOIN factory_work_orders o ON o.id = link.work_order_id
WHERE o.organization_id = scope.organization_id AND o.factory_id = scope.factory_id
ORDER BY link.priority, ancestor.depth, o.created_at, o.id LIMIT 1
`

type metricTaskSource struct {
	OriginURL     string
	Intake        string
	Automation    string
	MCPClientName string
}

func (f *Factory) spendTasks(tx *gorm.DB, args map[string]any) ([]FactorySpendTask, error) {
	var rows []struct {
		FactorySpendTask `gorm:"embedded"`
		Origin           metricTaskSource `gorm:"embedded"`
	}
	if err := tx.Raw(factorySpendTasksSQL, args).Scan(&rows).Error; err != nil {
		return nil, err
	}
	owners := make(map[uuid.UUID]struct{})
	for _, row := range rows {
		if len(row.Owners) > 0 {
			owners[row.Owners[0].ID] = struct{}{}
		}
	}
	avatars, err := FindUserAvatarURLsInOrganization(tx, f.OrganizationID, slices.Collect(maps.Keys(owners)))
	if err != nil {
		return nil, err
	}
	tasks := make([]FactorySpendTask, len(rows))
	for i, row := range rows {
		tasks[i] = row.FactorySpendTask
		tasks[i].Source = row.Origin.sourceName()
		if len(row.Owners) > 0 {
			tasks[i].OwnerAvatarURL = avatars[row.Owners[0].ID]
		}
	}
	return tasks, nil
}

const metricTaskLabelsSQL = `
	CASE WHEN @labels AND t.labels_revision > 0 THEN (
		SELECT json_agg(l.name ORDER BY l.normalized_name)
		FROM factory_work_order_labels m
		JOIN factory_task_labels l ON l.id = m.label_id AND l.factory_id = m.factory_id
		WHERE m.work_order_id = t.id AND m.factory_id = @workspace
	) END AS labels`

const metricTaskAssigneesFromSQL = `
	FROM factory_work_order_assignees a
	JOIN users u ON u.id = a.user_id AND u.organization_id = @organization`

const metricTaskAssigneesWhereSQL = ` WHERE a.work_order_id = t.id`

const metricTaskOwnersSQL = `(
	SELECT json_agg(json_build_object('ID', u.id, 'Name',
		CASE WHEN account.deleted_at IS NOT NULL THEN COALESCE(NULLIF(btrim(u.name), ''), 'Unknown member') || ' (deleted user)'
			WHEN u.deleted_at IS NOT NULL THEN COALESCE(NULLIF(btrim(u.name), ''), 'Unknown member') || ' (former member)'
			ELSE COALESCE(NULLIF(u.name, ''), u.email) END)
		ORDER BY a.created_at, a.user_id)
	` + metricTaskAssigneesFromSQL + `
	LEFT JOIN accounts account ON account.id = u.account_id
	` + metricTaskAssigneesWhereSQL + `
) AS owners`

const metricTaskFieldsSQL = `
	t.id, t.created_at, t.origin_url, t.mcp_client_name,
	COALESCE(NULLIF(source.app_name, ''), NULLIF(` + metricAutomationNameSQL + `, ''),
		'Automation ' || source.app_id::text) AS automation,
	COALESCE(NULLIF(source.intake_source, ''), i.source) AS intake,
	` + metricTaskOwnersSQL + `, ` + metricTaskLabelsSQL

const metricTaskJoinsSQL = `
LEFT JOIN workflow_runs r ON r.id = t.source_run_id
LEFT JOIN LATERAL (
	SELECT e.data#>>'{app,name}' AS app_name, e.data#>>'{app,intakeSource}' AS intake_source,
		CASE WHEN pg_input_is_valid(e.data#>>'{app,id}', 'uuid') THEN (e.data#>>'{app,id}')::uuid END AS app_id
	FROM factory_work_order_events e
	WHERE e.work_order_id = t.id AND e.type = @status AND e.data->>'fromState' = '' AND e.data->>'toState' = 'draft'
	ORDER BY e.created_at, e.id LIMIT 1
) source ON TRUE
LEFT JOIN workflows w ON w.id = COALESCE(r.workflow_id, source.app_id)
	AND w.factory_id = @workspace AND w.organization_id = @organization
LEFT JOIN factory_intakes i ON i.canvas_id = w.id AND i.factory_id = @workspace AND i.organization_id = @organization
`

// Read the last transition as of the cutoff. A later edit of a closed
// task must not extend its lifetime.
const factorySpendTasksSQL = `
WITH tasks AS (
	SELECT o.id, o.created_at, o.source_run_id, o.origin_url, o.mcp_client_name, o.labels_revision,
		linked.id IS NOT NULL AS linked,
		CASE WHEN status.events = 0 AND o.state = @closed AND o.updated_at < @end THEN o.updated_at
			ELSE status.closed_at
		END AS closed_at, status.closed_gaps
	FROM factory_work_orders o
	LEFT JOIN unnest(CAST(@linked AS uuid[])) AS linked(id) ON linked.id = o.id
	LEFT JOIN LATERAL (
		SELECT COUNT(*) AS events,
			MAX(created_at) FILTER (WHERE state = @closed AND next_at IS NULL) AS closed_at,
			json_agg(json_build_object('ClosedAt', created_at, 'ReopenedAt', next_at) ORDER BY created_at, id)
				FILTER (WHERE state = @closed AND next_at >= @start) AS closed_gaps
		FROM (
			SELECT e.id, e.created_at, e.data->>'toState' AS state,
				LEAD(e.created_at) OVER (ORDER BY e.created_at, e.id) AS next_at
			FROM factory_work_order_events e
			WHERE e.work_order_id = o.id AND e.type = @status AND e.created_at < @end
		) transitions
	) status ON TRUE
	WHERE o.organization_id = @organization AND o.factory_id = @workspace
		AND (linked.id IS NOT NULL OR (o.created_at < @end AND (o.state <> @closed OR o.updated_at >= @start)))
)
SELECT ` + metricTaskFieldsSQL + `, t.closed_at, t.closed_gaps,
	COALESCE((
		SELECT SUM(e.cost_micros) FROM workspace_usage_events e
		WHERE e.work_order_id = t.id AND e.organization_id = @organization
			AND e.factory_id = @workspace AND e.occurred_at < @start
	), 0) + COALESCE(attached_cost.cost_micros, 0) AS opening_micros
FROM tasks t
LEFT JOIN (
	SELECT ` + spendUsageTaskSQL + ` AS task_id, SUM(scope.cost_micros) AS cost_micros
	FROM workspace_usage_events scope
	LEFT JOIN workflow_runs r ON r.id = scope.canvas_run_id
	WHERE scope.organization_id = @organization AND scope.factory_id = @workspace
		AND scope.occurred_at < @start AND scope.work_order_id IS NULL
	GROUP BY 1
) attached_cost ON attached_cost.task_id = t.id
` + metricTaskJoinsSQL + `
WHERE t.linked OR (t.created_at < @end AND (t.closed_at IS NULL OR t.closed_at >= @start))
`

var spendIntakeNames = map[string]string{
	FactoryIntakeSourceGitHubIssues:       "GitHub issues",
	FactoryIntakeSourceDependabotAlerts:   "Dependabot alerts",
	FactoryIntakeSourceJiraIssues:         "Jira issues",
	FactoryIntakeSourceSentryExceptions:   "Sentry exceptions",
	FactoryIntakeSourcePagerDutyIncidents: "PagerDuty incidents",
	FactoryIntakeSourceDatadog:            "Datadog errors",
	FactoryIntakeSourceLinearIssues:       "Linear",
	FactoryIntakeSourceWebhook:            "Webhook",
	FactoryIntakeSourceSlackMentions:      "Slack",
}

func (row metricTaskSource) sourceName() string {
	if origin, err := url.Parse(row.OriginURL); err == nil && origin.Host != "" {
		host := strings.ToLower(origin.Hostname())
		switch {
		case isGitHubWebHostname(host):
			return metricGitHubTaskSource(origin.Path)
		case bitbucketPullRequestURLPattern.MatchString(row.OriginURL) || host == "bitbucket.org":
			return "Bitbucket pull requests"
		case host == "linear.app" || strings.HasSuffix(host, ".linear.app"):
			return "Linear"
		case strings.HasSuffix(host, ".atlassian.net") || strings.HasSuffix(host, ".jira.com"):
			return "Jira issues"
		case host == "sentry.io" || strings.HasSuffix(host, ".sentry.io"):
			return "Sentry exceptions"
		case strings.HasSuffix(host, ".slack.com"):
			return "Slack"
		case strings.HasSuffix(host, ".pagerduty.com"):
			return "PagerDuty incidents"
		case strings.Contains(host, "datadog") || strings.HasSuffix(host, ".ddog-gov.com"):
			return "Datadog errors"
		}
	}
	if name := spendIntakeNames[row.Intake]; name != "" {
		return name
	}
	if row.Automation != "" {
		return row.Automation
	}
	if row.MCPClientName != "" {
		return row.MCPClientName
	}
	if row.OriginURL != "" {
		return "Imported"
	}
	return "Created manually"
}

func metricGitHubTaskSource(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 4 && parts[0] != "" && parts[1] != "" {
		if parts[2] == "security" && parts[3] == "dependabot" {
			return "Dependabot alerts"
		}
		if number, err := strconv.Atoi(parts[3]); strings.EqualFold(parts[2], "pull") && err == nil && number > 0 {
			return "GitHub pull requests"
		}
	}
	return "GitHub issues"
}
