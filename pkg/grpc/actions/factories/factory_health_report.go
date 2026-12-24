package factories

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const minHealthStreak = 3

func buildFactoryHealthReport(data *models.FactoryHealthData, from, until, now time.Time, req *pb.DescribeFactoryHealthRequest) *pb.DescribeFactoryHealthResponse {
	options := newMetricChoices(data.Automations)
	for _, run := range data.Runs {
		options.addAutomation(run.AutomationID)
	}

	tasks := make(map[uuid.UUID]*models.FactoryHealthTask)
	for i := range data.Tasks {
		task := &data.Tasks[i]
		options.addTask(task.OwnerID, task.OwnerName, task.Labels)
		if metricTaskMatches(req, task.OwnerID, task.Labels) {
			tasks[task.ID] = task
		}
	}

	scope := healthScope{request: req, tasks: tasks, names: options.automations, runs: data.Runs, now: now}
	return &pb.DescribeFactoryHealthResponse{
		Current:     scope.period(from, until, true),
		Previous:    scope.period(from.Add(-until.Sub(from)), from, false),
		Automations: options.automations.sorted(),
		Owners:      options.owners.sorted(),
		Labels:      options.labels.sorted(),
	}
}

type healthScope struct {
	request *pb.DescribeFactoryHealthRequest
	tasks   map[uuid.UUID]*models.FactoryHealthTask
	names   metricOptions
	runs    []models.FactoryHealthRun
	now     time.Time
}

// Each day and the entire period need independent distinct counts and medians.
// A task can fail on several days but counts only once in the headline.
type healthBucket struct {
	totals   pb.FactoryHealthTotals
	affected map[uuid.UUID]bool
	running  []float64
	waiting  []float64
}

func (b *healthBucket) addRun(run *models.FactoryHealthRun) {
	b.totals.FinishedRuns++
	if !run.Failed {
		return
	}
	b.totals.FailedRuns++
	b.totals.FailedCostMicros += run.CostMicros
	if run.TaskID != nil {
		if b.affected == nil {
			b.affected = make(map[uuid.UUID]bool)
		}
		b.affected[*run.TaskID] = true
	}
}

func (b *healthBucket) addTiming(running, waiting time.Duration) {
	b.running = append(b.running, running.Minutes())
	b.waiting = append(b.waiting, waiting.Minutes())
}

func (b *healthBucket) finish() *pb.FactoryHealthTotals {
	b.totals.AffectedTasks = int32(len(b.affected))
	b.totals.TimedTasks = int32(len(b.running))
	b.totals.MedianRunMinutes = medianFloats(b.running)
	b.totals.MedianWaitMinutes = medianFloats(b.waiting)
	return &b.totals
}

type healthPeriod struct {
	from, until, cutoff time.Time
	details             bool
	daily               []healthBucket
	total               healthBucket
	rows                map[uuid.UUID]*pb.FactoryHealthAutomation
	taskRuns            map[uuid.UUID]*healthTaskRuns
	report              *pb.FactoryHealthPeriod
}

type healthTaskRuns struct {
	activity pb.FactoryHealthTaskActivity
	failedBy map[uuid.UUID]bool
	repeated bool
}

func (scope healthScope) period(from, until time.Time, details bool) *pb.FactoryHealthPeriod {
	p := healthPeriod{
		from: from, until: until, cutoff: until, details: details,
		daily:    make([]healthBucket, int(until.Sub(from)/(24*time.Hour))),
		taskRuns: make(map[uuid.UUID]*healthTaskRuns),
		report:   &pb.FactoryHealthPeriod{},
	}
	if scope.now.Before(until) {
		p.cutoff = scope.now
	}
	if details {
		p.rows = make(map[uuid.UUID]*pb.FactoryHealthAutomation)
	}
	p.addRuns(scope)
	p.addTasks(scope)
	p.report.Totals = p.total.finish()
	for i := range p.daily {
		date := p.from.AddDate(0, 0, i).Format(time.DateOnly)
		p.report.Days = append(p.report.Days, &pb.FactoryHealthDay{Date: date, Totals: p.daily[i].finish()})
	}
	p.report.Automations = slices.SortedFunc(maps.Values(p.rows), func(a, b *pb.FactoryHealthAutomation) int {
		return cmp.Or(cmp.Compare(b.FailedRuns, a.FailedRuns), cmp.Compare(b.FinishedRuns, a.FinishedRuns), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Id, b.Id))
	})
	slices.SortFunc(p.report.OpenTasks, func(a, b *pb.FactoryHealthOpenTask) int {
		return cmp.Or(cmp.Compare(b.AgeMinutes, a.AgeMinutes), cmp.Compare(a.Key, b.Key))
	})
	slices.SortFunc(p.report.TaskActivity, func(a, b *pb.FactoryHealthTaskActivity) int {
		return cmp.Compare(a.Key, b.Key)
	})
	return p.report
}

func (p *healthPeriod) addRuns(scope healthScope) {
	requiresTask := len(scope.request.OwnerIds) > 0 || len(scope.request.Labels) > 0
	// LoadHealth returns newest first. Process runs chronologically to find
	// the first repeat on each task and the run that ended each streak.
	for i := range slices.Backward(scope.runs) {
		run := &scope.runs[i]
		if run.FinishedAt.Before(p.from) || !run.FinishedAt.Before(p.cutoff) || !metricAutomationMatches(scope.request, run.AutomationID) {
			continue
		}
		var task *models.FactoryHealthTask
		if run.TaskID != nil {
			task = scope.tasks[*run.TaskID]
		}
		if requiresTask && task == nil {
			continue
		}
		day := int(run.FinishedAt.Sub(p.from) / (24 * time.Hour))
		p.total.addRun(run)
		p.daily[day].addRun(run)
		if task != nil && task.CreatedAt.Before(p.cutoff) {
			p.addTaskRun(task.ID, day, run)
		}
		if p.details {
			id := run.AutomationID
			if p.rows[id] == nil {
				p.rows[id] = &pb.FactoryHealthAutomation{
					Id: id.String(), Name: scope.names[id.String()],
					DailyFinished: make([]int32, len(p.daily)), DailyFailed: make([]int32, len(p.daily)),
				}
			}
			addHealthRunDetail(p.report, p.rows[id], day, run, task)
		}
	}
	slices.Reverse(p.report.Failures)
	for _, row := range p.rows {
		if row.OngoingStreak.GetCount() < minHealthStreak {
			row.OngoingStreak = nil
		}
	}
}

func (p *healthPeriod) addTaskRun(id uuid.UUID, day int, run *models.FactoryHealthRun) {
	runs := p.taskRuns[id]
	if runs == nil {
		runs = &healthTaskRuns{}
		p.taskRuns[id] = runs
	}
	runs.activity.FinishedRuns++
	runs.activity.CostMicros += run.CostMicros
	if !run.Failed {
		return
	}
	runs.activity.FailedRuns++
	if runs.repeated {
		return
	}
	if runs.failedBy == nil {
		runs.failedBy = make(map[uuid.UUID]bool)
	}
	if !runs.failedBy[run.AutomationID] {
		runs.failedBy[run.AutomationID] = true
		return
	}
	runs.repeated = true
	p.total.totals.RepeatedFailureTasks++
	p.daily[day].totals.RepeatedFailureTasks++
}

func (p *healthPeriod) addTasks(scope healthScope) {
	for id, task := range scope.tasks {
		runs := p.taskRuns[id]
		if !task.CreatedAt.Before(p.cutoff) || (len(scope.request.AutomationIds) > 0 && runs == nil) {
			continue
		}
		started, latest := healthTaskAt(task, p.cutoff)
		if p.details && runs != nil {
			activity := &runs.activity
			activity.Key, activity.Title = task.Key, task.Title
			activity.State = serializeWorkOrderState(latest.State)
			activity.Result = serializeWorkOrderResult(latest.Result)
			p.report.TaskActivity = append(p.report.TaskActivity, activity)
		}
		if !task.CreatedAt.Before(p.from) || !latest.At.Before(p.from) || latest.State == models.FactoryWorkOrderStateOpen {
			p.report.HasTaskActivity = true
		}
		if latest.State == models.FactoryWorkOrderStateOpen && p.details {
			open := &pb.FactoryHealthOpenTask{
				Id: id.String(), Key: task.Key, Title: task.Title, OwnerName: task.OwnerName,
				Labels: task.Labels, AgeMinutes: p.cutoff.Sub(started).Minutes(),
			}
			// Status notes describe the present and have no historical timestamp.
			if scope.now.Before(p.until) {
				open.WaitingFor = task.WaitingFor
			}
			p.report.OpenTasks = append(p.report.OpenTasks, open)
		}
		// Automations can run in Draft, even on tasks that close without opening.
		if latest.State != models.FactoryWorkOrderStateClosed || latest.At.Before(p.from) {
			continue
		}
		running, ok := healthRunTime(task.Executions, task.CreatedAt, latest.At)
		if !ok {
			continue
		}
		waiting := latest.At.Sub(task.CreatedAt) - running
		p.total.addTiming(running, waiting)
		p.daily[int(latest.At.Sub(p.from)/(24*time.Hour))].addTiming(running, waiting)
	}
}

func addHealthRunDetail(report *pb.FactoryHealthPeriod, row *pb.FactoryHealthAutomation, day int, run *models.FactoryHealthRun, task *models.FactoryHealthTask) {
	row.FinishedRuns++
	row.DailyFinished[day]++
	at := timestamppb.New(run.FinishedAt)
	if !run.Failed {
		row.LatestSuccessRunId = run.ID.String()
		row.LatestSuccessAt = at
		streak := row.OngoingStreak
		if streak.GetCount() >= minHealthStreak && streak.Count >= row.LongestRecoveredStreak.GetCount() {
			streak.RecoveredAt = at
			row.LongestRecoveredStreak = streak
		}
		row.OngoingStreak = nil
		return
	}
	if row.OngoingStreak == nil {
		row.OngoingStreak = &pb.FactoryHealthStreak{FirstFailureAt: at}
	}
	row.OngoingStreak.Count++
	row.OngoingStreak.LastFailureAt = at
	row.LatestFailure = run.Failure
	row.FailedRuns++
	row.DailyFailed[day]++
	row.FailedCostMicros += run.CostMicros
	failure := &pb.FactoryHealthFailure{
		Id: run.ID.String(), AutomationId: row.Id, AutomationName: row.Name,
		FinishedAt: at, CostMicros: run.CostMicros, Reason: run.Failure,
	}
	if task != nil {
		failure.TaskKey = task.Key
	}
	report.Failures = append(report.Failures, failure)
}

// A reopened task is open again at the new cutoff, but keeps its first start.
func healthTaskAt(task *models.FactoryHealthTask, cutoff time.Time) (time.Time, models.FactoryHealthEvent) {
	var started time.Time
	var latest models.FactoryHealthEvent
	for _, event := range task.Events {
		if !event.At.Before(cutoff) {
			break
		}
		if started.IsZero() && event.State == models.FactoryWorkOrderStateOpen {
			started = event.At
		}
		latest = event
	}
	return started, latest
}

// Intersect ordered execution intervals with the task lifetime and count
// parallel time once. A missing interval does not imply zero run time.
func healthRunTime(intervals []models.FactoryHealthInterval, start, end time.Time) (time.Duration, bool) {
	var running time.Duration
	var measured bool
	cursor := start
	for _, interval := range intervals {
		if interval.StartedAt.After(end) {
			break
		}
		if interval.StartedAt.IsZero() || interval.FinishedAt.Before(start) || interval.FinishedAt.Before(interval.StartedAt) {
			continue
		}
		measured = true
		if interval.StartedAt.After(cursor) {
			cursor = interval.StartedAt
		}
		stop := interval.FinishedAt
		if stop.After(end) {
			stop = end
		}
		if stop.After(cursor) {
			running += stop.Sub(cursor)
			cursor = stop
		}
	}
	return running, measured
}
