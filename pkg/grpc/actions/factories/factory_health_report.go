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
	linked              map[uuid.UUID]bool
	report              *pb.FactoryHealthPeriod
}

func (scope healthScope) period(from, until time.Time, details bool) *pb.FactoryHealthPeriod {
	p := healthPeriod{
		from: from, until: until, cutoff: until, details: details,
		daily:  make([]healthBucket, int(until.Sub(from)/(24*time.Hour))),
		linked: make(map[uuid.UUID]bool),
		report: &pb.FactoryHealthPeriod{},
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
	return p.report
}

func (p *healthPeriod) addRuns(scope healthScope) {
	requiresTask := len(scope.request.OwnerIds) > 0 || len(scope.request.Labels) > 0
	for i := range scope.runs {
		run := &scope.runs[i]
		if run.FinishedAt.Before(p.from) || !run.FinishedAt.Before(p.cutoff) || !metricAutomationMatches(scope.request, run.AutomationID) {
			continue
		}
		var task *models.FactoryHealthTask
		if run.TaskID != nil {
			task = scope.tasks[*run.TaskID]
			p.linked[*run.TaskID] = true
		}
		if requiresTask && task == nil {
			continue
		}
		day := int(run.FinishedAt.Sub(p.from) / (24 * time.Hour))
		p.total.addRun(run)
		p.daily[day].addRun(run)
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
}

func (p *healthPeriod) addTasks(scope healthScope) {
	for id, task := range scope.tasks {
		if !task.CreatedAt.Before(p.cutoff) || (len(scope.request.AutomationIds) > 0 && !p.linked[id]) {
			continue
		}
		started, latest := healthTaskAt(task, p.cutoff)
		if !task.CreatedAt.Before(p.from) || !latest.At.Before(p.from) || latest.State == models.FactoryWorkOrderStateOpen {
			p.report.HasTaskActivity = true
		}
		if started.IsZero() {
			continue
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
		if latest.State != models.FactoryWorkOrderStateClosed || latest.Result != models.FactoryWorkOrderResultCompleted || latest.At.Before(p.from) {
			continue
		}
		running, ok := healthRunTime(task.Executions, started, latest.At)
		if !ok {
			continue
		}
		waiting := latest.At.Sub(started) - running
		p.total.addTiming(running, waiting)
		p.daily[int(latest.At.Sub(p.from)/(24*time.Hour))].addTiming(running, waiting)
	}
}

func addHealthRunDetail(report *pb.FactoryHealthPeriod, row *pb.FactoryHealthAutomation, day int, run *models.FactoryHealthRun, task *models.FactoryHealthTask) {
	row.FinishedRuns++
	row.DailyFinished[day]++
	if !run.Failed {
		return
	}
	// LoadHealth orders runs by finish time, newest first.
	if row.FailedRuns == 0 {
		row.LatestFailure = run.Failure
	}
	row.FailedRuns++
	row.DailyFailed[day]++
	row.FailedCostMicros += run.CostMicros
	failure := &pb.FactoryHealthFailure{
		Id: run.ID.String(), AutomationId: row.Id, AutomationName: row.Name,
		FinishedAt: timestamppb.New(run.FinishedAt), CostMicros: run.CostMicros, Reason: run.Failure,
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
