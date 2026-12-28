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
		options.addTask(task.Owners, task.Labels)
		if metricTaskMatches(req, task.Owners, task.Labels) {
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

// A task can fail on several days but counts only once in the headline.
type healthBucket struct {
	totals   pb.FactoryHealthTotals
	affected map[uuid.UUID]bool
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

func (b *healthBucket) finish() *pb.FactoryHealthTotals {
	b.totals.AffectedTasks = int32(len(b.affected))
	return &b.totals
}

type healthPeriod struct {
	from, cutoff time.Time
	details      bool
	daily        []healthBucket
	total        healthBucket
	rows         map[uuid.UUID]*pb.FactoryHealthAutomation
	failures     map[failureKey]*recurringFailure
	taskRuns     map[uuid.UUID]*healthTaskRuns
	report       *pb.FactoryHealthPeriod
}

type healthTaskRuns struct {
	activity pb.FactoryHealthTaskActivity
	failedBy map[uuid.UUID]bool
	repeated bool
}

func (scope healthScope) period(from, until time.Time, details bool) *pb.FactoryHealthPeriod {
	p := healthPeriod{
		from: from, cutoff: until, details: details,
		daily:    make([]healthBucket, int(until.Sub(from)/(24*time.Hour))),
		taskRuns: make(map[uuid.UUID]*healthTaskRuns),
		report:   &pb.FactoryHealthPeriod{},
	}
	if scope.now.Before(until) {
		p.cutoff = scope.now
	}
	if details {
		p.rows = make(map[uuid.UUID]*pb.FactoryHealthAutomation)
		p.failures = make(map[failureKey]*recurringFailure)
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
	slices.SortFunc(p.report.Tasks, func(a, b *pb.FactoryHealthTaskActivity) int {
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
			p.addRunDetail(p.rows[id], day, run, task)
		}
	}
	p.report.RecurringFailures = topRecurringFailures(p.failures)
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
		latest := healthTaskAt(task, p.cutoff)
		if p.details && runs != nil {
			activity := &runs.activity
			activity.Key, activity.Title = task.Key, task.Title
			activity.Archived = task.Archived
			activity.State = serializeWorkOrderState(latest.State)
			activity.Result = serializeWorkOrderResult(latest.Result)
			p.report.Tasks = append(p.report.Tasks, activity)
		}
		if !task.CreatedAt.Before(p.from) || !latest.At.Before(p.from) || latest.State == models.FactoryWorkOrderStateOpen {
			p.report.HasTaskActivity = true
		}
	}
}

func (p *healthPeriod) addRunDetail(row *pb.FactoryHealthAutomation, day int, run *models.FactoryHealthRun, task *models.FactoryHealthTask) {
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
	reason := cmp.Or(run.Failure, "Run failed")
	key := failureKey{automationID: row.Id, nodeID: run.FailureNodeID}
	if key.nodeID == "" {
		key.reason = reason
	}
	group := p.failures[key]
	if group == nil {
		group = &recurringFailure{
			summary: &pb.FactoryHealthRecurringFailure{AutomationId: row.Id, NodeId: key.nodeID, FirstFailureAt: at},
			tasks:   make(map[string]int32),
		}
		p.failures[key] = group
	}
	group.summary.Count++
	group.summary.Reason = reason
	group.summary.LastFailureAt = at
	group.latest = run
	if task != nil && task.CreatedAt.Before(p.cutoff) {
		group.tasks[task.Key]++
	}
}

// Node names can change or be shared. Non-node failures group by their reason.
type failureKey struct {
	automationID, nodeID, reason string
}

type recurringFailure struct {
	summary *pb.FactoryHealthRecurringFailure
	latest  *models.FactoryHealthRun
	tasks   map[string]int32
}

func topRecurringFailures(groups map[failureKey]*recurringFailure) []*pb.FactoryHealthRecurringFailure {
	const limit = 5
	var repeated []*recurringFailure
	for _, group := range groups {
		if group.summary.Count > 1 {
			repeated = append(repeated, group)
		}
	}
	// Resolve ties in the same order as the failed runs list.
	slices.SortFunc(repeated, func(a, b *recurringFailure) int {
		return cmp.Or(cmp.Compare(b.summary.Count, a.summary.Count),
			b.latest.FinishedAt.Compare(a.latest.FinishedAt), slices.Compare(b.latest.ID[:], a.latest.ID[:]))
	})
	var results []*pb.FactoryHealthRecurringFailure
	for _, group := range repeated[:min(limit, len(repeated))] {
		summary := group.summary
		for key, count := range group.tasks {
			summary.Tasks = append(summary.Tasks, &pb.FactoryHealthAffectedTask{TaskKey: key, Count: count})
		}
		slices.SortFunc(summary.Tasks, func(a, b *pb.FactoryHealthAffectedTask) int {
			return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.TaskKey, b.TaskKey))
		})
		results = append(results, summary)
	}
	return results
}

func healthTaskAt(task *models.FactoryHealthTask, cutoff time.Time) models.FactoryHealthEvent {
	for _, event := range slices.Backward(task.Events) {
		if event.At.Before(cutoff) {
			return event
		}
	}
	return models.FactoryHealthEvent{}
}
