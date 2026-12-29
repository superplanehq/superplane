package models

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type FactoryMetricPRActivity struct {
	Repositories  []string
	PRs           []FactoryMetricRepositoryPR
	Incomplete    bool
	Pending       bool
	Backfilling   bool
	HistoryStart  time.Time
	SyncedThrough time.Time
}

type FactoryMetricRepositoryPR struct {
	LinkID   uuid.UUID
	TaskID   *uuid.UUID
	LinkedAt *time.Time
	Imported bool
	OpenedAt time.Time
	MergedAt *time.Time
	ClosedAt *time.Time
}

func (f *Factory) metricPRActivity(tx *gorm.DB, from, until time.Time, tracked []FactoryMetricVelocityPR) (*FactoryMetricPRActivity, error) {
	config := f.OnboardingConfigValue()
	if config.EffectiveVCSProvider() != ProviderGitHub || strings.TrimSpace(config.VCSIntegrationID) == "" || strings.TrimSpace(config.AppRepository) == "" {
		return nil, nil
	}
	id, err := uuid.Parse(config.VCSIntegrationID)
	if err != nil {
		return nil, nil
	}
	connection, err := FindIntegrationInTransaction(tx, f.OrganizationID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if connection.AppName != ProviderGitHub || connection.State != IntegrationStateReady {
		return nil, nil
	}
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
	err = tx.Raw(metricPRActivitySQL, map[string]any{
		"workspace": f.ID, "org": f.OrganizationID, "provider": FactoryPullRequestProviderGitHub,
		"repos": canonical, "start": from, "end": until, "rollingStart": from.AddDate(0, 0, -6),
		"prAdded": factory.EventTypeOrderPullRequestAdded, "personalToken": usesGitHubPersonalToken(connection),
	}).Scan(&activity.PRs).Error
	if err != nil {
		return nil, err
	}
	activity.applyTrackedClosures(tracked)
	return activity, nil
}

// GitHub lists the token owner as the author when SuperPlane publishes
// a PR with a personal token. Use the task origin for those connections.
func usesGitHubPersonalToken(connection *Integration) bool {
	for _, property := range connection.Properties {
		if property.Name == "authMethod" {
			return property.Value == "pat"
		}
	}
	return false
}

// GitHub only returns the latest close timestamp. For a historical cutoff
// use the close and reopen events that the task report already loaded.
func (activity *FactoryMetricPRActivity) applyTrackedClosures(tracked []FactoryMetricVelocityPR) {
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
		if at, ok := closed[pr.LinkID]; ok {
			activity.PRs[i].ClosedAt = at
		}
	}
}

const velocityPRLinkHostSQL = `lower(split_part(split_part(p.url, '/', 3), ':', 1))`

// A PR that created its own task is Imported even if another workspace
// used the same GitHub App. Resolve links at read time so imports that
// arrive after the sync do not count a second time.
const metricPRActivitySQL = `
WITH links AS (
	SELECT DISTINCT ON (lower(p.repository), p.number)
		lower(p.repository) AS repository, p.id, p.number, p.work_order_id, p.created_at,
		lower(rtrim(split_part(t.origin_url, '#', 1), '/')) = lower(COALESCE(link.url, p.url)) AS is_origin
	FROM factory_pull_requests p
	JOIN factory_velocity_syncs s ON s.factory_id = p.factory_id AND s.scope_repository = lower(p.repository)
		AND s.pr_host = ` + velocityPRLinkHostSQL + `
	JOIN factory_work_orders t ON t.id = p.work_order_id
		AND t.organization_id = p.organization_id AND t.factory_id = p.factory_id
	` + metricPROriginalLinkSQL + `
	WHERE p.factory_id = @workspace AND p.organization_id = @org AND p.provider = @provider
		AND p.created_at < @end AND lower(p.repository) IN @repos
	ORDER BY lower(p.repository), p.number, p.created_at, p.id
)
SELECT r.opened_at, r.merged_at, r.closed_at, p.id AS link_id, p.work_order_id AS task_id, p.created_at AS linked_at,
	((NOT @personalToken AND NOT r.created_by_app) OR COALESCE(p.is_origin, false)) AS imported
FROM factory_velocity_pull_requests r
LEFT JOIN links p ON p.repository = r.repository AND p.number = r.number
WHERE r.factory_id = @workspace AND r.repository IN @repos
	AND ((r.opened_at >= @start AND r.opened_at < @end)
		OR (r.merged_at >= @rollingStart AND r.merged_at < @end))
`
