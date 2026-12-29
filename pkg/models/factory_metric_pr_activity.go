package models

import (
	"time"

	"gorm.io/gorm"
)

type FactoryMetricPRActivity struct {
	Repositories  []string
	GroupLinked   bool
	PRs           []FactoryMetricRepositoryPR
	Incomplete    bool
	Pending       bool
	Failed        bool
	Backfilling   bool
	HistoryStart  time.Time
	SyncedThrough time.Time
}

type FactoryMetricRepositoryPR struct {
	OpenedAt time.Time
	MergedAt *time.Time
	ClosedAt *time.Time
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
	if err := tx.Where("factory_id = ? AND scope_repository IN ?", f.ID, canonical).Find(&syncs).Error; err != nil {
		return nil, err
	}
	activity := &FactoryMetricPRActivity{Repositories: repos, Pending: len(syncs) != len(repos)}
	for _, sync := range syncs {
		// A failed merge scan can stop the worker before its first PR request.
		// A failed PR request records its host without a successful sync time.
		if sync.PRHost != host || sync.PRSyncedAt == nil {
			if sync.PRHost == host || (sync.PRHost == "" && sync.Error != "") {
				activity.Failed = true
			} else {
				activity.Pending = true
			}
			continue
		}
		if sync.PRNextPage > 0 {
			activity.Backfilling = true
			continue
		}
		if start := FactoryVelocityPRHistoryStart(*sync.PRSyncedAt); start.After(activity.HistoryStart) {
			activity.HistoryStart = start
		}
		if activity.SyncedThrough.IsZero() || sync.PRSyncedAt.Before(activity.SyncedThrough) {
			activity.SyncedThrough = *sync.PRSyncedAt
		}
	}
	activity.Incomplete = activity.Pending || activity.Backfilling || activity.Failed
	err = tx.Raw(metricPRActivitySQL, map[string]any{
		"workspace": f.ID, "org": f.OrganizationID, "provider": FactoryPullRequestProviderGitHub,
		"repos": canonical, "start": from, "end": until, "rollingStart": from.AddDate(0, 0, -6),
		"host": host, "linkHosts": githubLinkHosts(host),
	}).Scan(&activity.PRs).Error
	if err != nil {
		return nil, err
	}
	return activity, nil
}

func githubLinkHosts(host string) []string {
	if host == "github.com" {
		return []string{host, "www.github.com"}
	}
	return []string{host}
}

// Both caches identify a PR by workspace, repository and number. Match
// task links only on the GitHub host that supplied the current read.
const velocityGitHubLinkSQL = `
		p.factory_id = r.factory_id AND p.organization_id = @org AND p.provider = @provider
		AND lower(p.repository) = r.repository AND p.number = r.number
		AND lower(rtrim(split_part(split_part(p.url, '/', 3), ':', 1), '.')) IN @linkHosts`

// GitHub supplements the task report. A PR leaves this set as soon as a
// task tracks it, even if the worker has not refreshed the cache yet.
const metricPRActivitySQL = `
SELECT r.opened_at, r.merged_at, r.closed_at
FROM factory_velocity_pull_requests r
JOIN factory_velocity_syncs s ON s.factory_id = r.factory_id AND s.scope_repository = r.repository
	AND s.pr_host = @host AND s.pr_synced_at IS NOT NULL
WHERE r.factory_id = @workspace AND r.repository IN @repos
	AND ((r.opened_at >= @start AND r.opened_at < @end)
		OR (r.merged_at >= @rollingStart AND r.merged_at < @end))
	AND NOT EXISTS (
		SELECT 1 FROM factory_pull_requests p
		WHERE p.created_at < @end AND ` + velocityGitHubLinkSQL + `
	)
`
