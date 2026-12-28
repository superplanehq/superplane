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

func TestFactorySpendReportTaskCosts(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	day := func(i int) string { return from.AddDate(0, 0, i).Format(time.DateOnly) }
	closed := from.Add(26 * time.Hour)
	task, owner := uuid.New(), uuid.New()
	data := &models.FactorySpendData{
		Tasks: []models.FactorySpendTask{
			{ID: task, CreatedAt: from.AddDate(0, 0, -5), ClosedAt: &closed, OpeningMicros: 100,
				Owners: []models.FactoryMetricOwner{{ID: owner, Name: "Lee"}}, Source: "GitHub", Labels: []string{"security", "bug"}},
			{ID: uuid.New(), CreatedAt: from.AddDate(0, 0, 1)},
		},
		Usage: []models.FactorySpendUsage{
			{Date: day(-1), TaskID: &task, Model: "A", ModelMicros: 11},
			{Date: day(1), TaskID: &task, Model: "A", ModelMicros: 7, ComputeMicros: 3},
			{Date: day(0), TaskID: &task, Model: "A", ModelMicros: 5},
			{Date: day(0), Model: "B", ModelMicros: 20},
		},
	}

	report := buildFactorySpendReport(data, from, from.AddDate(0, 0, 3), &pb.DescribeFactorySpendRequest{})
	assert.Equal(t, int64(11), report.Previous.ModelMicros)
	assert.Equal(t, int64(111), report.Previous.TaskCostMicros)
	assert.Equal(t, int32(1), report.Previous.TaskCount)

	current := report.Current
	assert.Equal(t, int64(32), current.ModelMicros)
	assert.Equal(t, int64(3), current.ComputeMicros)
	assert.Equal(t, int64(126), current.TaskCostMicros)
	assert.Equal(t, int32(2), current.TaskCount)
	require.Len(t, current.Days, 3)
	assert.Equal(t, int64(116), current.Days[0].TaskCostMicros)
	assert.Equal(t, int32(1), current.Days[0].TaskCount)
	assert.Equal(t, int64(126), current.Days[1].TaskCostMicros)
	assert.Equal(t, int32(2), current.Days[1].TaskCount)
	assert.Equal(t, day(2), current.Days[2].Date)
	assert.Zero(t, current.Days[2].TaskCostMicros)
	assert.Equal(t, int32(1), current.Days[2].TaskCount)

	require.Len(t, current.Models, 2)
	assert.Equal(t, "B", current.Models[0].Name)
	assert.Equal(t, int64(12), current.Models[1].SpendMicros)
	require.Len(t, current.People, 3)
	assert.Equal(t, "standalone", current.People[0].Id)
	assert.Zero(t, current.People[0].TaskCount)
	assert.Equal(t, owner.String(), current.People[1].Id)
	assert.Equal(t, []int64{5, 10, 0}, current.People[1].DailyMicros)
	assert.Equal(t, int64(126), current.People[1].TaskCostMicros)
	assert.Equal(t, "unassigned", current.People[2].Id)
	require.Len(t, current.Sources, 3)
	assert.Equal(t, []int64{20, 0, 0}, current.Sources[0].DailyMicros)
	assert.Equal(t, "GitHub", current.Sources[1].Name)
	require.Len(t, current.Labels, 3)
	assert.Equal(t, "bug", current.Labels[0].Name)
	assert.Equal(t, int64(15), current.Labels[0].SpendMicros)
	assert.Equal(t, int64(15), current.Labels[1].SpendMicros)
	assert.Equal(t, "unlabeled", current.Labels[2].Id)
}

func TestFactorySpendReportFilters(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	start := from.AddDate(0, 0, -1)
	day := from.Format(time.DateOnly)
	first, second, otherOwner, otherLabel := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	owner, other := uuid.New(), uuid.New()
	selected, ignored := uuid.New(), uuid.New()
	data := &models.FactorySpendData{
		// Cleanup can remove the name while the ledger keeps the automation ID.
		Automations: map[uuid.UUID]string{ignored: "Check"},
		Tasks: []models.FactorySpendTask{
			{ID: first, CreatedAt: start, Owners: []models.FactoryMetricOwner{{ID: owner, Name: "Lee"}}, Labels: []string{"bug"}},
			{ID: second, CreatedAt: start, Labels: []string{"security"}},
			{ID: otherOwner, CreatedAt: start, Owners: []models.FactoryMetricOwner{{ID: other, Name: "Ana"}}, Labels: []string{"bug"}},
			{ID: otherLabel, CreatedAt: start, Labels: []string{"tests"}},
		},
		Usage: []models.FactorySpendUsage{
			{Date: start.Format(time.DateOnly), TaskID: &first, AutomationID: ignored, ComputeMicros: 1},
			{Date: day, TaskID: &first, AutomationID: selected, ComputeMicros: 2},
			{Date: day, TaskID: &second, AutomationID: ignored, ComputeMicros: 4},
			{Date: day, TaskID: &otherOwner, AutomationID: selected, ComputeMicros: 8},
			{Date: day, TaskID: &otherLabel, AutomationID: selected, ComputeMicros: 16},
			{Date: day, AutomationID: selected, ComputeMicros: 32},
		},
		Runs: []models.FactorySpendRun{
			{ID: uuid.New(), FinishedAt: from, TaskID: &second, AutomationID: selected, Failed: true},
			{ID: uuid.New(), FinishedAt: from, TaskID: &otherOwner, AutomationID: selected},
		},
	}

	report := buildFactorySpendReport(data, from, from.AddDate(0, 0, 1), &pb.DescribeFactorySpendRequest{
		AutomationIds: []string{selected.String()},
		OwnerIds:      []string{owner.String(), "unassigned"},
		Labels:        []string{"bug", "security"},
	})
	assert.Zero(t, report.Previous.TaskCount)
	assert.Equal(t, int64(2), report.Current.ComputeMicros)
	assert.Equal(t, int32(2), report.Current.TaskCount)
	assert.Equal(t, int64(7), report.Current.TaskCostMicros)
	require.Len(t, report.Current.Automations, 1)
	row := report.Current.Automations[0]
	assert.Equal(t, selected.String(), row.Id)
	assert.Equal(t, "Deleted automation", row.Name)
	assert.Equal(t, []int64{2}, row.DailyMicros)
	assert.Equal(t, int32(1), row.FinishedRuns)
	assert.Equal(t, int32(1), row.FailedRuns)
	assert.Len(t, report.Owners, 3)
	assert.Len(t, report.Automations, 2)
	assert.Len(t, report.Labels, 3)
}

func TestFactorySpendReportChargeAfterClosure(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	closed := from.Add(-time.Hour)
	task := uuid.New()
	data := &models.FactorySpendData{
		Tasks: []models.FactorySpendTask{
			{ID: task, CreatedAt: closed.Add(-time.Hour), ClosedAt: &closed, Source: "GitHub"},
		},
		Usage: []models.FactorySpendUsage{
			{Date: from.Format(time.DateOnly), TaskID: &task, ComputeMicros: 5},
		},
	}

	report := buildFactorySpendReport(data, from, from.AddDate(0, 0, 1), &pb.DescribeFactorySpendRequest{})
	assert.Equal(t, int32(1), report.Previous.TaskCount)
	assert.Zero(t, report.Previous.TaskCostMicros)
	assert.Zero(t, report.Current.TaskCount)
	assert.Zero(t, report.Current.TaskCostMicros)
	require.Len(t, report.Current.Sources, 1)
	assert.Equal(t, "GitHub", report.Current.Sources[0].Name)
	assert.Equal(t, int64(5), report.Current.Sources[0].SpendMicros)
}

func TestFactorySpendReportReopenedTask(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	task := uuid.New()
	data := &models.FactorySpendData{
		Tasks: []models.FactorySpendTask{{
			ID: task, CreatedAt: from.AddDate(0, 0, -10), OpeningMicros: 10,
			ClosedGaps: []models.FactorySpendGap{
				{ClosedAt: from.AddDate(0, 0, -5), ReopenedAt: from.Add(time.Hour)},
				{ClosedAt: from.Add(2 * time.Hour), ReopenedAt: from.AddDate(0, 0, 2)},
			},
		}},
		Usage: []models.FactorySpendUsage{{TaskID: &task, Date: from.AddDate(0, 0, 1).Format(time.DateOnly), ModelMicros: 2}},
	}
	report := buildFactorySpendReport(data, from, from.AddDate(0, 0, 3), &pb.DescribeFactorySpendRequest{})
	assert.Zero(t, report.Previous.TaskCount)
	assert.EqualValues(t, 1, report.Current.TaskCount)
	assert.EqualValues(t, 12, report.Current.TaskCostMicros)
	assert.EqualValues(t, 10, report.Current.Days[0].TaskCostMicros)
	assert.Zero(t, report.Current.Days[1].TaskCount)
	assert.Zero(t, report.Current.Days[1].TaskCostMicros)
	assert.EqualValues(t, 12, report.Current.Days[2].TaskCostMicros)
}

func TestFactorySpendReportIntakeBeforeTaskCreation(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	task := uuid.New()
	data := &models.FactorySpendData{
		Tasks: []models.FactorySpendTask{{ID: task, CreatedAt: from, Labels: []string{"Security"}}},
		Usage: []models.FactorySpendUsage{{TaskID: &task, Date: from.AddDate(0, 0, -1).Format(time.DateOnly), ModelMicros: 5}},
	}
	report := buildFactorySpendReport(data, from, from.AddDate(0, 0, 1), &pb.DescribeFactorySpendRequest{Labels: []string{"Security"}})
	assert.EqualValues(t, 5, report.Previous.ModelMicros)
	assert.Zero(t, report.Previous.TaskCount)
	assert.Zero(t, report.Previous.TaskCostMicros)
	assert.EqualValues(t, 1, report.Current.TaskCount)
	assert.EqualValues(t, 5, report.Current.TaskCostMicros)
}

func TestFactorySpendReportRecentFailures(t *testing.T) {
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	data := &models.FactorySpendData{}
	for i := 24; i >= 0; i-- {
		data.Runs = append(data.Runs, models.FactorySpendRun{
			ID: uuid.New(), FinishedAt: from.Add(time.Duration(i) * time.Minute), Failed: i < 2,
		})
	}
	report := buildFactorySpendReport(data, from, from.AddDate(0, 0, 1), &pb.DescribeFactorySpendRequest{})
	require.Len(t, report.Current.Automations, 1)
	row := report.Current.Automations[0]
	assert.Equal(t, int32(25), row.FinishedRuns)
	assert.Equal(t, int32(2), row.FailedRuns)
	assert.Equal(t, append([]bool{true}, make([]bool, 23)...), row.RecentFailures)
}
