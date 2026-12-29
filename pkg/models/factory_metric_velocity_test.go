package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func connectVelocityRepository(t *testing.T, db *gorm.DB, workspace *Factory, host string) *Integration {
	t.Helper()
	integration := NewIntegration(uuid.New(), workspace.OrganizationID, ProviderGitHub, host, map[string]any{"host": host})
	integration.State = IntegrationStateReady
	integration.Properties = datatypes.NewJSONSlice([]core.IntegrationPropertyDefinition{{Name: "authMethod", Value: "app"}})
	require.NoError(t, db.Create(integration).Error)
	id, repo := integration.ID.String(), "Example/Repo"
	require.NoError(t, workspace.UpdateOnboarding(db, FactoryOnboardingPatch{VCSIntegrationID: &id, AppRepository: &repo}))
	return integration
}

func TestFactoryVelocityPRSyncAndAttribution(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	_, user, workspace := setupFactoryWithUser(t, "velocity-pr")
	connection := connectVelocityRepository(t, db, workspace, "github.com")
	now := time.Now().UTC().Truncate(time.Microsecond)
	start := now.AddDate(0, 0, -10)
	read := func() *FactoryMetricPRActivity {
		t.Helper()
		activity, err := workspace.LoadMetricPRActivity(db, start, now.Add(time.Hour), "github.com")
		require.NoError(t, err)
		require.NotNil(t, activity)
		return activity
	}
	require.True(t, read().Pending)
	const repo = "example/repo"
	claim := func() *FactoryVelocitySync {
		t.Helper()
		sync, err := ClaimFactoryVelocitySync(db, workspace.ID, now.Add(time.Hour), repo)
		require.NoError(t, err)
		require.NotNil(t, sync)
		return sync
	}
	store := func(sync *FactoryVelocitySync, rows []FactoryVelocityPR, page int) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := sync.LockClaim(tx, connection.ID); err != nil {
				return err
			}
			if err := sync.StorePullRequests(tx, "github.com", rows, now, page, nil); err != nil {
				return err
			}
			return sync.RecordSuccess(tx, repo, now, start)
		}))
	}
	pr := FactoryVelocityPR{FactoryID: workspace.ID, Repository: repo, Number: 7, OpenedAt: start, UpdatedAt: now, CreatedByApp: true}
	old := pr
	old.Number, old.OpenedAt, old.MergedAt = 8, now.AddDate(0, 0, -181), &now
	expired := old
	expired.Number, expired.MergedAt = 9, nil
	store(claim(), []FactoryVelocityPR{pr, old, expired}, 4)
	var numbers []int64
	require.NoError(t, db.Model(&FactoryVelocityPR{}).Where("factory_id = ?", workspace.ID).Pluck("number", &numbers).Error)
	require.ElementsMatch(t, []int64{7, 8}, numbers)
	require.True(t, read().Incomplete)
	next := claim()
	require.Equal(t, 4, next.PRNextPage)
	require.True(t, next.PRSyncedAt.Equal(now))
	pr.UpdatedAt, pr.ClosedAt = start, &start // Older page must not overwrite a newer state.
	store(next, []FactoryVelocityPR{pr}, 0)
	activity := read()
	require.False(t, activity.Incomplete)
	require.Len(t, activity.PRs, 2)
	for _, row := range activity.PRs {
		require.Nil(t, row.TaskID)
		require.Nil(t, row.ClosedAt)
	}

	// Linking a PR after the sync must reclassify the same repository row.
	origin := OriginFromImportedIntakeItem("https://github.com/example/repo/pull/7", "Imported")
	task, err := workspace.CreateWorkOrderWithOrigin(db, "Imported", "", &user, nil, nil, origin)
	require.NoError(t, err)
	imported, err := task.CreatePullRequest(db, FactoryPullRequestParams{URL: origin.URL})
	require.NoError(t, err)
	edited := origin.URL + "?tab=files"
	require.NoError(t, imported.Update(db, FactoryPullRequestPatch{URL: &edited}))
	_, err = task.CreatePullRequest(db, FactoryPullRequestParams{URL: "https://www.github.com/example/repo/pull/8"})
	require.NoError(t, err)
	activity = read()
	require.Len(t, activity.PRs, 2)
	for _, row := range activity.PRs {
		require.Equal(t, &task.ID, row.TaskID)
		require.Equal(t, row.OpenedAt.Equal(start), row.Imported)
	}
	require.NoError(t, ReconcileFactoryVelocityRepositories(db, workspace.ID, nil))
	require.Empty(t, read().PRs)
}

func TestFactoryVelocityPRConnectionChanges(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	_, user, workspace := setupFactoryWithUser(t, "velocity-connection")
	connectVelocityRepository(t, db, workspace, "github.com")
	task, err := workspace.CreateWorkOrder(db, "Deploy", "", &user, nil, nil)
	require.NoError(t, err)
	_, err = task.CreatePullRequest(db, FactoryPullRequestParams{URL: "https://github.com/example/repo/pull/7"})
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	const repo = "example/repo"
	store := func(host string, number int64) {
		t.Helper()
		sync, err := ClaimFactoryVelocitySync(db, workspace.ID, now.Add(time.Hour), repo)
		require.NoError(t, err)
		require.NotNil(t, sync)
		row := FactoryVelocityPR{FactoryID: workspace.ID, Repository: repo, Number: number, OpenedAt: now, UpdatedAt: now}
		require.NoError(t, sync.StorePullRequests(db, host, []FactoryVelocityPR{row}, now, 0, nil))
		require.NoError(t, sync.RecordSuccess(db, repo, now, now.AddDate(0, 0, -60)))
	}
	read := func() *FactoryMetricPRActivity {
		t.Helper()
		activity, err := workspace.LoadMetricPRActivity(db, now.Add(-time.Hour), now.Add(time.Hour), "acme.ghe.com")
		require.NoError(t, err)
		require.NotNil(t, activity)
		return activity
	}
	store("github.com", 8)
	merge := NewFactoryVelocityRepositoryMerge(workspace.OrganizationID, workspace.ID, repo, 8, FactoryVelocityMergeSourcePeople, now)
	require.NoError(t, db.Create(&merge).Error)
	t.Run("host changed before the next sync", func(t *testing.T) {
		activity := read()
		require.True(t, activity.Pending)
		require.Empty(t, activity.PRs)
	})
	connectVelocityRepository(t, db, workspace, "acme.ghe.com")
	t.Run("new connection starts without the previous sync", func(t *testing.T) {
		activity := read()
		require.True(t, activity.Pending)
		require.Empty(t, activity.PRs)
	})
	store("acme.ghe.com", 7)
	t.Run("same number on a different host has no task", func(t *testing.T) {
		activity := read()
		require.Len(t, activity.PRs, 1)
		require.Nil(t, activity.PRs[0].TaskID)
	})
	var preserved FactoryVelocityRepositoryMerge
	require.NoError(t, db.First(&preserved, merge.ID).Error, "changing the connection must preserve legacy merge history")
}

func TestFactoryLoadMetricVelocity(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, workspace := setupFactoryWithUser(t, "metric-velocity")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	other, err := CreateFactory(db, org.ID, "Other workspace", "", "")
	require.NoError(t, err)
	foreign, err := other.CreateWorkOrder(db, "Unrelated", "", &user, nil, nil)
	require.NoError(t, err)

	// Only PR activity falls in this period. The task already closed.
	from := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	until := from.Add(time.Hour)
	origin := OriginFromImportedIntakeItem("https://github.com/example/repo/pull/7", "Imported")
	task, err := workspace.CreateWorkOrderWithOrigin(db, "Imported", "", &user, []uuid.UUID{user}, nil, origin)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Security"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	_, err = task.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
	require.NoError(t, err)
	imported, err := task.CreatePullRequest(db, FactoryPullRequestParams{
		URL: origin.URL, State: FactoryPullRequestStateMerged, MergedAt: &from,
	})
	require.NoError(t, err)
	editedURL := "https://github.com/example/renamed-repo/pull/7?tab=files"
	require.NoError(t, imported.Update(db, FactoryPullRequestPatch{URL: &editedURL}))
	closed := from.Add(time.Minute)
	_, err = task.CreatePullRequest(db, FactoryPullRequestParams{
		URL: "https://www.github.com/example/repo/pull/8", State: FactoryPullRequestStateClosed, ClosedAt: &closed,
	})
	require.NoError(t, err)
	_, err = task.CreatePullRequest(db, FactoryPullRequestParams{
		URL: "https://github.com/example/repo/pull/9", State: FactoryPullRequestStateMerged, MergedAt: &until,
	})
	require.NoError(t, err)
	_, err = task.Close(db, FactoryWorkOrderResultCompleted, &user)
	require.NoError(t, err)
	_, err = foreign.CreatePullRequest(db, FactoryPullRequestParams{
		URL: "https://github.com/example/repo/pull/10", State: FactoryPullRequestStateMerged, MergedAt: &from,
	})
	require.NoError(t, err)

	data, err := workspace.LoadMetricVelocity(db, from, until, true, nil)
	require.NoError(t, err)
	require.Len(t, data.Tasks, 1)
	row := data.Tasks[0]
	require.Equal(t, task.ID, row.ID)
	require.Equal(t, "GitHub pull requests", row.Source)
	require.Len(t, row.Owners, 1)
	require.Equal(t, user, row.Owners[0].ID)
	require.Equal(t, []string{"Security"}, row.Labels)
	require.GreaterOrEqual(t, len(row.Events), 2)
	require.Equal(t, FactoryWorkOrderStateOpen, row.Events[len(row.Events)-2].State)
	require.Equal(t, FactoryWorkOrderResultCompleted, row.Events[len(row.Events)-1].Result)
	require.Len(t, data.PullRequests, 2)
	for _, pr := range data.PullRequests {
		require.Equal(t, task.ID, pr.TaskID)
		require.True(t, pr.CreatedAt.Before(from))
		if pr.Imported {
			require.NotNil(t, pr.MergedAt)
			require.True(t, pr.MergedAt.Equal(from))
		} else {
			require.Len(t, pr.Closures, 1)
			require.True(t, pr.Closures[0].Equal(closed))
		}
	}

	before, err := workspace.LoadMetricVelocity(db, from.Add(-2*time.Hour), from, false, nil)
	require.NoError(t, err)
	require.Len(t, before.Tasks, 1)
	require.Empty(t, before.Tasks[0].Labels)
	require.Len(t, before.PullRequests, 3)
	for _, pr := range before.PullRequests {
		require.Nil(t, pr.MergedAt)
		require.Empty(t, pr.Closures)
	}
}

func TestFactoryLoadMetricVelocityKeepsPRReclosures(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	_, user, f := setupFactoryWithUser(t, "velocity-reclosure")
	connectVelocityRepository(t, db, f, "github.com")
	task, err := f.CreateWorkOrder(db, "Update docs", "", &user, nil, nil)
	require.NoError(t, err)
	pr, err := task.CreatePullRequest(db, FactoryPullRequestParams{URL: "https://github.com/example/repo/pull/7"})
	require.NoError(t, err)
	linkedAt := pr.CreatedAt
	closed, open := FactoryPullRequestStateClosed, FactoryPullRequestStateOpen
	first := linkedAt.Add(time.Minute)
	require.NoError(t, pr.Update(db, FactoryPullRequestPatch{State: &closed, ClosedAt: &first}))
	require.NoError(t, pr.Update(db, FactoryPullRequestPatch{State: &open}))
	require.NoError(t, pr.Update(db, FactoryPullRequestPatch{State: &closed}))
	title := "New title"
	require.NoError(t, pr.Update(db, FactoryPullRequestPatch{Title: &title}))
	require.True(t, pr.ClosedAt.Equal(first))

	var updates []FactoryWorkOrderEvent
	require.NoError(t, db.Where("work_order_id = ? AND type = ?", task.ID, factory.EventTypeOrderPullRequestUpdated).
		Order("created_at, id").Find(&updates).Error)
	require.Len(t, updates, 4)
	second := linkedAt.Add(2 * time.Hour).Truncate(time.Microsecond)
	sync, err := ClaimFactoryVelocitySync(db, f.ID, time.Now(), "example/repo")
	require.NoError(t, err)
	require.NotNil(t, sync)
	snapshot := FactoryVelocityPR{FactoryID: f.ID, Repository: "example/repo", Number: 7, OpenedAt: linkedAt, UpdatedAt: second, ClosedAt: &second}
	require.NoError(t, sync.StorePullRequests(db, "github.com", []FactoryVelocityPR{snapshot}, second, 0, nil))
	for i, at := range []time.Time{linkedAt.Add(time.Second), first.Add(time.Second), second, second.Add(time.Minute)} {
		require.NoError(t, db.Model(&updates[i]).UpdateColumn("created_at", at).Error)
	}
	read := func(until time.Time) *FactoryMetricVelocityData {
		t.Helper()
		activity, err := f.LoadMetricPRActivity(db, linkedAt, until, "github.com")
		require.NoError(t, err)
		data, err := f.LoadMetricVelocity(db, linkedAt, until, false, activity)
		require.NoError(t, err)
		require.Len(t, data.PullRequests, 1)
		require.NotNil(t, data.PRActivity)
		require.Len(t, data.PRActivity.PRs, 1)
		return data
	}
	// The first closure uses the provider timestamp, then the PR reopens.
	// The final title edit must not move the second closure.
	for _, tc := range []struct {
		until  time.Time
		closed bool
	}{
		{first, false},
		{first.Add(time.Second), true},
		{second, false},
		{second.Add(time.Second), true},
	} {
		data := read(tc.until)
		require.Equal(t, tc.closed, data.PullRequests[0].ClosedAtEnd, "cutoff %s", tc.until)
		at := data.PRActivity.PRs[0].ClosedAt
		require.Equal(t, tc.closed, at != nil && at.Before(tc.until), "GitHub cutoff %s", tc.until)
	}
	// GitHub can reopen a PR without a corresponding task event.
	reopened := second.Add(time.Hour)
	snapshot.UpdatedAt, snapshot.ClosedAt = reopened, nil
	require.NoError(t, sync.StorePullRequests(db, "github.com", []FactoryVelocityPR{snapshot}, reopened, 0, nil))
	require.NotNil(t, read(reopened).PRActivity.PRs[0].ClosedAt)
	require.Nil(t, read(reopened.Add(time.Second)).PRActivity.PRs[0].ClosedAt)
	for _, closure := range []time.Time{first, second} {
		data, err := f.LoadMetricVelocity(db, closure.Add(-time.Second), closure.Add(time.Hour), false, nil)
		require.NoError(t, err)
		require.Len(t, data.PullRequests, 1)
		row := data.PullRequests[0]
		require.True(t, row.CreatedAt.Equal(linkedAt))
		require.Len(t, row.Closures, 1)
		require.True(t, row.Closures[0].Equal(closure))
	}
}

func TestFactoryLoadMetricVelocityRetainsCycleContext(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	_, user, workspace := setupFactoryWithUser(t, "velocity-history")
	task, err := workspace.CreateWorkOrder(db, "Retry delivery", "", &user, []uuid.UUID{user}, nil)
	require.NoError(t, err)
	open := func() {
		t.Helper()
		_, err := task.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
		require.NoError(t, err)
	}

	open()
	start, err := task.StartAttribution(db)
	require.NoError(t, err)
	require.NotNil(t, start)
	_, err = task.Close(db, FactoryWorkOrderResultFailed, &user)
	require.NoError(t, err)
	open()
	_, err = task.Close(db, FactoryWorkOrderResultCompleted, &user)
	require.NoError(t, err)

	from := time.Now().UTC().Truncate(time.Microsecond)
	open()
	until := time.Now().UTC().Truncate(time.Microsecond)
	_, err = task.Close(db, FactoryWorkOrderResultCompleted, &user)
	require.NoError(t, err)

	// The retry does not reset the cycle. The preceding completion is needed
	// to count the reopen, and the later close belongs to the next period.
	data, err := workspace.LoadMetricVelocity(db, from, until, false, nil)
	require.NoError(t, err)
	require.Len(t, data.Tasks, 1)
	// The creation cohort uses the current outcome, even after the event cutoff.
	require.Equal(t, FactoryWorkOrderStateClosed, data.Tasks[0].State)
	require.Equal(t, FactoryWorkOrderResultCompleted, data.Tasks[0].Result)
	events := data.Tasks[0].Events
	require.Len(t, events, 3)
	require.True(t, events[0].At.Equal(start.StartedAt))
	require.Equal(t, FactoryWorkOrderResultCompleted, events[1].Result)
	require.Equal(t, FactoryWorkOrderStateOpen, events[2].State)
	require.False(t, events[2].At.Before(from))
}
