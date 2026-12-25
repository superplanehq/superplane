package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
)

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
	_, err = task.CreatePullRequest(db, FactoryPullRequestParams{
		URL: origin.URL, State: FactoryPullRequestStateMerged, MergedAt: &from,
	})
	require.NoError(t, err)
	closed := from.Add(time.Minute)
	_, err = task.CreatePullRequest(db, FactoryPullRequestParams{
		URL: "https://github.com/example/repo/pull/8", State: FactoryPullRequestStateClosed, ClosedAt: &closed,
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

	data, err := workspace.LoadMetricVelocity(db, from, until, true)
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
			require.NotNil(t, pr.ClosedAt)
			require.True(t, pr.ClosedAt.Equal(closed))
		}
	}

	before, err := workspace.LoadMetricVelocity(db, from.Add(-2*time.Hour), from, false)
	require.NoError(t, err)
	require.Len(t, before.Tasks, 1)
	require.Empty(t, before.Tasks[0].Labels)
	require.Len(t, before.PullRequests, 3)
	for _, pr := range before.PullRequests {
		require.Nil(t, pr.MergedAt)
		require.Nil(t, pr.ClosedAt)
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
	data, err := workspace.LoadMetricVelocity(db, from, until, false)
	require.NoError(t, err)
	require.Len(t, data.Tasks, 1)
	events := data.Tasks[0].Events
	require.Len(t, events, 3)
	require.True(t, events[0].At.Equal(start.StartedAt))
	require.Equal(t, FactoryWorkOrderResultCompleted, events[1].Result)
	require.Equal(t, FactoryWorkOrderStateOpen, events[2].State)
	require.False(t, events[2].At.Before(from))
}
