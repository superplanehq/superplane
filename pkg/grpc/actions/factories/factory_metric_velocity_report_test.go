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

func TestFactoryMetricVelocityTaskFlow(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	until := from.AddDate(0, 0, 1)
	backlog := models.FactoryMetricTaskVisit{Key: "backlog", Name: "Backlog"}
	review := models.FactoryMetricTaskVisit{Key: "approval", Name: "Design review", Position: 2}
	task := func(state, result string, visits ...models.FactoryMetricTaskVisit) models.FactoryMetricVelocityTask {
		return models.FactoryMetricVelocityTask{
			ID: uuid.New(), CreatedAt: from, State: state, Result: result, Source: "Issues",
			Labels: []string{"Security"}, Visits: visits,
		}
	}
	draft := task(models.FactoryWorkOrderStateDraft, "", backlog)
	backlog.Duration = new(10 * time.Minute)
	active := task(models.FactoryWorkOrderStateOpen, "", backlog, review)
	review.Duration = new(20 * time.Minute)
	done := task(models.FactoryWorkOrderStateClosed, models.FactoryWorkOrderResultCompleted, backlog, review)
	done.Labels = []string{"Security", "Tests"}
	done.TimeToClose = new(30 * time.Minute)
	backlog.Duration = new(time.Hour)
	rejected := task(models.FactoryWorkOrderStateClosed, models.FactoryWorkOrderResultPRClosed, backlog)
	rejected.TimeToClose = new(time.Hour)
	archived := task(models.FactoryWorkOrderStateClosed, models.FactoryWorkOrderResultRejected, backlog)
	archived.TimeToClose = new(time.Hour)
	other := task(models.FactoryWorkOrderStateOpen, "", models.FactoryMetricTaskVisit{Key: "excluded"})
	other.Labels = []string{"Tests"}
	previous := task(models.FactoryWorkOrderStateDraft, "", models.FactoryMetricTaskVisit{Key: "previous"})
	previous.CreatedAt = from.Add(-time.Hour)
	// The current board added a new column and removed Design review.
	data := &models.FactoryMetricVelocityData{
		Tasks: []models.FactoryMetricVelocityTask{draft, active, done, rejected, archived, other, previous},
		TaskColumns: []models.FactoryLineStage{
			{Key: "backlog", Name: "Backlog"}, {Key: "custom-art", Name: "Artwork"}, {Key: "done", Name: "Delivered"},
		},
	}
	req := &pb.DescribeFactoryMetricVelocityRequest{Labels: []string{"Security"}}
	report := buildFactoryMetricVelocityReport(data, from, until, until, req)
	current := report.Current
	assert.Equal(t, []*pb.FactoryMetricTaskColumn{
		{Key: "backlog", Name: "Backlog"}, {Key: "custom-art", Name: "Artwork"},
		{Key: "approval", Name: "Design review"}, {Key: "done", Name: "Delivered"},
	}, current.TaskColumns)
	flow := current.Totals.TaskFlow
	require.NotNil(t, flow)
	assert.ElementsMatch(t, []*pb.FactoryMetricTaskTransition{
		{ToColumn: "backlog", Tasks: 5, TimedTasks: 4, TotalSeconds: 8400},
		{FromColumn: "backlog", ToColumn: "approval", Tasks: 2, TimedTasks: 2, TotalSeconds: 1200},
		{FromColumn: "backlog", Outcome: "draft", Tasks: 1},
		{FromColumn: "backlog", Outcome: "rejected", Tasks: 1, TimedTasks: 1, TotalSeconds: 3600},
		{FromColumn: "backlog", Outcome: "archived", Tasks: 1, TimedTasks: 1, TotalSeconds: 3600},
		{FromColumn: "approval", Outcome: "open", Tasks: 1},
		{FromColumn: "approval", Outcome: "completed", Tasks: 1, TimedTasks: 1, TotalSeconds: 1200},
	}, flow.Transitions)
	assert.EqualValues(t, 2, flow.TimedClosures)
	assert.EqualValues(t, 5400, flow.TotalCloseSeconds)
	require.Len(t, current.Labels, 2)
	assert.Equal(t, flow, current.Labels[0].Totals.TaskFlow)
	assert.EqualValues(t, 1800, current.Labels[1].Totals.GetTaskFlow().GetTotalCloseSeconds())
	assert.Equal(t, flow, current.Sources[0].Totals.TaskFlow)
	assert.Equal(t, flow, current.People[0].Totals.TaskFlow)
	assert.Nil(t, current.Days[0].Totals.TaskFlow)
	assert.Nil(t, report.Previous.Totals.TaskFlow)
	assert.Empty(t, report.Previous.TaskColumns)

	req.Labels = []string{"No matches"}
	empty := buildFactoryMetricVelocityReport(data, from, until, until, req).Current
	assert.Equal(t, []*pb.FactoryMetricTaskColumn{
		{Key: "backlog", Name: "Backlog"}, {Key: "custom-art", Name: "Artwork"}, {Key: "done", Name: "Delivered"},
	}, empty.TaskColumns)
	assert.Nil(t, empty.Totals.TaskFlow)
}

func TestFactoryMetricVelocityTaskFlowRevisits(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	until := from.AddDate(0, 0, 1)
	a := models.FactoryMetricTaskVisit{Key: "a", Duration: new(10 * time.Minute)}
	b := models.FactoryMetricTaskVisit{Key: "b", Position: 1, Duration: new(time.Minute)}
	stillInA := models.FactoryMetricTaskVisit{Key: "a"}
	data := &models.FactoryMetricVelocityData{
		TaskColumns: []models.FactoryLineStage{{Key: "a"}, {Key: "b"}},
		Tasks: []models.FactoryMetricVelocityTask{
			{ID: uuid.New(), CreatedAt: from, State: models.FactoryWorkOrderStateOpen,
				Visits: []models.FactoryMetricTaskVisit{a, b, stillInA}},
			{ID: uuid.New(), CreatedAt: from, State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultCompleted,
				Visits: []models.FactoryMetricTaskVisit{a, b, a, b}},
			// The board now has A before B. The original B → A path cannot be drawn.
			{ID: uuid.New(), CreatedAt: from, State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived,
				Visits: []models.FactoryMetricTaskVisit{
					{Key: "b", Position: 0, Duration: b.Duration}, {Key: "a", Position: 1, Duration: a.Duration},
				}},
		},
	}
	report := buildFactoryMetricVelocityReport(data, from, until, until, &pb.DescribeFactoryMetricVelocityRequest{})
	flow := report.Current.Totals.TaskFlow
	require.NotNil(t, flow)
	assert.ElementsMatch(t, []*pb.FactoryMetricTaskTransition{
		{ToColumn: "a", Tasks: 2, TimedTasks: 2, TotalSeconds: 1800},
		{FromColumn: "a", Outcome: "open", Tasks: 1, TimedTasks: 1, TotalSeconds: 600},
		{FromColumn: "a", ToColumn: "b", Tasks: 1, TimedTasks: 1, TotalSeconds: 1200},
		{FromColumn: "b", Outcome: "completed", Tasks: 1, TimedTasks: 1, TotalSeconds: 120},
	}, flow.Transitions)
	assert.ElementsMatch(t, []*pb.FactoryMetricTaskVisit{
		{ColumnKey: "a", Tasks: 3, TimedTasks: 3, TotalSeconds: 2400, Open: 1},
		{ColumnKey: "b", Tasks: 3, TimedTasks: 3, TotalSeconds: 240},
	}, flow.Visits)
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
			{TaskID: taskID, CreatedAt: prior, Imported: true, MergedAt: &from},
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
	assert.EqualValues(t, 1, current.Days[0].CreatedMerges)
	assert.EqualValues(t, 2, current.Days[1].CreatedMerges)
	assert.EqualValues(t, 1, current.Days[0].ImportedMerges)
	assert.Zero(t, current.Days[1].ImportedMerges)
	assert.Equal(t, new(60.0), current.Days[1].ImportedMedianMergeMinutes) // Skip PRs imported after merge.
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
	assert.EqualValues(t, 1, current.Days[0].CreatedMerges)
	assert.Equal(t, new(60.0), current.Days[0].CombinedMedianMergeMinutes)
	assert.Nil(t, current.Days[0].ImportedMedianMergeMinutes)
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
