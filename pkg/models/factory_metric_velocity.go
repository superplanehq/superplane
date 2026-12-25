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

type FactoryMetricVelocityData struct {
	Tasks        []FactoryMetricVelocityTask
	Runs         []FactorySpendRun
	PullRequests []FactoryMetricVelocityPR
	Automations  map[uuid.UUID]string
}

type FactoryMetricVelocityTask struct {
	ID             uuid.UUID
	CreatedAt      time.Time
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
	TaskID   uuid.UUID
	Imported bool
	// CreatedAt is when the workspace linked the PR.
	CreatedAt time.Time
	MergedAt  *time.Time
	ClosedAt  *time.Time
}

// LoadMetricVelocity reads activity in [from, until) and the earlier task
// history needed to measure cycle times and identify reopened tasks.
func (f *Factory) LoadMetricVelocity(tx *gorm.DB, from, until time.Time, includeLabels bool) (*FactoryMetricVelocityData, error) {
	args := f.metricArgs(from, until, includeLabels)
	args["open"] = FactoryWorkOrderStateOpen
	data := &FactoryMetricVelocityData{}
	if err := tx.Raw(factoryMetricRunsSQL, args).Scan(&data.Runs).Error; err != nil {
		return nil, fmt.Errorf("read workspace velocity runs: %w", err)
	}
	if err := tx.Raw(metricVelocityPullRequestsSQL, args).Scan(&data.PullRequests).Error; err != nil {
		return nil, fmt.Errorf("read workspace velocity pull requests: %w", err)
	}
	// PRs and runs can finish after the task closes. Keep their tasks for filters.
	linked := make(map[uuid.UUID]struct{})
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
SELECT ` + metricTaskFieldsSQL + `,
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

// Both manual and automated PR imports set the task origin to the PR URL.
// A second PR attached to the same task has its own origin classification.
const metricVelocityPullRequestsSQL = `
SELECT p.work_order_id AS task_id, p.created_at,
	COALESCE(lower(rtrim(split_part(t.origin_url, '#', 1), '/')) = lower(p.url), false) AS imported,
	CASE WHEN p.merged_at < @end THEN p.merged_at END AS merged_at,
	CASE WHEN p.closed_at < @end THEN p.closed_at END AS closed_at
FROM factory_pull_requests p
JOIN factory_work_orders t ON t.id = p.work_order_id
	AND t.organization_id = p.organization_id AND t.factory_id = p.factory_id
WHERE p.organization_id = @organization AND p.factory_id = @workspace AND p.created_at < @end
	AND (p.created_at >= @start OR (p.merged_at >= @start AND p.merged_at < @end)
		OR (p.closed_at >= @start AND p.closed_at < @end))
`
