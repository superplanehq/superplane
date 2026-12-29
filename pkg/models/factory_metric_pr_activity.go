package models

import (
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type FactoryMetricPRActivity struct {
	Repositories  []string
	GroupLinked   bool
	PRs           []FactoryMetricRepositoryPR
	Incomplete    bool
	Pending       bool
	Backfilling   bool
	HistoryStart  time.Time
	SyncedThrough time.Time
}

type FactoryMetricRepositoryPR struct {
	LinkID    uuid.UUID
	TaskID    *uuid.UUID
	LinkedAt  *time.Time
	Imported  bool
	OpenedAt  time.Time
	UpdatedAt time.Time
	MergedAt  *time.Time
	ClosedAt  *time.Time
}

// LoadMetricPRActivity reads only snapshots from the current GitHub host.
// A connection can change hosts between scheduled refreshes.
func (f *Factory) LoadMetricPRActivity(tx *gorm.DB, from, until time.Time, host string) (*FactoryMetricPRActivity, error) {
	repos, err := f.WorkspaceRepositories(tx)
	if err != nil || len(repos) == 0 {
		return nil, err
	}
	canonical := make([]string, len(repos))
	for i, repo := range repos {
		canonical[i] = CanonicalContextRepo(repo)
	}
	var syncs []FactoryVelocitySync
	if err := tx.Where("factory_id = ? AND scope_repository IN ? AND pr_host = ?", f.ID, canonical, host).Find(&syncs).Error; err != nil {
		return nil, err
	}
	activity := &FactoryMetricPRActivity{Repositories: repos, Pending: len(syncs) != len(repos)}
	for _, sync := range syncs {
		if sync.PRSyncedAt == nil && sync.Error == "" {
			activity.Pending = true
			continue
		}
		if sync.PRNextPage > 0 && sync.Error == "" {
			activity.Backfilling = true
		}
		if sync.PRSyncedAt == nil || sync.PRNextPage > 0 || sync.Error != "" {
			activity.Incomplete = true
			continue
		}
		if start := FactoryVelocityPRHistoryStart(*sync.PRSyncedAt); start.After(activity.HistoryStart) {
			activity.HistoryStart = start
		}
		if activity.SyncedThrough.IsZero() || sync.PRSyncedAt.Before(activity.SyncedThrough) {
			activity.SyncedThrough = *sync.PRSyncedAt
		}
	}
	activity.Incomplete = activity.Incomplete || activity.Pending
	linkHosts := []string{host}
	if host == "github.com" {
		linkHosts = append(linkHosts, "www.github.com")
	}
	err = tx.Raw(metricPRActivitySQL, map[string]any{
		"workspace": f.ID, "org": f.OrganizationID, "provider": FactoryPullRequestProviderGitHub,
		"repos": canonical, "start": from, "end": until, "rollingStart": from.AddDate(0, 0, -6),
		"prAdded": factory.EventTypeOrderPullRequestAdded, "host": host, "linkHosts": linkHosts,
	}).Scan(&activity.PRs).Error
	if err != nil {
		return nil, err
	}
	return activity, nil
}

// GitHub only returns the latest close timestamp. For a historical cutoff
// use the close and reopen events that the task report already loaded.
func (activity *FactoryMetricPRActivity) applyTrackedClosures(tracked []FactoryMetricVelocityPR, until time.Time) {
	closed := make(map[uuid.UUID]*time.Time)
	for _, pr := range tracked {
		if len(pr.Closures) == 0 {
			continue
		}
		closed[pr.ID] = nil
		if pr.ClosedAtEnd {
			closed[pr.ID] = &pr.Closures[len(pr.Closures)-1]
		}
	}
	for i, pr := range activity.PRs {
		at, ok := closed[pr.LinkID]
		if !ok {
			continue
		}
		// GitHub can reopen a PR without sending a task update. A newer
		// open snapshot supersedes the closure only after that snapshot.
		if at != nil && pr.ClosedAt == nil && !pr.UpdatedAt.Before(*at) && pr.UpdatedAt.Before(until) {
			continue
		}
		activity.PRs[i].ClosedAt = at
	}
}

// A PR that created its own task is Imported even if another workspace
// used the same GitHub App. Resolve links at read time so imports that
// arrive after the sync do not count a second time.
const metricPRActivitySQL = `
WITH links AS (
	SELECT DISTINCT ON (lower(p.repository), p.number)
		lower(p.repository) AS repository, p.id, p.number, p.work_order_id, p.created_at,
		lower(rtrim(split_part(t.origin_url, '#', 1), '/')) = lower(COALESCE(link.url, p.url)) AS is_origin
	FROM factory_pull_requests p
	JOIN factory_work_orders t ON t.id = p.work_order_id
		AND t.organization_id = p.organization_id AND t.factory_id = p.factory_id
	` + metricPROriginalLinkSQL + `
	WHERE p.factory_id = @workspace AND p.organization_id = @org AND p.provider = @provider
		AND p.created_at < @end AND lower(p.repository) IN @repos
		AND lower(rtrim(split_part(split_part(p.url, '/', 3), ':', 1), '.')) IN @linkHosts
	ORDER BY lower(p.repository), p.number, p.created_at, p.id
)
SELECT r.opened_at, r.updated_at, r.merged_at, r.closed_at, p.id AS link_id, p.work_order_id AS task_id, p.created_at AS linked_at,
	(NOT r.created_by_app OR COALESCE(p.is_origin, false)) AS imported
FROM factory_velocity_pull_requests r
JOIN factory_velocity_syncs s ON s.factory_id = r.factory_id AND s.scope_repository = r.repository
	AND s.pr_host = @host AND s.pr_synced_at IS NOT NULL
LEFT JOIN links p ON p.repository = r.repository AND p.number = r.number
WHERE r.factory_id = @workspace AND r.repository IN @repos
	AND ((r.opened_at >= @start AND r.opened_at < @end)
		OR (r.merged_at >= @rollingStart AND r.merged_at < @end))
`
