package models_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func Test__FactoryVelocityRepositoryMerge__ReplaceIsIdempotent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	now := time.Now()
	from := now.Add(-48 * time.Hour)
	to := now.Add(time.Hour)

	merge := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, "Example/Repo", 7, models.FactoryVelocityMergeSourcePeople, now.Add(-time.Hour))
	merge.AuthorLogin = "octocat"

	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, factory.ID, models.ProviderGitHub, from, to, []models.FactoryVelocityRepositoryMerge{merge}))
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, factory.ID, models.ProviderGitHub, from, to, []models.FactoryVelocityRepositoryMerge{merge}))

	stored, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, from, to)
	require.NoError(t, err)
	require.Len(t, stored, 1, "re-syncing a window must not duplicate a merge")
	assert.Equal(t, "example/repo", stored[0].Repository, "the repository is stored lowercase so lookups match")
	assert.Equal(t, int64(7), stored[0].Number)
	assert.Equal(t, "octocat", stored[0].AuthorLogin)
}

func Test__FactoryVelocityRepositoryMerge__ReplaceOnlyTouchesItsWindow(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	now := time.Now()
	old := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, "example/repo", 1, models.FactoryVelocityMergeSourcePeople, now.Add(-30*24*time.Hour))
	old.AuthorLogin = "octocat"
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(
		db, factory.ID, models.ProviderGitHub, now.Add(-60*24*time.Hour), now, []models.FactoryVelocityRepositoryMerge{old},
	))

	// A later sync recomputes only the last two days, and must leave history alone.
	recent := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, "example/repo", 2, models.FactoryVelocityMergeSourcePeople, now.Add(-time.Hour))
	recent.AuthorLogin = "hubber"
	other := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, "example/other", 2, models.FactoryVelocityMergeSourcePeople, now.Add(-2*time.Hour))
	require.NoError(t, db.Create(&other).Error)
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(
		db, factory.ID, models.ProviderGitHub, now.Add(-48*time.Hour), now.Add(time.Hour), []models.FactoryVelocityRepositoryMerge{recent},
	))

	stored, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, now.Add(-60*24*time.Hour), now.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, stored, 3)
	assert.Equal(t, int64(1), stored[0].Number, "the merge outside the recomputed window survives")
	assert.Equal(t, "example/other", stored[1].Repository, "another repository's history survives")
	assert.Equal(t, int64(2), stored[2].Number)
}

func Test__FactoryVelocityRepositoryMerge__ReplaceDropsMergesThatBecameSuperPlanes(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	now := time.Now()
	from := now.Add(-48 * time.Hour)
	to := now.Add(time.Hour)

	merge := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, "example/repo", 9, models.FactoryVelocityMergeSourcePeople, now.Add(-time.Hour))
	merge.AuthorLogin = "octocat"
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, factory.ID, models.ProviderGitHub, from, to, []models.FactoryVelocityRepositoryMerge{merge}))

	// The next sync recognizes the pull request as SuperPlane's and omits it.
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, factory.ID, models.ProviderGitHub, from, to, nil))

	stored, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, from, to)
	require.NoError(t, err)
	assert.Empty(t, stored, "a merge reclassified as SuperPlane work stops counting as people output")
}

func Test__ListFactoryPullRequestNumbers__IgnoresStateAndRepositoryCase(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(db, "order", "", nil, nil, nil)
	require.NoError(t, err)

	_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL:   "https://github.com/example/repo/pull/4",
		State: models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)

	mergedAt := time.Now().Add(-time.Hour)
	_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL:      "https://github.com/example/repo/pull/5",
		State:    models.FactoryPullRequestStateMerged,
		MergedAt: &mergedAt,
	})
	require.NoError(t, err)

	numbers, err := models.ListFactoryPullRequestNumbers(db, factory.ID, "Example/Repo", models.ProviderGitHub, "github.com")
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{4, 5}, numbers,
		"an open pull request is still SuperPlane's, so its merge must not count as people output")
	numbers, err = models.ListFactoryPullRequestNumbers(db, factory.ID, "Example/Repo", models.ProviderGitHub, "acme.ghe.com")
	require.NoError(t, err)
	assert.Empty(t, numbers)
}

func Test__ListFactoryVelocityRepositoryMerges__ExcludesOnlyThePRLinkedAfterSync(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	first, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	second, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	now := time.Now()
	from := now.Add(-48 * time.Hour)
	to := now.Add(time.Hour)

	mine := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, first.ID, "example/repo", 1, models.FactoryVelocityMergeSourcePeople, now.Add(-time.Hour))
	mine.AuthorLogin = "octocat"
	theirs := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, second.ID, "example/repo", 1, models.FactoryVelocityMergeSourcePeople, now.Add(-time.Hour))
	theirs.AuthorLogin = "hubber"

	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, first.ID, models.ProviderGitHub, from, to, []models.FactoryVelocityRepositoryMerge{mine}))
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, second.ID, models.ProviderGitHub, from, to, []models.FactoryVelocityRepositoryMerge{theirs}))

	stored, err := models.ListFactoryVelocityRepositoryMerges(db, first.ID, from, to)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, "octocat", stored[0].AuthorLogin)

	otherRepo := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, first.ID, "example/other", 1, models.FactoryVelocityMergeSourcePeople, mine.MergedAt)
	otherPR := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, first.ID, mine.Repository, 2, models.FactoryVelocityMergeSourcePeople, mine.MergedAt)
	bitbucket := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, first.ID, mine.Repository, 1, models.FactoryVelocityMergeSourcePeople, mine.MergedAt)
	bitbucket.Provider = models.ProviderBitbucket
	require.NoError(t, db.Create(&[]models.FactoryVelocityRepositoryMerge{otherRepo, otherPR, bitbucket}).Error)

	// A task can start tracking an older merge outside the next sync window.
	order, err := first.CreateWorkOrder(db, "order", "", nil, nil, nil)
	require.NoError(t, err)
	_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL:      "https://github.com/Example/Repo/pull/1",
		State:    models.FactoryPullRequestStateMerged,
		MergedAt: &mine.MergedAt,
	})
	require.NoError(t, err)
	checkRemaining := func() {
		t.Helper()
		rows, err := models.ListFactoryVelocityRepositoryMerges(db, first.ID, from, to)
		require.NoError(t, err)
		var ids []uuid.UUID
		for _, merge := range rows {
			ids = append(ids, merge.ID)
		}
		assert.ElementsMatch(t, []uuid.UUID{otherRepo.ID, otherPR.ID, bitbucket.ID}, ids)
	}
	checkRemaining()
	stored, err = models.ListFactoryVelocityRepositoryMerges(db, second.ID, from, to)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, theirs.ID, stored[0].ID)

	// A task from a different GitHub host must not hide the current host's PR.
	sync, err := models.ClaimFactoryVelocitySync(db, first.ID, now, mine.Repository)
	require.NoError(t, err)
	require.NotNil(t, sync)
	require.NoError(t, db.Model(sync).UpdateColumn("pr_host", "github.com").Error)
	_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL:        "https://enterprise.example.com/example/repo/pull/2",
		Repository: otherPR.Repository,
		Number:     otherPR.Number,
		State:      models.FactoryPullRequestStateMerged,
		MergedAt:   &otherPR.MergedAt,
	})
	require.NoError(t, err)
	checkRemaining()
}

func Test__DeleteFactoryVelocityRepositoryMerges(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	now := time.Now()
	merge := models.NewFactoryVelocityRepositoryMerge(r.Organization.ID, factory.ID, "example/repo", 1, models.FactoryVelocityMergeSourcePeople, now.Add(-time.Hour))
	merge.AuthorLogin = "octocat"
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(
		db, factory.ID, models.ProviderGitHub, now.Add(-48*time.Hour), now.Add(time.Hour), []models.FactoryVelocityRepositoryMerge{merge},
	))

	require.NoError(t, models.DeleteFactoryVelocityRepositoryMerges(db, factory.ID))

	stored, err := models.ListFactoryVelocityRepositoryMerges(db, factory.ID, now.Add(-48*time.Hour), now.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, stored)
}

func Test__FactoryVelocitySync__ClaimIsExclusiveUntilTheLeaseExpires(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	// The worker offers "claimable if untouched since now minus the lease".
	horizon := time.Now().Add(-15 * time.Minute)

	claimed, err := models.ClaimFactoryVelocitySync(db, factory.ID, horizon)
	require.NoError(t, err)
	require.NotNil(t, claimed, "the first worker takes the workspace")

	again, err := models.ClaimFactoryVelocitySync(db, factory.ID, horizon)
	require.NoError(t, err)
	assert.Nil(t, again, "a second worker must not sync the same workspace")

	expired, err := models.ClaimFactoryVelocitySync(db, factory.ID, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.NotNil(t, expired, "an expired lease releases the workspace")
}

func Test__FactoryVelocitySync__RecordErrorKeepsTheWatermark(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, time.Now())
	require.NoError(t, err)

	syncedAt := time.Now().Add(-time.Hour)
	backfilledFrom := syncedAt.Add(-60 * 24 * time.Hour)
	require.NoError(t, sync.RecordSuccess(db, "example/repo", syncedAt, backfilledFrom))
	require.NoError(t, sync.RecordError(db, "GitHub is unavailable"))

	stored, err := models.FindFactoryVelocitySync(db, factory.ID)
	require.NoError(t, err)
	assert.Equal(t, "GitHub is unavailable", stored.Error)
	require.NotNil(t, stored.SyncedAt)
	assert.WithinDuration(t, syncedAt, *stored.SyncedAt, time.Second,
		"a failure must not move the watermark, so the next tick retries the same window")
}

func Test__FactoryVelocitySync__RecordSuccessClearsTheError(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, time.Now())
	require.NoError(t, err)
	require.NoError(t, sync.RecordError(db, "GitHub is unavailable"))

	now := time.Now()
	require.NoError(t, sync.RecordSuccess(db, "example/repo", now, now.Add(-60*24*time.Hour)))

	stored, err := models.FindFactoryVelocitySync(db, factory.ID)
	require.NoError(t, err)
	assert.Empty(t, stored.Error)
	assert.Equal(t, "example/repo", stored.Repository)
	assert.True(t, stored.CoversRepository("Example/Repo"), "the repository match ignores case")
}

// allSyncTargets is a limit large enough that no workspace of this test hides
// behind the workspaces other tests created. Every workspace with a repository
// is a target, and an unsynced one sorts first, so a tight limit would test the
// page size instead of the filter.
const allSyncTargets = 10000

func Test__ListFactoryVelocitySyncTargets__NeedsIntegrationAndRepository(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	bare, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	ready, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	integrationID := uuid.New().String()
	repository := "example/repo"
	err = ready.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID,
		AppRepository:    &repository,
	})
	require.NoError(t, err)

	targets, err := models.ListFactoryVelocitySyncTargets(db, time.Now(), time.Now(), allSyncTargets)
	require.NoError(t, err)

	byFactory := make(map[uuid.UUID]models.FactoryVelocitySyncTarget, len(targets))
	for _, target := range targets {
		byFactory[target.FactoryID] = target
	}

	assert.NotContains(t, byFactory, bare.ID, "a workspace without a repository has nothing to sync")
	target, ok := byFactory[ready.ID]
	require.True(t, ok)
	assert.Equal(t, repository, target.Repository)
	assert.Equal(t, integrationID, target.IntegrationID.String())
	assert.Nil(t, target.SyncedAt)
	assert.Empty(t, target.SyncedRepository)
}

func Test__ListFactoryVelocitySyncTargets__SkipsFreshAndClaimedWorkspaces(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	integrationID := uuid.New().String()
	repository := "example/repo"
	err = factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID,
		AppRepository:    &repository,
	})
	require.NoError(t, err)

	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, time.Now())
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, sync.RecordSuccess(db, repository, now, now.Add(-60*24*time.Hour)))

	fresh, err := models.ListFactoryVelocitySyncTargets(db, now, now.Add(-15*time.Minute), allSyncTargets)
	require.NoError(t, err)
	assert.NotContains(t, factoryIDs(fresh), factory.ID, "a workspace synced a moment ago waits its turn")

	contextRepo, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{Repository: "example/other", Access: models.FactoryContextRepoAccessWrite})
	require.NoError(t, err)
	targets, err := models.ListFactoryVelocitySyncTargets(db, now, now.Add(-15*time.Minute), allSyncTargets)
	require.NoError(t, err)
	var workspaceTargets []models.FactoryVelocitySyncTarget
	for _, target := range targets {
		if target.FactoryID == factory.ID {
			workspaceTargets = append(workspaceTargets, target)
		}
	}
	require.Len(t, workspaceTargets, 1, "a new context repository backfills even when the primary is fresh")
	assert.Equal(t, "example/other", workspaceTargets[0].Repository)
	assert.Nil(t, workspaceTargets[0].SyncedAt)
	require.NoError(t, db.Model(contextRepo).Update("enabled", false).Error)

	due, err := models.ListFactoryVelocitySyncTargets(db, now.Add(time.Hour), now.Add(time.Hour), allSyncTargets)
	require.NoError(t, err)
	assert.Contains(t, factoryIDs(due), factory.ID)
}

func Test__ListFactoryVelocitySyncTargets__RefreshesCompletedGitHubSnapshotsEveryThirtyMinutes(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	now := time.Now().UTC().Truncate(time.Second)
	integrationID := uuid.New().String()
	create := func(provider string, nextPage int) uuid.UUID {
		t.Helper()
		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		repo := "example/repo"
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			VCSIntegrationID: &integrationID, VCSProvider: &provider, AppRepository: &repo,
		}))
		sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repo)
		require.NoError(t, err)
		require.NotNil(t, sync)
		require.NoError(t, sync.StorePullRequests(db, nil, now, nextPage, nil))
		require.NoError(t, sync.RecordSuccess(db, repo, now, now.AddDate(0, 0, -60)))
		return factory.ID
	}
	complete := create("", 0)
	backfill := create(models.ProviderGitHub, 51)
	switched := create(models.ProviderBitbucket, 0)
	due := func(elapsed time.Duration) []uuid.UUID {
		t.Helper()
		tick := now.Add(elapsed)
		targets, err := models.ListFactoryVelocitySyncTargets(db, tick, tick.Add(-15*time.Minute), allSyncTargets)
		require.NoError(t, err)
		return factoryIDs(targets)
	}
	early := due(20 * time.Minute)
	assert.NotContains(t, early, complete)
	assert.Contains(t, early, backfill, "a partial snapshot can resume when its lease expires")
	assert.Contains(t, early, switched, "a prior GitHub sync must not delay Bitbucket")
	assert.Contains(t, due(30*time.Minute), complete)

	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactoryMetrics))
	assert.Contains(t, due(20*time.Minute), complete, "turning off Metrics restores the normal schedule")
}

func Test__FindFactoryVelocitySyncTarget(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	bare, err := models.FindFactoryVelocitySyncTarget(db, factory.ID)
	require.NoError(t, err)
	assert.Nil(t, bare, "a workspace without a repository has nothing to sync")

	integrationID := uuid.New().String()
	repository := "example/repo"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &integrationID,
		AppRepository:    &repository,
	}))

	// A workspace synced a moment ago is not due, but a user asking for a fresh
	// read must still find it.
	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, time.Now())
	require.NoError(t, err)
	sync.SyncState = models.FactoryVelocitySyncStateCatchUp
	now := time.Now()
	require.NoError(t, sync.RecordProgress(db, repository, now.Add(-60*24*time.Hour), now))

	target, err := models.FindFactoryVelocitySyncTarget(db, factory.ID)
	require.NoError(t, err)
	require.NotNil(t, target)
	assert.Equal(t, repository, target.Repository)
	assert.Equal(t, integrationID, target.IntegrationID.String())
	assert.Equal(t, repository, target.SyncedRepository)
	assert.Equal(t, models.FactoryVelocitySyncStateCatchUp, target.SyncState,
		"the scheduled sync must resume the pending catch-up")

	missing, err := models.FindFactoryVelocitySyncTarget(db, uuid.New())
	require.NoError(t, err)
	assert.Nil(t, missing)
}

func Test__ListFactoryVelocitySyncTargets__LimitsOnlyAvailableRepositories(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	integrationID := uuid.New().String()
	repository := "example/repo"
	now := time.Now()
	for i := range 201 {
		key := fmt.Sprintf("VA%c%c", 'A'+i/26, 'A'+i%26)
		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", key)
		require.NoError(t, err)
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID, AppRepository: &repository}))
		sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repository)
		require.NoError(t, err)
		require.NoError(t, sync.RecordError(db, "provider unavailable"))
	}
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID, AppRepository: &repository}))
	sync, err := models.ClaimFactoryVelocitySync(db, factory.ID, now, repository)
	require.NoError(t, err)
	require.NoError(t, sync.RecordSuccess(db, repository, now, now.AddDate(0, 0, -60)))
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{Repository: "example/context", Access: models.FactoryContextRepoAccessWrite})
	require.NoError(t, err)

	queryRows := &velocityQueryRows{Interface: db.Logger}
	targets, err := models.ListFactoryVelocitySyncTargets(db.Session(&gorm.Session{Logger: queryRows}), now, now.Add(-15*time.Minute), 1)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, factory.ID, targets[0].FactoryID)
	assert.Equal(t, "example/context", targets[0].Repository)
	assert.LessOrEqual(t, queryRows.maxRows, int64(200), "candidate reads stay bounded even when the first page is unavailable")
}

type velocityQueryRows struct {
	logger.Interface
	maxRows int64
}

func (l *velocityQueryRows) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	sql, rows := query()
	l.maxRows = max(l.maxRows, rows)
	l.Interface.Trace(ctx, begin, func() (string, int64) { return sql, rows }, err)
}

func factoryIDs(targets []models.FactoryVelocitySyncTarget) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(targets))
	for _, target := range targets {
		ids = append(ids, target.FactoryID)
	}
	return ids
}
