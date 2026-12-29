package models

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type FactoryMetricVelocityData struct {
	Tasks        []FactoryMetricVelocityTask
	Runs         []FactorySpendRun
	PullRequests []FactoryMetricVelocityPR
	PRActivity   *FactoryMetricPRActivity
	Automations  map[uuid.UUID]string
}

type FactoryMetricVelocityTask struct {
	ID             uuid.UUID
	CreatedAt      time.Time
	State          string
	Result         string
	Owners         []FactoryMetricOwner `gorm:"serializer:json"`
	OwnerAvatarURL string
	Source         string
	Labels         []string                     `gorm:"serializer:json"`
	Events         []FactoryMetricVelocityEvent `gorm:"serializer:json"`
}

type FactoryMetricVelocityEvent struct {
	At     time.Time
	State  string
	Result string
}

type FactoryMetricVelocityPR struct {
	ID       uuid.UUID
	TaskID   uuid.UUID
	Imported bool
	// CreatedAt is when the workspace linked the PR.
	CreatedAt   time.Time
	MergedAt    *time.Time
	ClosedAtEnd bool
	Closures    []time.Time `gorm:"serializer:json"`
}

// LoadMetricVelocity reads activity in [from, until) and the earlier task
// history needed to measure cycle times and identify reopened tasks.
func (f *Factory) LoadMetricVelocity(tx *gorm.DB, from, until time.Time, includeLabels bool) (*FactoryMetricVelocityData, error) {
	args := f.metricArgs(from, until, includeLabels)
	args["open"] = FactoryWorkOrderStateOpen
	args["prAdded"] = factory.EventTypeOrderPullRequestAdded
	args["prUpdated"] = factory.EventTypeOrderPullRequestUpdated
	args["prClosed"] = FactoryPullRequestStateClosed
	data := &FactoryMetricVelocityData{}
	if err := tx.Raw(factoryMetricRunsSQL, args).Scan(&data.Runs).Error; err != nil {
		return nil, fmt.Errorf("read workspace velocity runs: %w", err)
	}
	if err := tx.Raw(metricVelocityPullRequestsSQL, args).Scan(&data.PullRequests).Error; err != nil {
		return nil, fmt.Errorf("read workspace velocity pull requests: %w", err)
	}
	activity, err := f.metricPRActivity(tx, from, until, data.PullRequests)
	if err != nil {
		return nil, fmt.Errorf("read repository pull requests: %w", err)
	}
	data.PRActivity = activity
	// PRs and runs can finish after the task closes. Keep their tasks for filters.
	linked := make(map[uuid.UUID]struct{})
	if activity != nil {
		for _, pr := range activity.PRs {
			if pr.TaskID != nil {
				linked[*pr.TaskID] = struct{}{}
			}
		}
	}
	for _, pr := range data.PullRequests {
		linked[pr.TaskID] = struct{}{}
	}
	for _, run := range data.Runs {
		if run.TaskID != nil {
			linked[*run.TaskID] = struct{}{}
		}
	}
	args["linked"] = pq.Array(slices.Collect(maps.Keys(linked)))
	tasks, err := f.metricVelocityTasks(tx, args)
	if err != nil {
		return nil, fmt.Errorf("read workspace velocity tasks: %w", err)
	}
	data.Tasks = tasks
	data.Automations, err = f.metricAutomations(tx, from)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (f *Factory) metricVelocityTasks(tx *gorm.DB, args map[string]any) ([]FactoryMetricVelocityTask, error) {
	var rows []struct {
		FactoryMetricVelocityTask `gorm:"embedded"`
		Origin                    metricTaskSource `gorm:"embedded"`
	}
	if err := tx.Raw(metricVelocityTasksSQL, args).Scan(&rows).Error; err != nil {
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
	tasks := make([]FactoryMetricVelocityTask, len(rows))
	for i, row := range rows {
		tasks[i] = row.FactoryMetricVelocityTask
		tasks[i].Source = row.Origin.sourceName()
		if len(row.Owners) > 0 {
			tasks[i].OwnerAvatarURL = avatars[row.Owners[0].ID]
		}
	}
	return tasks, nil
}

// The first start anchors cycle time. The last status before the comparison
// period identifies a reopen at its boundary. UNION keeps a single event
// when the first start is also the last status.
const metricVelocityTasksSQL = `
SELECT ` + metricTaskFieldsSQL + `, t.state, t.result,
	(SELECT json_agg(json_build_object('At', e.created_at, 'State', e.data->>'toState',
		'Result', e.data->>'toResult') ORDER BY e.created_at, e.id)
	 FROM (
		(SELECT id, created_at, data FROM factory_work_order_events
		 WHERE work_order_id = t.id AND type = @status AND created_at < @start AND data->>'toState' = @open
		 ORDER BY created_at, id LIMIT 1)
		UNION ` + metricStatusWindowSQL + `
	 ) e) AS events
FROM factory_work_orders t
` + metricTaskJoinsSQL + `
WHERE t.organization_id = @organization AND t.factory_id = @workspace AND t.created_at < @end
	AND (t.state <> @closed OR t.updated_at >= @start OR t.id = ANY(CAST(@linked AS uuid[])))
`

// Compare against the original link so a URL edit cannot change attribution.
const metricPROriginalLinkSQL = `
LEFT JOIN LATERAL (
	SELECT NULLIF(e.data#>>'{pullRequest,url}', '') AS url
	FROM factory_work_order_events e
	WHERE e.work_order_id = p.work_order_id AND e.type = @prAdded
		AND e.data#>>'{pullRequest,id}' = p.id::text
	ORDER BY e.created_at, e.id LIMIT 1
) link ON TRUE
`

// Both manual and automated PR imports set the task origin to the PR URL.
// Use the stored first closure, which can have a provider timestamp. Later
// closures come from state changes, not edits to an already closed PR.
// A closure still applies at the cutoff only if no state change followed it.
const metricVelocityPullRequestsSQL = `
SELECT p.id, p.work_order_id AS task_id, p.created_at,
	COALESCE(lower(rtrim(split_part(t.origin_url, '#', 1), '/')) = lower(COALESCE(link.url, p.url)), false) AS imported,
	CASE WHEN p.merged_at < @end THEN p.merged_at END AS merged_at,
	(p.merged_at IS NULL OR p.merged_at >= @end) AND closures.still_closed AS closed_at_end,
	closures.times AS closures
FROM factory_pull_requests p
JOIN factory_work_orders t ON t.id = p.work_order_id
	AND t.organization_id = p.organization_id AND t.factory_id = p.factory_id
` + metricPROriginalLinkSQL + `
LEFT JOIN LATERAL (
	WITH snapshots AS (
		SELECT e.id, e.created_at, e.data#>>'{pullRequest,state}' AS state,
			lag(e.data#>>'{pullRequest,state}') OVER (ORDER BY e.created_at, e.id) AS previous_state
		FROM factory_work_order_events e
		WHERE e.work_order_id = p.work_order_id AND e.type IN (@prAdded, @prUpdated)
			AND e.data#>>'{pullRequest,id}' = p.id::text AND e.created_at < @end
			AND NULLIF(e.data#>>'{pullRequest,state}', '') IS NOT NULL
	), transitions AS (
		SELECT created_at, id, state, lead(state) OVER (ORDER BY created_at, id) AS next_state
		FROM snapshots WHERE state IS DISTINCT FROM previous_state
	), closed AS (
		SELECT created_at, next_state, row_number() OVER (ORDER BY created_at, id) AS closure_number
		FROM transitions WHERE state = @prClosed
	)
	SELECT json_agg(at ORDER BY at) FILTER (WHERE at >= @start) AS times,
		COUNT(*) FILTER (WHERE next_state IS NULL) > 0 AS still_closed
	FROM (
		SELECT p.closed_at AS at, (SELECT next_state FROM closed WHERE closure_number = 1) AS next_state
		UNION ALL
		SELECT created_at, next_state FROM closed
		WHERE p.closed_at IS NULL OR closure_number > 1
	) activity
	WHERE at < @end
) closures ON TRUE
WHERE p.organization_id = @organization AND p.factory_id = @workspace AND p.created_at < @end
	AND (p.created_at >= @start OR (p.merged_at >= @start AND p.merged_at < @end)
		OR closures.times IS NOT NULL)
`
