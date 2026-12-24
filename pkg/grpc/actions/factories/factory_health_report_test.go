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

func TestFactoryHealthReportRunAttribution(t *testing.T) {
	until := time.Now().UTC().Truncate(24 * time.Hour)
	from := until.AddDate(0, 0, -2)
	task, owner, a, b := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	other := uuid.New()
	data := &models.FactoryHealthData{
		Automations: map[uuid.UUID]string{a: "Check", b: "Check"},
		Tasks: []models.FactoryHealthTask{
			{
				ID: task, Key: "SP-2", Title: "Patch the build", CreatedAt: from,
				Labels: []string{"bug", "cleanup"}, OwnerID: &owner, OwnerName: "Ava",
				Events: []models.FactoryHealthEvent{
					{At: from, State: models.FactoryWorkOrderStateOpen},
					{At: until.Add(-time.Minute), State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived},
					{At: until, State: models.FactoryWorkOrderStateOpen},
				},
			},
			{ID: other, Key: "SP-3", CreatedAt: from, Labels: []string{"bug"}},
		},
		Runs: []models.FactoryHealthRun{
			{ID: uuid.New(), FinishedAt: until, AutomationID: a, Failed: true, CostMicros: 500},
			{ID: uuid.New(), FinishedAt: until.Add(-time.Second), AutomationID: b, TaskID: &task, Failed: true, CostMicros: 1},
			{ID: uuid.New(), FinishedAt: until.Add(-time.Hour), AutomationID: a, TaskID: &task, Failed: true, CostMicros: 2, Failure: "Timeout"},
			{ID: uuid.New(), FinishedAt: from.Add(4 * time.Hour), AutomationID: a, TaskID: &task, CostMicros: 100},
			{ID: uuid.New(), FinishedAt: from.Add(3 * time.Hour), AutomationID: a, Failed: true, CostMicros: 4},
			{ID: uuid.New(), FinishedAt: from.Add(time.Hour), AutomationID: a, TaskID: &other, Failed: true, CostMicros: 8},
			{ID: uuid.New(), FinishedAt: from, AutomationID: a, TaskID: &task, Failed: true, CostMicros: 16},
			{ID: uuid.New(), FinishedAt: from.Add(-time.Second), AutomationID: a, Failed: true, CostMicros: 32},
		},
	}
	req := &pb.DescribeFactoryHealthRequest{}
	report := buildFactoryHealthReport(data, from, until, until, req)
	current := report.Current
	assert.EqualValues(t, 6, current.Totals.FinishedRuns)
	assert.EqualValues(t, 5, current.Totals.FailedRuns)
	assert.EqualValues(t, 31, current.Totals.FailedCostMicros)
	assert.EqualValues(t, 2, current.Totals.AffectedTasks)
	assert.EqualValues(t, 2, current.Days[0].Totals.AffectedTasks)
	assert.EqualValues(t, 1, current.Days[1].Totals.AffectedTasks)
	// The successful run between failures does not reset the task's repeat count.
	assert.EqualValues(t, 1, current.Totals.RepeatedFailureTasks)
	assert.Zero(t, current.Days[0].Totals.RepeatedFailureTasks)
	assert.EqualValues(t, 1, current.Days[1].Totals.RepeatedFailureTasks)
	require.Len(t, current.TaskActivity, 2)
	activity := current.TaskActivity[0]
	assert.Equal(t, "SP-2", activity.Key)
	assert.Equal(t, "Patch the build", activity.Title)
	assert.Equal(t, pb.WorkOrder_STATE_CLOSED, activity.State)
	assert.Equal(t, pb.WorkOrder_RESULT_ARCHIVED, activity.Result)
	assert.EqualValues(t, 4, activity.FinishedRuns)
	assert.EqualValues(t, 3, activity.FailedRuns)
	assert.EqualValues(t, 119, activity.CostMicros)
	require.Len(t, current.Automations, 2)
	assert.Equal(t, []int32{4, 1}, current.Automations[0].DailyFinished)
	assert.Equal(t, []int32{3, 1}, current.Automations[0].DailyFailed)
	assert.Equal(t, "Timeout", current.Automations[0].LatestFailure)
	assert.EqualValues(t, 30, current.Automations[0].FailedCostMicros)
	require.Len(t, current.Failures, 5)
	assert.Equal(t, "SP-2", current.Failures[0].TaskKey)
	assert.Empty(t, current.Failures[2].TaskKey)
	assert.EqualValues(t, 32, report.Previous.Totals.FailedCostMicros)
	assert.Empty(t, report.Previous.Failures)
	assert.Empty(t, report.Previous.TaskActivity)

	req = &pb.DescribeFactoryHealthRequest{OwnerIds: []string{owner.String()}, Labels: []string{"bug", "cleanup"}, AutomationIds: []string{a.String()}}
	report = buildFactoryHealthReport(data, from, until, until, req)
	assert.EqualValues(t, 3, report.Current.Totals.FinishedRuns)
	assert.EqualValues(t, 18, report.Current.Totals.FailedCostMicros)
	assert.EqualValues(t, 1, report.Current.Totals.AffectedTasks)
	require.Len(t, report.Current.TaskActivity, 1)
	assert.EqualValues(t, 118, report.Current.TaskActivity[0].CostMicros)
	assert.EqualValues(t, 3, report.Current.TaskActivity[0].FinishedRuns)
	assert.EqualValues(t, 2, report.Current.TaskActivity[0].FailedRuns)
	assert.Nil(t, report.Current.Automations[0].LongestRecoveredStreak)
	assert.Len(t, report.Current.Failures, 2)
	assert.Len(t, report.Automations, 2)
	assert.Zero(t, report.Previous.Totals.FinishedRuns)
	req.Labels = []string{"missing"}
	report = buildFactoryHealthReport(data, from, until, until, req)
	assert.Zero(t, report.Current.Totals.FinishedRuns)
	assert.False(t, report.Current.HasTaskActivity)
}

func TestFactoryHealthReportFilteredRunHistory(t *testing.T) {
	until := time.Now().UTC().Truncate(24 * time.Hour)
	from := until.AddDate(0, 0, -2)
	automation, otherAutomation := uuid.New(), uuid.New()
	task, otherTask := uuid.New(), uuid.New()
	at := func(hour int) time.Time { return from.Add(time.Duration(hour) * time.Hour) }
	run := func(hour int, app, linked uuid.UUID, failed bool) models.FactoryHealthRun {
		return models.FactoryHealthRun{ID: uuid.New(), AutomationID: app, TaskID: &linked, FinishedAt: at(hour), Failed: failed}
	}
	success := run(31, automation, task, false)
	data := &models.FactoryHealthData{
		Automations: map[uuid.UUID]string{automation: "Check", otherAutomation: "Check"},
		Tasks: []models.FactoryHealthTask{
			{ID: task, Key: "SP-1", CreatedAt: at(-48), Labels: []string{"security"}},
			{ID: otherTask, Key: "SP-2", CreatedAt: from},
		},
		Runs: []models.FactoryHealthRun{
			run(48, automation, task, false), // Outside the selected window.
			run(40, automation, task, true),
			run(39, automation, otherTask, false), // Outside the label filter.
			run(38, automation, task, true),
			run(37, automation, task, true),
			success,
			run(30, automation, task, true),
			run(29, automation, task, true),
			run(28, automation, task, true),
			run(27, automation, task, false),
			run(26, automation, task, true),
			run(25, automation, task, true),
			run(24, automation, task, true),
			run(18, automation, task, false),
			run(2, otherAutomation, task, true),
			run(1, automation, task, true),
			run(-1, automation, task, true),
			run(-2, automation, task, true),
		},
	}
	req := &pb.DescribeFactoryHealthRequest{Labels: []string{"security"}}
	report := buildFactoryHealthReport(data, from, until, until, req)
	require.Len(t, report.Current.Automations, 2)
	row := report.Current.Automations[0]
	assert.Equal(t, success.ID.String(), row.LatestSuccessRunId)
	assert.Equal(t, at(31), row.LatestSuccessAt.AsTime())
	assert.Empty(t, report.Current.Automations[1].LatestSuccessRunId)
	assert.Nil(t, report.Current.Automations[1].OngoingStreak)
	require.NotNil(t, row.OngoingStreak)
	assert.EqualValues(t, 3, row.OngoingStreak.Count)
	assert.Equal(t, at(37), row.OngoingStreak.FirstFailureAt.AsTime())
	assert.Equal(t, at(40), row.OngoingStreak.LastFailureAt.AsTime())
	assert.Nil(t, row.OngoingStreak.RecoveredAt)
	// Two recovered streaks had the same length. Show the more recent one.
	require.NotNil(t, row.LongestRecoveredStreak)
	assert.EqualValues(t, 3, row.LongestRecoveredStreak.Count)
	assert.Equal(t, at(28), row.LongestRecoveredStreak.FirstFailureAt.AsTime())
	assert.Equal(t, at(30), row.LongestRecoveredStreak.LastFailureAt.AsTime())
	assert.Equal(t, at(31), row.LongestRecoveredStreak.RecoveredAt.AsTime())
	assert.EqualValues(t, 1, report.Previous.Totals.RepeatedFailureTasks)
	assert.EqualValues(t, 1, report.Current.Totals.RepeatedFailureTasks)
	// One failure from each automation on the first day is not a repeat.
	assert.Zero(t, report.Current.Days[0].Totals.RepeatedFailureTasks)
	assert.EqualValues(t, 1, report.Current.Days[1].Totals.RepeatedFailureTasks)
}

func TestFactoryHealthReportTiming(t *testing.T) {
	until := time.Now().UTC().Truncate(24 * time.Hour)
	from := until.AddDate(0, 0, -2)
	closed := func(at time.Time, intervals ...models.FactoryHealthInterval) models.FactoryHealthTask {
		return models.FactoryHealthTask{
			ID: uuid.New(), CreatedAt: at.Add(-3 * time.Hour),
			Events: []models.FactoryHealthEvent{
				{At: at.Add(-2 * time.Hour), State: models.FactoryWorkOrderStateOpen},
				{At: at, State: models.FactoryWorkOrderStateClosed},
			},
			Executions: intervals,
		}
	}
	data := &models.FactoryHealthData{Tasks: []models.FactoryHealthTask{
		closed(from,
			models.FactoryHealthInterval{StartedAt: from.Add(-4 * time.Hour), FinishedAt: from.Add(-110 * time.Minute)},
			models.FactoryHealthInterval{StartedAt: from.Add(-115 * time.Minute), FinishedAt: from.Add(-90 * time.Minute)},
			models.FactoryHealthInterval{StartedAt: from.Add(-15 * time.Minute), FinishedAt: from.Add(5 * time.Minute)},
		),
		closed(from.Add(time.Hour)),
		closed(until.Add(-time.Hour), models.FactoryHealthInterval{StartedAt: until.Add(-3 * time.Hour), FinishedAt: until.Add(-time.Hour)}),
		// Work in Draft counts even when the task never entered Open.
		{
			ID: uuid.New(), CreatedAt: from.Add(-2 * time.Hour),
			Events: []models.FactoryHealthEvent{
				{At: from.Add(-2 * time.Hour), State: models.FactoryWorkOrderStateDraft},
				{At: from.Add(-time.Hour), State: models.FactoryWorkOrderStateClosed},
			},
			Executions: []models.FactoryHealthInterval{
				{StartedAt: from.Add(-90 * time.Minute), FinishedAt: from.Add(-70 * time.Minute)},
			},
		},
	}}
	report := buildFactoryHealthReport(data, from, until, until, &pb.DescribeFactoryHealthRequest{})
	require.Len(t, report.Current.Days, 2)
	assert.True(t, report.Current.HasTaskActivity)
	assert.EqualValues(t, 2, report.Current.Totals.TimedTasks)
	assert.Equal(t, 112.5, report.Current.Totals.MedianRunMinutes)
	assert.Equal(t, 67.5, report.Current.Totals.MedianWaitMinutes)
	assert.Equal(t, 75.0, report.Current.Days[0].Totals.MedianWaitMinutes)
	assert.EqualValues(t, 1, report.Current.Days[1].Totals.TimedTasks)
	assert.Equal(t, 60.0, report.Current.Days[1].Totals.MedianWaitMinutes)
	assert.EqualValues(t, 1, report.Previous.Totals.TimedTasks)
	assert.Equal(t, 20.0, report.Previous.Totals.MedianRunMinutes)
	assert.Equal(t, 40.0, report.Previous.Days[1].Totals.MedianWaitMinutes)
}

func TestFactoryHealthReportAtCutoff(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	start := from.Add(-time.Hour)
	now := from.Add(2 * time.Hour)
	task := models.FactoryHealthTask{
		ID: uuid.New(), CreatedAt: start, WaitingFor: "Waiting for review",
		Executions: []models.FactoryHealthInterval{{StartedAt: start, FinishedAt: from}},
		Events: []models.FactoryHealthEvent{
			{At: start, State: models.FactoryWorkOrderStateOpen},
			{At: from, State: models.FactoryWorkOrderStateClosed},
			{At: from.Add(time.Hour), State: models.FactoryWorkOrderStateOpen},
		},
	}
	data := &models.FactoryHealthData{Tasks: []models.FactoryHealthTask{task, {ID: uuid.New(), CreatedAt: from}}}
	historical := buildFactoryHealthReport(data, from.AddDate(0, 0, -1), from, now, &pb.DescribeFactoryHealthRequest{})
	require.Len(t, historical.Current.OpenTasks, 1)
	assert.Empty(t, historical.Current.OpenTasks[0].WaitingFor)
	assert.Equal(t, 60.0, historical.Current.OpenTasks[0].AgeMinutes)
	live := buildFactoryHealthReport(data, from, from.AddDate(0, 0, 1), now, &pb.DescribeFactoryHealthRequest{})
	require.Len(t, live.Current.OpenTasks, 1)
	assert.Equal(t, task.WaitingFor, live.Current.OpenTasks[0].WaitingFor)
	assert.Equal(t, 180.0, live.Current.OpenTasks[0].AgeMinutes)
	assert.Zero(t, live.Current.Totals.TimedTasks)
}
