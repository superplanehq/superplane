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
				Labels: []string{"bug", "cleanup"}, Owners: []models.FactoryMetricOwner{{ID: owner, Name: "Ava"}},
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
	require.Len(t, current.Tasks, 2)
	activity := current.Tasks[0]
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
	// Same automation name and reason, but only automation a failed repeatedly.
	require.Len(t, current.RecurringFailures, 1)
	group := current.RecurringFailures[0]
	assert.Equal(t, a.String(), group.AutomationId)
	assert.Equal(t, "Run failed", group.Reason)
	assert.EqualValues(t, 3, group.Count) // Includes one taskless run.
	assert.Equal(t, from, group.FirstFailureAt.AsTime())
	assert.Equal(t, from.Add(3*time.Hour), group.LastFailureAt.AsTime())
	require.Len(t, group.Tasks, 2)
	assert.Equal(t, "SP-2", group.Tasks[0].TaskKey)
	assert.Equal(t, "SP-3", group.Tasks[1].TaskKey)
	assert.EqualValues(t, 1, group.Tasks[0].Count)
	assert.EqualValues(t, 32, report.Previous.Totals.FailedCostMicros)
	assert.Empty(t, report.Previous.RecurringFailures)
	assert.Empty(t, report.Previous.Tasks)

	req = &pb.DescribeFactoryHealthRequest{OwnerIds: []string{owner.String()}, Labels: []string{"bug", "cleanup"}, AutomationIds: []string{a.String()}}
	report = buildFactoryHealthReport(data, from, until, until, req)
	assert.EqualValues(t, 3, report.Current.Totals.FinishedRuns)
	assert.EqualValues(t, 18, report.Current.Totals.FailedCostMicros)
	assert.EqualValues(t, 1, report.Current.Totals.AffectedTasks)
	require.Len(t, report.Current.Tasks, 1)
	assert.EqualValues(t, 118, report.Current.Tasks[0].CostMicros)
	assert.EqualValues(t, 3, report.Current.Tasks[0].FinishedRuns)
	assert.EqualValues(t, 2, report.Current.Tasks[0].FailedRuns)
	assert.Nil(t, report.Current.Automations[0].LongestRecoveredStreak)
	assert.Empty(t, report.Current.RecurringFailures)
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
	require.Len(t, report.Current.RecurringFailures, 1)
	require.Len(t, report.Current.RecurringFailures[0].Tasks, 1)
	assert.EqualValues(t, 10, report.Current.RecurringFailures[0].Tasks[0].Count)
}

func TestFactoryHealthRanksRecurringFailures(t *testing.T) {
	until := time.Now().UTC().Truncate(24 * time.Hour)
	from := until.AddDate(0, 0, -1)
	automation := uuid.New()
	data := &models.FactoryHealthData{}
	for _, reason := range []string{"a", "b", "c", "d", "e", "f", "a", "b", "c", "d", "e", "f", "f"} {
		data.Runs = append(data.Runs, models.FactoryHealthRun{
			AutomationID: automation, Failure: reason, Failed: true,
			FinishedAt: until.Add(-time.Duration(len(data.Runs)+1) * time.Minute),
		})
	}
	report := buildFactoryHealthReport(data, from, until, until, &pb.DescribeFactoryHealthRequest{})
	var reasons []string
	for _, group := range report.Current.RecurringFailures {
		reasons = append(reasons, group.Reason)
	}
	assert.Equal(t, []string{"f", "a", "b", "c", "d"}, reasons)
	assert.EqualValues(t, 13, report.Current.Totals.FailedRuns)
}

func TestFactoryHealthGroupsRenamedNodesByID(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	until := from.AddDate(0, 0, 1)
	automation := uuid.New()
	data := &models.FactoryHealthData{Runs: []models.FactoryHealthRun{
		{AutomationID: automation, FinishedAt: from.Add(4 * time.Minute), Failed: true, FailureNodeID: "check", Failure: "Verify failed"},
		{AutomationID: automation, FinishedAt: from.Add(3 * time.Minute), Failed: true, FailureNodeID: "other", Failure: "Verify failed"},
		{AutomationID: automation, FinishedAt: from.Add(2 * time.Minute), Failed: true, FailureNodeID: "other", Failure: "Verify failed"},
		{AutomationID: automation, FinishedAt: from.Add(time.Minute), Failed: true, FailureNodeID: "check", Failure: "Check failed"},
	}}
	report := buildFactoryHealthReport(data, from, until, until, &pb.DescribeFactoryHealthRequest{})
	require.Len(t, report.Current.RecurringFailures, 2)
	group := report.Current.RecurringFailures[0]
	assert.Equal(t, "check", group.NodeId)
	assert.Equal(t, "other", report.Current.RecurringFailures[1].NodeId)
	assert.EqualValues(t, 2, group.Count)
	assert.Equal(t, "Verify failed", group.Reason)
	assert.True(t, group.FirstFailureAt.AsTime().Equal(from.Add(time.Minute)))
}

func TestFactoryHealthReportTaskActivity(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	until := from.AddDate(0, 0, 1)
	created := from.AddDate(0, 0, -3)
	task := models.FactoryHealthTask{
		ID: uuid.New(), CreatedAt: created,
		Events: []models.FactoryHealthEvent{
			{At: created, State: models.FactoryWorkOrderStateOpen},
			{At: from, State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived},
		},
	}
	data := &models.FactoryHealthData{Tasks: []models.FactoryHealthTask{task}}
	req := &pb.DescribeFactoryHealthRequest{}
	report := buildFactoryHealthReport(data, from, until, until, req)
	// The task was already open before either period. Its closure is in the current one.
	assert.True(t, report.Previous.HasTaskActivity)
	assert.True(t, report.Current.HasTaskActivity)
	assert.Empty(t, report.Current.Tasks)
	next := until.AddDate(0, 0, 1)
	report = buildFactoryHealthReport(data, until, next, next, req)
	assert.False(t, report.Current.HasTaskActivity)
}

func TestFactoryHealthReportAtCutoff(t *testing.T) {
	from := time.Now().UTC().Truncate(24 * time.Hour)
	start := from.Add(-time.Hour)
	now := from.Add(26 * time.Hour)
	task := models.FactoryHealthTask{
		ID: uuid.New(), Key: "SP-1", CreatedAt: start,
		Events: []models.FactoryHealthEvent{
			{At: start, State: models.FactoryWorkOrderStateOpen},
			{At: from, State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived},
			{At: from.AddDate(0, 0, 1), State: models.FactoryWorkOrderStateOpen},
			{At: now, State: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultRejected},
		},
	}
	data := &models.FactoryHealthData{
		Tasks: []models.FactoryHealthTask{task},
		Runs:  []models.FactoryHealthRun{{ID: uuid.New(), AutomationID: uuid.New(), TaskID: &task.ID, FinishedAt: from}},
	}
	req := &pb.DescribeFactoryHealthRequest{}
	historical := buildFactoryHealthReport(data, from, from.AddDate(0, 0, 1), now, req)
	require.Len(t, historical.Current.Tasks, 1)
	assert.Equal(t, pb.WorkOrder_STATE_CLOSED, historical.Current.Tasks[0].State)
	assert.Equal(t, pb.WorkOrder_RESULT_ARCHIVED, historical.Current.Tasks[0].Result)
	live := buildFactoryHealthReport(data, from, from.AddDate(0, 0, 2), now, req)
	require.Len(t, live.Current.Tasks, 1)
	assert.Equal(t, pb.WorkOrder_STATE_OPEN, live.Current.Tasks[0].State)
	assert.Equal(t, pb.WorkOrder_RESULT_UNSPECIFIED, live.Current.Tasks[0].Result)
}
