package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func TestFactoryMetricVelocityGroupsTokenPRsDuringBackfill(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	task := models.FactoryMetricVelocityTask{ID: uuid.New(), CreatedAt: from}
	merged := from.Add(time.Hour)
	data := &models.FactoryMetricVelocityData{
		Tasks:      []models.FactoryMetricVelocityTask{task},
		PRActivity: &models.FactoryMetricPRActivity{GroupLinked: true, Incomplete: true},
		PullRequests: []models.FactoryMetricVelocityPR{
			{TaskID: task.ID, CreatedAt: from, Imported: true, MergedAt: &merged},
			{TaskID: task.ID, CreatedAt: from},
		},
	}
	until := from.Add(24 * time.Hour)
	current := buildFactoryMetricVelocityReport(data, from, until, until, &pb.DescribeFactoryMetricVelocityRequest{}).Current
	require.NotNil(t, current.PrActivity.Linked)
	require.EqualValues(t, 1, current.Workspace.Status.Open)
	require.EqualValues(t, 1, current.Workspace.Status.Merged)
	require.Equal(t, current.Workspace.Status, current.Days[0].Workspace)
	require.Zero(t, current.Imported.Status.Merged)
}

func TestFactoryMetricVelocityRepositoryPRs(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	at := func(hours int) *time.Time {
		v := from.Add(time.Duration(hours) * time.Hour)
		return &v
	}
	task := models.FactoryMetricVelocityTask{ID: uuid.New(), CreatedAt: *at(-48), Labels: []string{"security"}}
	data := &models.FactoryMetricVelocityData{
		Tasks: []models.FactoryMetricVelocityTask{task},
		PRActivity: &models.FactoryMetricPRActivity{Repositories: []string{"owner/repo"}, PRs: []models.FactoryMetricRepositoryPR{
			{OpenedAt: from, TaskID: &task.ID, LinkedAt: at(2), MergedAt: at(3), ClosedAt: at(3)},
			{OpenedAt: *at(1), TaskID: &task.ID, LinkedAt: at(2), Imported: true, ClosedAt: at(5)},
			{OpenedAt: *at(1), ClosedAt: at(24)},
			// The comparison must not see a later import or merge.
			{OpenedAt: *at(-2), TaskID: &task.ID, LinkedAt: at(1), Imported: true, MergedAt: at(2)},
			// The first point includes merges over the preceding six days.
			{OpenedAt: *at(-240), MergedAt: at(-144)},
			{OpenedAt: *at(-240), MergedAt: at(-145)},
		}},
	}
	report := func(req *pb.DescribeFactoryMetricVelocityRequest) *pb.DescribeFactoryMetricVelocityResponse {
		return buildFactoryMetricVelocityReport(data, from, *at(24), *at(26), req)
	}
	result := report(&pb.DescribeFactoryMetricVelocityRequest{})
	current := result.Current.PrActivity
	require.NotNil(t, current)
	require.True(t, current.GithubAvailable)
	require.Len(t, current.Created, 1)
	require.Equal(t, 180.0, current.Created[0].MergeMinutes)
	require.False(t, current.Created[0].Closed)
	require.Len(t, current.Imported, 2)
	require.True(t, current.Imported[0].Closed)
	require.Len(t, current.Github, 2)
	require.False(t, current.Github[0].Closed)
	require.Equal(t, at(-144).Format(time.DateOnly), current.Github[1].Merged)
	require.Nil(t, result.Previous.PrActivity)
	previous := buildFactoryMetricVelocityReport(data, *at(-24), from, *at(26), &pb.DescribeFactoryMetricVelocityRequest{}).Current.PrActivity
	require.Empty(t, previous.Imported)
	require.Empty(t, previous.Github[0].Merged)
	require.Equal(t, at(-2).Format(time.DateOnly), previous.Github[0].Opened)

	filtered := report(&pb.DescribeFactoryMetricVelocityRequest{Labels: []string{"security"}}).Current.PrActivity
	require.False(t, filtered.GithubAvailable)
	require.Empty(t, filtered.Github)
	require.Equal(t, current.Created, filtered.Created)
	require.Equal(t, current.Imported, filtered.Imported)
	empty := report(&pb.DescribeFactoryMetricVelocityRequest{AutomationIds: []string{uuid.NewString()}}).Current.PrActivity
	require.NotNil(t, empty)
	require.Empty(t, empty.Created)
	require.Empty(t, empty.Imported)
	require.Empty(t, empty.Github)
	data.PRActivity.SyncedThrough = at(24).Add(-35 * time.Minute)
	require.False(t, report(&pb.DescribeFactoryMetricVelocityRequest{}).Current.PrActivity.GithubIncomplete)
	data.PRActivity.SyncedThrough = *at(20)
	stale := report(&pb.DescribeFactoryMetricVelocityRequest{})
	require.True(t, stale.Current.PrActivity.GithubIncomplete)
}

func TestFactoryMetricVelocityCycles(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	at := func(hours int) time.Time { return from.Add(time.Duration(hours) * time.Hour) }
	start := func(hours int) models.FactoryMetricVelocityEvent {
		return models.FactoryMetricVelocityEvent{At: at(hours), State: models.FactoryWorkOrderStateOpen}
	}
	done := func(hours int) models.FactoryMetricVelocityEvent {
		return models.FactoryMetricVelocityEvent{At: at(hours), State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultCompleted}
	}
	task := func(events ...models.FactoryMetricVelocityEvent) models.FactoryMetricVelocityTask {
		return models.FactoryMetricVelocityTask{ID: uuid.New(), CreatedAt: at(-4), Source: "GitHub issues", Events: events}
	}
	data := &models.FactoryMetricVelocityData{Tasks: []models.FactoryMetricVelocityTask{
		task(start(-3), done(-2), start(0), done(1), start(2), done(25)),
		task(start(0), done(2)),
		task(start(-1), done(1), start(26)), // Still open at the cutoff.
		task(done(27)),                      // Missing history must not become a zero-minute cycle.
		task(start(24), done(30)),           // Exactly at the cutoff.
	}}
	report := buildFactoryMetricVelocityReport(data, from, at(48), at(30), &pb.DescribeFactoryMetricVelocityRequest{})
	current := report.Current
	require.Len(t, current.Days, 2)
	assert.EqualValues(t, 2, current.Totals.Started)
	assert.EqualValues(t, 2, current.Totals.Reopened)
	assert.EqualValues(t, 3, current.Totals.Completed)
	assert.EqualValues(t, 2, current.Totals.TimedTasks)
	assert.Equal(t, 900.0, current.Totals.MedianCycleMinutes)
	assert.EqualValues(t, 1, current.Days[0].Totals.Completed)
	assert.Equal(t, 120.0, current.Days[0].Totals.MedianCycleMinutes)
	assert.Equal(t, 1680.0, current.Days[1].Totals.MedianCycleMinutes)
	require.Len(t, current.Sources, 1)
	assert.Equal(t, 900.0, current.Sources[0].Totals.MedianCycleMinutes)
	assert.EqualValues(t, 1, report.Previous.Totals.Completed)
	assert.Equal(t, 60.0, report.Previous.Totals.MedianCycleMinutes)
	assert.Empty(t, report.Previous.Sources)
}

func TestFactoryMetricVelocityOutcomes(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	secondDay := from.AddDate(0, 0, 1)
	until := from.AddDate(0, 0, 2)
	closed := func(result string, started bool) models.FactoryMetricVelocityTask {
		task := models.FactoryMetricVelocityTask{
			ID: uuid.New(), CreatedAt: from, State: models.FactoryWorkOrderStateClosed, Result: result,
		}
		if started {
			task.Events = append(task.Events, models.FactoryMetricVelocityEvent{At: from, State: models.FactoryWorkOrderStateOpen})
		}
		task.Events = append(task.Events, models.FactoryMetricVelocityEvent{
			At: from.Add(time.Hour), State: models.FactoryWorkOrderStateClosed, Result: result,
		})
		return task
	}
	rejectedThenStarted := closed(models.FactoryWorkOrderResultManualRejected, false)
	rejectedThenStarted.State, rejectedThenStarted.Result = models.FactoryWorkOrderStateOpen, ""
	rejectedThenStarted.Events = append(rejectedThenStarted.Events, models.FactoryMetricVelocityEvent{
		At: secondDay, State: models.FactoryWorkOrderStateOpen,
	})
	data := &models.FactoryMetricVelocityData{Tasks: []models.FactoryMetricVelocityTask{
		closed(models.FactoryWorkOrderResultArchived, false),
		closed(models.FactoryWorkOrderResultFailed, true),
		closed(models.FactoryWorkOrderResultRejected, false),
		closed(models.FactoryWorkOrderResultManualRejected, true),
		closed(models.FactoryWorkOrderResultPRClosed, true),
		rejectedThenStarted,
	}}
	report := buildFactoryMetricVelocityReport(data, from, until, until, &pb.DescribeFactoryMetricVelocityRequest{})
	totals := report.Current.Totals
	assert.EqualValues(t, 2, totals.Archived)
	assert.EqualValues(t, 1, totals.FailedTasks)
	assert.EqualValues(t, 2, totals.Rejected)
	assert.EqualValues(t, 2, totals.RejectedAfterStart)
	assert.EqualValues(t, 2, report.Current.Days[0].Totals.Rejected)
	assert.EqualValues(t, 2, report.Current.Days[0].Totals.RejectedAfterStart)
	assert.Zero(t, totals.TimedTasks)
	created := totals.GetCreatedTasks()
	require.NotNil(t, created)
	assert.EqualValues(t, 6, created.Total)
	assert.EqualValues(t, 1, created.Open)
	assert.EqualValues(t, 2, created.Archived)
	assert.EqualValues(t, 1, created.PrClosed)
	assert.EqualValues(t, 1, created.Rejected)
	assert.EqualValues(t, 1, created.Failed)
	require.Len(t, report.Current.People, 1)
	assert.Equal(t, "unassigned", report.Current.People[0].Id)
	require.Len(t, report.Current.Labels, 1)
	assert.Equal(t, "unlabeled", report.Current.Labels[0].Id)
}

func TestFactoryMetricVelocityCreatedTasks(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	until := from.AddDate(0, 0, 2)
	now := until.Add(time.Hour)
	complete := func(created, completed time.Time) models.FactoryMetricVelocityTask {
		return models.FactoryMetricVelocityTask{
			ID: uuid.New(), CreatedAt: created, Source: "Issues",
			State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultCompleted,
			Events: []models.FactoryMetricVelocityEvent{
				{At: completed, State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultCompleted},
			},
		}
	}
	data := &models.FactoryMetricVelocityData{Tasks: []models.FactoryMetricVelocityTask{
		complete(from.Add(-time.Hour), from),
		complete(from, from.Add(time.Hour)),
		complete(from, until), // Completed later, still part of the creation day's completion rate.
		{ID: uuid.New(), Source: "Issues", CreatedAt: from.AddDate(0, 0, 1), State: models.FactoryWorkOrderStateDraft, Labels: []string{"CI", "Security"}},
		complete(until, now),
	}}
	report := buildFactoryMetricVelocityReport(data, from, until, now, &pb.DescribeFactoryMetricVelocityRequest{})
	current := report.Current
	assert.Equal(t, now.Format(time.DateOnly), current.AsOf)
	assert.EqualValues(t, 2, current.Totals.Completed)
	assert.EqualValues(t, 3, current.Totals.GetCreatedTasks().GetTotal())
	assert.EqualValues(t, 2, current.Days[0].Totals.GetCreatedTasks().GetCompleted())
	assert.EqualValues(t, 1, current.Days[1].Totals.GetCreatedTasks().GetDraft())
	assert.EqualValues(t, 1, report.Previous.Totals.GetCreatedTasks().GetCompleted())
	assert.Zero(t, report.Previous.Totals.Completed)
	assert.True(t, current.Totals.GetCreatedTasks().GetOverlappingLabels())
	require.Len(t, current.Sources, 1)
	assert.EqualValues(t, 3, current.Sources[0].Totals.GetCreatedTasks().GetTotal())
	assert.EqualValues(t, 2, current.People[0].Totals.GetCreatedTasks().GetCompleted())
	require.Len(t, current.Labels, 3)
}

func TestFactoryMetricVelocityPRStatus(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	next := from.AddDate(0, 0, 1)
	until := next.AddDate(0, 0, 1)
	prior, later := from.Add(-time.Hour), next.Add(time.Hour)
	taskID := uuid.New()
	data := &models.FactoryMetricVelocityData{
		Tasks: []models.FactoryMetricVelocityTask{{ID: taskID, CreatedAt: prior}},
		PullRequests: []models.FactoryMetricVelocityPR{
			{TaskID: taskID, CreatedAt: prior, MergedAt: &from}, // A merge event, not a new PR.
			{TaskID: taskID, CreatedAt: from, MergedAt: &next},
			{TaskID: taskID, CreatedAt: next, MergedAt: &later},
			{TaskID: taskID, CreatedAt: next, Closures: []time.Time{later}}, // Reopened.
			{TaskID: taskID, CreatedAt: from, Imported: true, MergedAt: &until},
			{TaskID: taskID, CreatedAt: next, Imported: true, ClosedAtEnd: true, Closures: []time.Time{later}},
			{TaskID: taskID, CreatedAt: next, Imported: true, MergedAt: &prior}, // Imported after merge.
		},
	}
	current := buildFactoryMetricVelocityReport(data, from, until, until, &pb.DescribeFactoryMetricVelocityRequest{}).Current
	assert.EqualValues(t, 3, current.Workspace.Merged)
	assert.EqualValues(t, 2, current.Workspace.GetStatus().GetMerged())
	assert.EqualValues(t, 1, current.Workspace.GetStatus().GetOpen())
	assert.Zero(t, current.Workspace.GetStatus().GetClosed())
	assert.EqualValues(t, 1, current.Days[0].GetWorkspace().GetMerged())
	assert.EqualValues(t, 1, current.Days[1].GetWorkspace().GetMerged())
	assert.EqualValues(t, 2, current.Workspace.TimedMerges)
	assert.Equal(t, 750.0, current.Workspace.MedianMergeMinutes)
	assert.EqualValues(t, 1, current.Imported.GetStatus().GetClosed())
	assert.EqualValues(t, 1, current.Imported.GetStatus().GetOpen())
	assert.EqualValues(t, 1, current.Imported.GetStatus().GetMerged())
	assert.Zero(t, current.Imported.TimedMerges)
}

func TestFactoryMetricVelocityFilters(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	until := from.AddDate(0, 0, 1)
	prior := from.Add(-time.Hour)
	secondClose := from.Add(time.Hour)
	match, other, automatic, owner := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	task := func(id uuid.UUID) models.FactoryMetricVelocityTask {
		return models.FactoryMetricVelocityTask{
			ID: id, Owners: []models.FactoryMetricOwner{{ID: owner, Name: "Alex"}}, CreatedAt: prior, Labels: []string{"Tests", "Security"},
			Events: []models.FactoryMetricVelocityEvent{{At: from, State: models.FactoryWorkOrderStateOpen}},
		}
	}
	data := &models.FactoryMetricVelocityData{
		Tasks: []models.FactoryMetricVelocityTask{task(match), task(other)},
		Runs: []models.FactorySpendRun{
			{AutomationID: automatic, FinishedAt: from, TaskID: &match, Failed: true},
			{AutomationID: automatic, FinishedAt: from, TaskID: &match},
			{AutomationID: automatic, FinishedAt: prior, TaskID: &other},
			{AutomationID: automatic, FinishedAt: from},
			{AutomationID: uuid.New(), FinishedAt: from, TaskID: &other},
		},
		PullRequests: []models.FactoryMetricVelocityPR{
			{TaskID: match, CreatedAt: prior, Closures: []time.Time{from}, MergedAt: &from},
			{TaskID: match, Imported: true, CreatedAt: from, Closures: []time.Time{from, secondClose}},
			{TaskID: match, Imported: true, CreatedAt: from, MergedAt: &until},
			{TaskID: other, CreatedAt: from, MergedAt: &from},
		},
	}
	req := &pb.DescribeFactoryMetricVelocityRequest{
		OwnerIds: []string{owner.String()}, Labels: []string{"Security"}, AutomationIds: []string{automatic.String()},
	}
	current := buildFactoryMetricVelocityReport(data, from, until, until, req).Current
	assert.EqualValues(t, 2, current.Totals.FinishedRuns)
	assert.EqualValues(t, 1, current.Totals.FailedRuns)
	assert.EqualValues(t, 1, current.Totals.Started)
	assert.True(t, current.OverlappingLabels)
	require.Len(t, current.Labels, 2)
	assert.EqualValues(t, 1, current.Labels[1].Totals.Started)
	assert.EqualValues(t, 1, current.Workspace.Merged)
	assert.Zero(t, current.Workspace.Linked)
	assert.Zero(t, current.Workspace.ClosedUnmerged)
	assert.EqualValues(t, 2, current.Imported.Linked)
	assert.EqualValues(t, 1, current.Imported.ClosedUnmerged)
	assert.Zero(t, current.Imported.Merged)

	req.Labels = []string{"Other"}
	empty := buildFactoryMetricVelocityReport(data, from, until, until, req).Current
	assert.False(t, empty.HasTaskActivity)
	assert.Zero(t, empty.Totals.FinishedRuns)
	assert.Zero(t, empty.GetWorkspace().GetMerged())
}
