package models

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type FactoryMetricVelocityData struct {
	Tasks            []FactoryMetricVelocityTask
	TaskColumns      []FactoryLineStage
	Runs             []FactorySpendRun
	PullRequests     []FactoryMetricVelocityPR
	RepositoryMerges FactoryMetricRepositoryMerges
	Automations      map[uuid.UUID]string
}

type FactoryMetricRepositoryMerges struct {
	Repositories []string
	ByDay        map[string]int32
	Incomplete   bool
	Pending      bool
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
	Visits         []FactoryMetricTaskVisit     `gorm:"-"`
	TimeToClose    *time.Duration               `gorm:"-"`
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
	CreatedAt   time.Time
	MergedAt    *time.Time
	ClosedAtEnd bool
	Closures    []time.Time `gorm:"serializer:json"`
}

// LoadMetricVelocity reads activity in [from, until) and the earlier task
// history needed to measure cycle times and identify reopened tasks.
// Only PR merges can extend back to trendFrom for short reporting periods.
func (f *Factory) LoadMetricVelocity(tx *gorm.DB, from, until, trendFrom time.Time) (*FactoryMetricVelocityData, error) {
	args := f.metricArgs(from, until)
	args["mergeFrom"] = from.UTC()
	if trendFrom.Before(from) {
		args["mergeFrom"] = trendFrom.UTC()
	}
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

// MetricRepositoryMerges reads only completed repository syncs. A missing
// sync must not make a new workspace look like it has zero repository activity.
func (f *Factory) MetricRepositoryMerges(tx *gorm.DB, from, until, now time.Time) (FactoryMetricRepositoryMerges, error) {
	var result FactoryMetricRepositoryMerges
	provider := f.OnboardingConfigValue().EffectiveVCSProvider()
	repos, err := f.metricRepositories(tx, provider, now)
	if err != nil || len(repos) == 0 {
		return result, err
	}
	var syncs []FactoryVelocitySync
	err = tx.Where("factory_id = ? AND scope_repository IN ?", f.ID, repos).
		Order("scope_repository").Find(&syncs).Error
	if err != nil {
		return result, err
	}
	// A new repository has no row until the worker claims its first sync.
	result.Pending = len(syncs) < len(repos)
	coverageEnd := until
	if until.After(now) {
		// Allow the worker's 15-minute lease and one 5-minute tick for live data.
		coverageEnd = now.Add(-20 * time.Minute)
		if coverageEnd.Before(from) {
			coverageEnd = from
		}
	}
	for _, sync := range syncs {
		if sync.Error != "" {
			continue
		}
		if sync.SyncedAt == nil || sync.SyncInProgress() {
			result.Pending = true
			continue
		}
		if !sync.CoversRepository(sync.ScopeRepository) {
			continue
		}
		result.Repositories = append(result.Repositories, sync.ScopeRepository)
		if sync.BackfilledFrom == nil || sync.BackfilledFrom.After(from) || sync.SyncedAt.Before(coverageEnd) {
			result.Incomplete = true
		}
	}
	result.Incomplete = result.Incomplete || len(result.Repositories) < len(repos)
	if len(result.Repositories) == 0 {
		return result, nil
	}
	var counts []struct {
		Day    string
		Merges int32
	}
	err = tx.Raw(metricRepositoryMergesSQL, map[string]any{
		"organization": f.OrganizationID, "workspace": f.ID, "provider": provider,
		"repositories": pq.Array(result.Repositories), "start": from, "end": until,
	}).Scan(&counts).Error
	if err != nil {
		return result, fmt.Errorf("read repository merge counts: %w", err)
	}
	result.ByDay = make(map[string]int32, len(counts))
	for _, count := range counts {
		result.ByDay[count.Day] = count.Merges
	}
	return result, nil
}

func (f *Factory) metricRepositories(tx *gorm.DB, provider string, now time.Time) ([]string, error) {
	config := f.OnboardingConfigValue()
	id, err := uuid.Parse(config.VCSIntegrationID)
	if err != nil || CanonicalContextRepo(config.AppRepository) == "" {
		return nil, nil
	}
	connection, err := FindIntegrationInTransaction(tx, f.OrganizationID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	app, supported := VCSProviderForIntegrationApp(connection.AppName)
	if !supported || app != provider || connection.State != IntegrationStateReady {
		return nil, nil
	}
	repos, err := f.WorkspaceRepositories(tx)
	if err != nil {
		return nil, err
	}
	for i := range repos {
		repos[i] = CanonicalContextRepo(repos[i])
	}
	metadata := connection.Metadata.Data()
	if provider == ProviderBitbucket && (metadata["hostedApp"] == true || metadata["authType"] == "forgeApp") {
		return metricForgeRepositories(tx, metadata, repos, now)
	}
	if metadata["hostedApp"] != true {
		return repos, nil
	}

	// Hosted GitHub connections grant the primary repository explicitly. Writable
	// context repositories must still belong to that installation.
	var grant GrantedVCSProviderRepository
	err = organizationTaskRepositories(tx, f.OrganizationID, ProviderGitHub).
		Where("binding.integration_id = ? AND lower(repository.full_name) = ?", id, repos[0]).
		Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if config.AppRepositoryID != 0 && config.AppRepositoryID != grant.RepositoryID {
		return nil, nil
	}
	_, missing, err := MatchVCSProviderRepositoryIDs(tx, ProviderGitHub, grant.InstallationID, repos[1:])
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(repos, func(name string) bool { return slices.Contains(missing, name) }), nil
}

// A Forge installation covers repositories in one Bitbucket workspace.
func metricForgeRepositories(tx *gorm.DB, metadata map[string]any, repos []string, now time.Time) ([]string, error) {
	id, _ := metadata["forgeInstallationId"].(string)
	if id == "" || metadata["authType"] != "forgeApp" {
		return nil, nil
	}
	installation, err := FindBitbucketForgeInstallation(tx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if installation.Stale(now) {
		return nil, nil
	}
	// Forge deliveries can identify the workspace by UUID alone.
	slug := installation.WorkspaceSlug
	if slug == "" {
		workspace, _ := metadata["workspace"].(map[string]any)
		slug, _ = workspace["slug"].(string)
	}
	workspaceID := strings.Trim(installation.WorkspaceUUID, "{}")
	outsideWorkspace := func(repo string) bool {
		owner, _, ok := strings.Cut(repo, "/")
		if !ok || owner == "" {
			return true
		}
		if strings.EqualFold(owner, slug) {
			return false
		}
		return workspaceID == "" || !strings.EqualFold(strings.Trim(owner, "{}"), workspaceID)
	}
	if outsideWorkspace(repos[0]) {
		return nil, nil
	}
	return slices.DeleteFunc(repos, outsideWorkspace), nil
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

// The sync removes a repository merge when a task starts tracking the PR.
// Exclude stale copies immediately. For periods before the link, the task
// record supplies the original merge even after the next sync.
const metricRepositoryMergesSQL = `
SELECT to_char(merged_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day, count(*) AS merges
FROM (
	SELECT m.merged_at FROM factory_velocity_repository_merges m
	WHERE m.organization_id = @organization AND m.factory_id = @workspace AND m.provider = @provider
		AND m.repository = ANY(@repositories) AND m.merged_at >= @start AND m.merged_at < @end
		AND NOT EXISTS (
			SELECT 1 FROM factory_pull_requests p
			WHERE p.factory_id = m.factory_id AND p.provider = m.provider
				AND lower(p.repository) = m.repository AND p.number = m.number
		)
	UNION ALL
	SELECT p.merged_at FROM factory_pull_requests p
	WHERE p.organization_id = @organization AND p.factory_id = @workspace AND p.provider = @provider
		AND lower(p.repository) = ANY(@repositories) AND p.created_at >= @end
		AND p.merged_at >= @start AND p.merged_at < @end
) merges
GROUP BY 1`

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

// Both manual and automated PR imports set the task origin to the PR URL.
// Compare against the original link so a URL edit cannot change attribution.
// Use the stored first closure, which can have a provider timestamp. Later
// closures come from state changes, not edits to an already closed PR.
// A closure still applies at the cutoff only if no state change followed it.
const metricVelocityPullRequestsSQL = `
SELECT p.work_order_id AS task_id, p.created_at,
	COALESCE(lower(rtrim(split_part(t.origin_url, '#', 1), '/')) = lower(COALESCE(link.url, p.url)), false) AS imported,
	CASE WHEN p.merged_at < @end THEN p.merged_at END AS merged_at,
	(p.merged_at IS NULL OR p.merged_at >= @end) AND closures.still_closed AS closed_at_end,
	closures.times AS closures
FROM factory_pull_requests p
JOIN factory_work_orders t ON t.id = p.work_order_id
	AND t.organization_id = p.organization_id AND t.factory_id = p.factory_id
LEFT JOIN LATERAL (
	SELECT NULLIF(e.data#>>'{pullRequest,url}', '') AS url
	FROM factory_work_order_events e
	WHERE e.work_order_id = p.work_order_id AND e.type = @prAdded
		AND e.data#>>'{pullRequest,id}' = p.id::text
	ORDER BY e.created_at, e.id LIMIT 1
) link ON TRUE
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
	AND (p.created_at >= @start OR (p.merged_at >= @mergeFrom AND p.merged_at < @end)
		OR closures.times IS NOT NULL)
`
