package workers

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	supportcontexts "github.com/superplanehq/superplane/test/support/contexts"
	githubmock "github.com/superplanehq/superplane/test/support/mocks/github"
)

func velocityGitHubClient(t *testing.T, responses ...*http.Response) (*common.Client, *supportcontexts.HTTPContext) {
	t.Helper()
	httpCtx := &supportcontexts.HTTPContext{Responses: responses}
	client, err := common.NewClient(githubmock.IntegrationContextForNewSetupFlow(), httpCtx)
	require.NoError(t, err)
	return client, httpCtx
}

func velocityPullPage(body string, nextPage int) *http.Response {
	response := githubmock.GitHubResponse(http.StatusOK, body)
	if nextPage != 0 {
		response.Header.Set("Link", fmt.Sprintf(`<https://api.github.com/repos/acme/app/pulls?page=%d>; rel="next"`, nextPage))
	}
	return response
}

func TestGitHubVelocityBackfillsLifecycleWhenMetricsEnabled(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	worker := NewFactoryVelocitySyncWorker("", nil, nil)
	integration := githubmock.IntegrationContextForNewSetupFlow()
	reader := githubVelocity{integration: integration}
	from := now.AddDate(0, 0, -7)
	to := now.Add(time.Hour)
	updated := now.Add(-time.Hour).Format(time.RFC3339)
	opened := now.AddDate(0, 0, -10).Format(time.RFC3339)
	older := now.AddDate(0, 0, -150).Format(time.RFC3339)
	merged := fmt.Sprintf(`{"number":1,"created_at":%q,"updated_at":%q,"merged_at":%q,"closed_at":%q,"user":{"login":"ada"}}`, opened, updated, updated, updated)
	httpCtx := &supportcontexts.HTTPContext{Responses: []*http.Response{velocityPullPage("[]", 0), velocityPullPage("["+merged+"]", 0)}}
	reader.http = httpCtx
	merges, err := reader.ListMergedPullRequests(t.Context(), repo, from, to)
	require.NoError(t, err)
	require.Len(t, merges, 1)
	target := models.FactoryVelocitySyncTarget{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Repository: repo}
	worker.now = func() time.Time { return now }
	worker.syncPRActivity(t.Context(), target, sync, reader.coverage.github)
	require.Len(t, httpCtx.Requests, 2)
	assert.Equal(t, "closed", httpCtx.Requests[1].URL.Query().Get("state"))

	// A successful legacy sync does not establish any PR lifecycle coverage.
	require.NoError(t, sync.RecordSuccess(db, repo, now.Add(-time.Hour), now.AddDate(0, 0, -60)))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	page := fmt.Sprintf(`[%s,{"number":2,"created_at":%q,"updated_at":%q,"merged_at":%q},
		{"number":3,"created_at":%q,"updated_at":%q,"closed_at":%q},
		{"number":4,"created_at":%q,"updated_at":%q}]`, merged, opened, updated, updated, opened, opened, opened, opened, opened)
	stale := now.AddDate(0, 0, -190).Format(time.RFC3339)
	tail := fmt.Sprintf(`[{"number":5,"created_at":%q,"updated_at":%q},
		{"number":6,"created_at":%q,"updated_at":%q,"merged_at":%q}]`, older, older, stale, older, stale)
	httpCtx = &supportcontexts.HTTPContext{Responses: []*http.Response{
		// New activity can push the same merge onto the next page.
		velocityPullPage("[]", 0), velocityPullPage("["+merged+"]", 0),
		velocityPullPage("["+merged+"]", 2), velocityPullPage(page, 3), velocityPullPage(tail, 0),
	}}
	reader.http = httpCtx
	merges, err = reader.ListMergedPullRequests(t.Context(), repo, from, to)
	require.NoError(t, err)
	require.Len(t, merges, 1)
	assert.Equal(t, int64(1), merges[0].Number)
	// The worker caches all PRs. Metrics excludes task links at report time.
	task, err := factory.CreateWorkOrder(db, "Review", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = task.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/1"})
	require.NoError(t, err)
	require.NoError(t, worker.storeMerges(target, sync, from, time.Time{}, repositoryMergesFromProvider(merges), reader.coverage, now, now))
	worker.syncPRActivity(t.Context(), target, sync, reader.coverage.github)
	legacy, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, from, to)
	require.NoError(t, err)
	assert.Empty(t, legacy)
	require.Len(t, httpCtx.Requests, 5)
	assert.Equal(t, "closed", httpCtx.Requests[1].URL.Query().Get("state"))
	assert.Equal(t, "all", httpCtx.Requests[2].URL.Query().Get("state"))
	assert.Equal(t, "updated", httpCtx.Requests[2].URL.Query().Get("sort"))
	var rows []models.FactoryVelocityPR
	require.NoError(t, db.Where("factory_id = ?", factory.ID).Order("number").Find(&rows).Error)
	require.Len(t, rows, 5)
	assert.Equal(t, repo, rows[0].Repository)
	assert.Equal(t, opened, rows[0].OpenedAt.UTC().Format(time.RFC3339))
	assert.Equal(t, updated, rows[0].UpdatedAt.UTC().Format(time.RFC3339))
	require.NotNil(t, rows[1].MergedAt)
	assert.NotNil(t, rows[2].ClosedAt)
	assert.Nil(t, rows[2].MergedAt)
	assert.Nil(t, rows[3].ClosedAt)
	assert.Nil(t, rows[3].MergedAt)
	assert.Equal(t, older, rows[4].OpenedAt.UTC().Format(time.RFC3339))
	stored, err := models.FindFactoryVelocityRepositorySync(db, factory.ID, repo)
	require.NoError(t, err)
	require.NotNil(t, stored.PRSyncedAt)
	assert.True(t, stored.PRSyncedAt.Equal(now))
	assert.Zero(t, stored.PRNextPage)
	assert.Equal(t, "github.com", stored.PRHost)
}

func TestGitHubVelocityRefreshKeepsPeopleMerges(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	mergedAt := now.AddDate(0, 0, -25).Format(time.RFC3339)
	merge := fmt.Sprintf(`[{"number":5001,"created_at":%q,"updated_at":%q,"merged_at":%q}]`, mergedAt, mergedAt, mergedAt)

	for _, test := range []struct {
		name    string
		age     time.Duration
		crowded bool
	}{
		{name: "fresh history skips extra GitHub requests", age: 10 * time.Minute},
		{name: "a failed history refresh still returns the merge", age: 30 * time.Minute},
		{name: "history uses only the remaining requests", age: 30 * time.Minute, crowded: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			last := now.Add(-test.age)
			db := database.DB(t.Context())
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repo)
			require.NoError(t, err)
			require.NotNil(t, sync)
			require.NoError(t, sync.StorePullRequests(db, "github.com", nil, last, 0, nil))
			target := models.FactoryVelocitySyncTarget{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Repository: repo}
			worker := NewFactoryVelocitySyncWorker("", nil, nil)
			worker.now = func() time.Time { return now }
			httpCtx := &supportcontexts.HTTPContext{Responses: []*http.Response{velocityPullPage("[]", 0), velocityPullPage(merge, 0)}}
			if test.crowded {
				recent := now.Add(-time.Minute).Format(time.RFC3339)
				for page := 1; page <= velocitySyncMaxPages; page++ {
					body := fmt.Sprintf(`[{"number":%d,"created_at":%q,"updated_at":%q}]`, page, recent, recent)
					httpCtx.Responses = append(httpCtx.Responses, velocityPullPage(body, page+1))
				}
			} else {
				httpCtx.Responses = append(httpCtx.Responses, githubmock.GitHubResponse(http.StatusBadGateway, "{}"))
			}
			reader := githubVelocity{integration: githubmock.IntegrationContextForNewSetupFlow(), http: httpCtx}
			merges, err := reader.ListMergedPullRequests(t.Context(), repo, velocitySyncBackfillStart(now), now)
			require.NoError(t, err)
			require.Len(t, httpCtx.Requests, 2, "People must return before any PR history request")
			require.Len(t, merges, 1)
			assert.EqualValues(t, 5001, merges[0].Number)
			assert.True(t, reader.coverage.Complete)
			require.Equal(t, "closed", httpCtx.Requests[1].URL.Query().Get("state"))
			require.NoError(t, worker.storeMerges(target, sync, velocitySyncBackfillStart(now), time.Time{}, repositoryMergesFromProvider(merges), reader.coverage, now, now))
			worker.syncPRActivity(t.Context(), target, sync, reader.coverage.github)
			stored, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, velocitySyncBackfillStart(now), now)
			require.NoError(t, err)
			require.Len(t, stored, 1)
			assert.EqualValues(t, 5001, stored[0].Number)
			if test.crowded {
				// One commit page and a shared allowance for closed and all PRs.
				assert.Len(t, httpCtx.Requests, 51)
				assert.Equal(t, 50, sync.PRNextPage)
				return
			}
			if test.age < 30*time.Minute {
				assert.Len(t, httpCtx.Requests, 2)
				return
			}
			require.Len(t, httpCtx.Requests, 3)
			assert.Equal(t, "all", httpCtx.Requests[2].URL.Query().Get("state"))
		})
	}
}

func TestGitHubVelocityFailedFirstPRSyncCanRetry(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	repo := "acme/app"
	now := time.Now().UTC().Truncate(time.Second)
	worker := NewFactoryVelocitySyncWorker("", nil, nil)
	target := models.FactoryVelocitySyncTarget{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Repository: repo}
	refresh := func(at time.Time, response *http.Response) *models.FactoryVelocitySync {
		t.Helper()
		sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, at, repo)
		require.NoError(t, err)
		require.NotNil(t, sync)
		requests := &supportcontexts.HTTPContext{Responses: []*http.Response{velocityPullPage("[]", 0), velocityPullPage("[]", 0), response}}
		reader := githubVelocity{integration: githubmock.IntegrationContextForNewSetupFlow(), http: requests}
		from := velocitySyncBackfillStart(at)
		_, err = reader.ListMergedPullRequests(t.Context(), repo, from, at)
		require.NoError(t, err)
		require.NoError(t, worker.storeMerges(target, sync, from, time.Time{}, nil, reader.coverage, at, at))
		worker.now = func() time.Time { return at }
		worker.syncPRActivity(t.Context(), target, sync, reader.coverage.github)
		stored, err := models.FindFactoryVelocityRepositorySync(db, factory.ID, repo)
		require.NoError(t, err)
		return stored
	}
	failed := refresh(now, githubmock.GitHubResponse(http.StatusBadGateway, "{}"))
	require.NotNil(t, failed.SyncedAt)
	assert.Empty(t, failed.Error, "the People report succeeded")
	assert.Equal(t, "github.com", failed.PRHost)
	assert.Nil(t, failed.PRSyncedAt)
	retried := refresh(now.Add(time.Hour), velocityPullPage("[]", 0))
	assert.NotNil(t, retried.PRSyncedAt)
}

func TestGitHubVelocityPrioritizesRecentPRsThenExtendsHistory(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	sync := &models.FactoryVelocitySync{FactoryID: uuid.New(), ScopeRepository: repo}
	page := func(days, next int) *http.Response {
		at := now.AddDate(0, 0, -days).Format(time.RFC3339)
		return velocityPullPage(fmt.Sprintf(`[{"number":%d,"created_at":%q,"updated_at":%q}]`, days, at, at), next)
	}
	client, httpCtx := velocityGitHubClient(t, page(30, 2), page(61, 3), page(120, 4), page(181, 5), page(200, 0))
	first, err := listGitHubVelocityPRs(t.Context(), client, repo, sync, now, velocitySyncMaxPages)
	require.NoError(t, err)
	require.Len(t, httpCtx.Requests, 2)
	require.Equal(t, 3, first.nextPage)
	sync.PRSyncedAt, sync.PRNextPage = &first.syncedAt, first.nextPage
	client, httpCtx = velocityGitHubClient(t, page(30, 2), page(61, 3), page(120, 4), page(181, 5), page(200, 0))
	history, err := listGitHubVelocityPRs(t.Context(), client, repo, sync, now.Add(time.Minute), velocitySyncMaxPages)
	require.NoError(t, err)
	require.Zero(t, history.nextPage)
	require.Len(t, httpCtx.Requests, 4)
	require.Len(t, history.rows, 3)
	require.EqualValues(t, 120, history.rows[2].Number)
}

func TestGitHubVelocityResumesBoundedReadWithRecentUpdates(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	sync := &models.FactoryVelocitySync{FactoryID: uuid.New(), ScopeRepository: repo}
	updated := now.Add(-time.Hour).Format(time.RFC3339)
	responses := make([]*http.Response, 0, velocitySyncMaxPages+1)
	for page := 1; page <= velocitySyncMaxPages; page++ {
		body := fmt.Sprintf(`[{"number":%d,"created_at":%q,"updated_at":%q}]`, page, updated, updated)
		responses = append(responses, velocityPullPage(body, page+1))
	}
	// Additional work must wait for the next sync after 50 list requests.
	closed := fmt.Sprintf(`[{"number":900,"created_at":%q,"updated_at":%q,"merged_at":%q}]`, updated, updated, updated)
	responses = append(responses, velocityPullPage(closed, 0))
	client, httpCtx := velocityGitHubClient(t, responses...)
	snapshot, err := listGitHubVelocityPRs(t.Context(), client, repo, sync, now, velocitySyncMaxPages)
	require.NoError(t, err)
	require.Len(t, httpCtx.Requests, 50)
	require.NotNil(t, snapshot)
	assert.Equal(t, velocitySyncMaxPages+1, snapshot.nextPage)
	require.Len(t, snapshot.rows, velocitySyncMaxPages)

	sync.PRSyncedAt, sync.PRNextPage = &snapshot.syncedAt, snapshot.nextPage
	old := now.AddDate(0, 0, -80).Format(time.RFC3339)
	head := fmt.Sprintf(`[{"number":901,"created_at":%q,"updated_at":%q},{"number":1,"created_at":%q,"updated_at":%q}]`, updated, updated, old, old)
	tail := fmt.Sprintf(`[{"number":901,"created_at":%q,"updated_at":%q},{"number":902,"created_at":%q,"updated_at":%q}]`, old, old, old, old)
	client, httpCtx = velocityGitHubClient(t, velocityPullPage(head, 2), velocityPullPage(tail, 0))
	later := now.Add(time.Hour)
	snapshot, err = listGitHubVelocityPRs(t.Context(), client, repo, sync, later, velocitySyncMaxPages)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	assert.Zero(t, snapshot.nextPage)
	require.Len(t, httpCtx.Requests, 2)
	assert.Equal(t, fmt.Sprint(velocitySyncMaxPages), httpCtx.Requests[1].URL.Query().Get("page"))
	updates := map[int64]time.Time{}
	for _, row := range snapshot.rows {
		updates[row.Number] = row.UpdatedAt
	}
	require.Len(t, snapshot.rows, 3)
	assert.Contains(t, updates, int64(902))
	assert.True(t, updates[901].Equal(now.Add(-time.Hour)))

	sync.PRSyncedAt, sync.PRNextPage = &snapshot.syncedAt, snapshot.nextPage
	client, httpCtx = velocityGitHubClient(t, velocityPullPage(head, 2))
	snapshot, err = listGitHubVelocityPRs(t.Context(), client, repo, sync, later.Add(time.Hour), velocitySyncMaxPages)
	require.NoError(t, err)
	assert.Zero(t, snapshot.nextPage)
	assert.Len(t, httpCtx.Requests, 1)
}

func TestGitHubVelocityRetainsTheRefreshCutoffAcrossClaims(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	page := func(number int, updated time.Time, next int) *http.Response {
		at := updated.Format(time.RFC3339)
		return velocityPullPage(fmt.Sprintf(`[{"number":%d,"created_at":%q,"updated_at":%q}]`, number, at, at), next)
	}
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	last := now.AddDate(0, 0, -10)
	sync.PRHost = "github.com"
	sync.PRSyncedAt = &last
	responses := make([]*http.Response, 0, velocitySyncMaxPages)
	for i := 1; i <= velocitySyncMaxPages; i++ {
		responses = append(responses, page(i, now.Add(-2*time.Hour), i+1))
	}
	client, _ := velocityGitHubClient(t, responses...)
	snapshot, err := listGitHubVelocityPRs(t.Context(), client, repo, sync, now, velocitySyncMaxPages)
	require.NoError(t, err)
	require.Equal(t, velocitySyncMaxPages+1, snapshot.nextPage)
	require.NoError(t, sync.StorePullRequests(db, snapshot.host, snapshot.rows, snapshot.syncedAt, snapshot.nextPage, snapshot.resumeFrom))

	later := now.Add(30 * time.Minute)
	claimed, err := models.ClaimFactoryVelocitySync(db, factory.ID, later, repo)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	client, httpCtx := velocityGitHubClient(t,
		page(100, now.Add(time.Minute), 2),
		page(1, now.Add(-2*time.Hour), 3),
		page(50, now.AddDate(0, 0, -8), 51),
		page(51, last.Add(-2*time.Hour), 52),
		page(52, now.AddDate(0, 0, -90), 0),
	)
	completed, err := listGitHubVelocityPRs(t.Context(), client, repo, claimed, later, velocitySyncMaxPages)
	require.NoError(t, err)
	require.Zero(t, completed.nextPage)
	require.Len(t, httpCtx.Requests, 4)
	require.Equal(t, "50", httpCtx.Requests[2].URL.Query().Get("page"))
	require.EqualValues(t, 100, completed.rows[0].Number)
	require.EqualValues(t, 51, completed.rows[len(completed.rows)-1].Number)
}

func TestGitHubVelocityBackfillAdvancesWithOneOrTwoRequestsLeft(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	last := now.Add(-2 * time.Hour)
	from := last.AddDate(0, 0, -7)
	recent := now.Add(-time.Minute).Format(time.RFC3339)
	old := last.Add(-time.Hour).Format(time.RFC3339)
	for _, budget := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d requests", budget), func(t *testing.T) {
			sync := &models.FactoryVelocitySync{FactoryID: uuid.New(), PRSyncedAt: &last, PRNextPage: 12, PRResumeFrom: &from}
			var responses []*http.Response
			if budget == 2 {
				responses = append(responses, velocityPullPage(fmt.Sprintf(`[{"number":1,"created_at":%q,"updated_at":%q}]`, recent, recent), 2))
			}
			responses = append(responses, velocityPullPage(fmt.Sprintf(`[{"number":12,"created_at":%q,"updated_at":%q}]`, old, old), 13))
			client, httpCtx := velocityGitHubClient(t, responses...)
			snapshot, err := listGitHubVelocityPRs(t.Context(), client, "acme/app", sync, now, budget)
			require.NoError(t, err)
			require.Len(t, httpCtx.Requests, budget)
			assert.Equal(t, "12", httpCtx.Requests[budget-1].URL.Query().Get("page"))
			assert.Equal(t, 13, snapshot.nextPage)
			assert.Equal(t, &from, snapshot.resumeFrom)
			assert.Equal(t, last, snapshot.syncedAt, "updates skipped at the front must remain due")
		})
	}
}

func TestGitHubVelocityContinuationSharesPageLimit(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	sync := &models.FactoryVelocitySync{FactoryID: uuid.New(), ScopeRepository: repo, PRSyncedAt: &now, PRNextPage: 51}
	head := now.Add(-2 * time.Hour).Format(time.RFC3339)
	old := now.AddDate(0, 0, -80).Format(time.RFC3339)
	responses := []*http.Response{velocityPullPage(fmt.Sprintf(`[{"number":1,"created_at":%q,"updated_at":%q}]`, head, head), 2)}
	for page := 50; page <= 99; page++ {
		body := fmt.Sprintf(`[{"number":%d,"created_at":%q,"updated_at":%q}]`, page, old, old)
		responses = append(responses, velocityPullPage(body, page+1))
	}
	client, httpCtx := velocityGitHubClient(t, responses...)
	snapshot, err := listGitHubVelocityPRs(t.Context(), client, repo, sync, now, velocitySyncMaxPages)
	require.NoError(t, err)
	require.Len(t, httpCtx.Requests, 50)
	assert.Equal(t, 99, snapshot.nextPage)
}

func TestGitHubVelocityInitialSyncOnlyReadsNewRepositories(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	repo, integrationID := "acme/app", uuid.NewString()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID, AppRepository: &repo,
	}))
	worker := NewFactoryVelocitySyncWorker("", nil, nil)
	requested, err := worker.syncFactory(t.Context(), factory.ID, true)
	require.NoError(t, err)
	require.False(t, requested)

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	now := time.Now().UTC().Truncate(time.Second)
	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	require.NoError(t, sync.StorePullRequests(db, "github.com", nil, now, 51, nil))
	require.NoError(t, sync.RecordSuccess(db, repo, now, now.AddDate(0, 0, -60)))
	worker.now = func() time.Time { return now.Add(time.Hour) }
	requested, err = worker.syncFactory(t.Context(), factory.ID, true)
	require.NoError(t, err)
	require.False(t, requested, "the scheduled worker owns the remaining backfill")

	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true,
		models.FactoryAgentResourceConfig{Repository: "acme/docs", Access: models.FactoryContextRepoAccessWrite})
	require.NoError(t, err)
	requested, err = worker.syncFactory(t.Context(), factory.ID, true)
	require.NoError(t, err)
	require.True(t, requested)
	// Only the new repository should reach the worker's unconfigured registry.
	primary, err := models.FindFactoryVelocityRepositorySync(db, factory.ID, repo)
	require.NoError(t, err)
	assert.Empty(t, primary.Error)
	added, err := models.FindFactoryVelocityRepositorySync(db, factory.ID, "acme/docs")
	require.NoError(t, err)
	assert.Contains(t, added.Error, "unavailable")
}

func TestGitHubVelocityShortReadPreservesOlderMerges(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	now := time.Now().UTC().Truncate(time.Second)
	repo := "acme/app"
	from := now.AddDate(0, 0, -60)
	cutoff := now.Add(-time.Hour)
	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	// A tie at the last updated timestamp can span the next unread page.
	old := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, repo, 900, models.FactoryVelocityMergeSourcePeople, cutoff)
	stale := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, repo, 901, models.FactoryVelocityMergeSourcePeople, cutoff.Add(time.Second))
	linked := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, repo, 902, models.FactoryVelocityMergeSourcePeople, cutoff.Add(-time.Hour))
	require.NoError(t, db.Create(&[]models.FactoryVelocityRepositoryMerge{old, stale, linked}).Error)
	task, err := factory.CreateWorkOrder(db, "Review", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = task.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: "https://github.com/Acme/App/pull/902", State: models.FactoryPullRequestStateMerged, MergedAt: &linked.MergedAt,
	})
	require.NoError(t, err)
	// A link from another GitHub host must not remove the merge at the cutoff.
	_, err = task.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: "https://acme.ghe.com/acme/app/pull/900", Repository: repo, Number: 900,
	})
	require.NoError(t, err)
	httpCtx := &supportcontexts.HTTPContext{Responses: []*http.Response{velocityPullPage("[]", 0)}}
	for page := 1; page <= velocitySyncMaxPages; page++ {
		body := fmt.Sprintf(`[{"number":%d,"created_at":%q,"updated_at":%q}]`, page, cutoff.Format(time.RFC3339), cutoff.Format(time.RFC3339))
		httpCtx.Responses = append(httpCtx.Responses, velocityPullPage(body, page+1))
	}
	httpCtx.Responses = append(httpCtx.Responses, velocityPullPage("[]", 0))
	reader := githubVelocity{integration: githubmock.IntegrationContextForNewSetupFlow(), http: httpCtx}
	merges, err := reader.ListMergedPullRequests(t.Context(), repo, from, now.Add(time.Hour))
	require.NoError(t, err)
	require.False(t, reader.coverage.Complete)
	target := models.FactoryVelocitySyncTarget{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Repository: repo}
	worker := NewFactoryVelocitySyncWorker("", nil, nil)
	require.NoError(t, worker.storeMerges(target, sync, from, time.Time{}, repositoryMergesFromProvider(merges), reader.coverage, now, now))
	worker.syncPRActivity(t.Context(), target, sync, reader.coverage.github)
	assert.Len(t, httpCtx.Requests, 51, "closed PRs used the entire PR budget")
	legacy, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, from, now)
	require.NoError(t, err)
	require.Len(t, legacy, 1)
	assert.Equal(t, int64(900), legacy[0].Number)
	stored, err := models.FindFactoryVelocityRepositorySync(db, factory.ID, repo)
	require.NoError(t, err)
	later := now.Add(time.Hour)
	target.SyncedRepository, target.SyncedAt, target.BackfilledFrom = stored.Repository, stored.SyncedAt, stored.BackfilledFrom
	assert.True(t, velocitySyncWindow(target, later).Equal(later.AddDate(0, 0, -7)), "a capped first read must not repeatedly fetch 60 days")
	assert.False(t, stored.SyncInProgress(), "a capped closed PR read must not hide the People report")
	assert.NotNil(t, stored.SyncedAt)
	assert.Nil(t, stored.PRSyncedAt, "a deferred PR read does not mark history complete")
}
