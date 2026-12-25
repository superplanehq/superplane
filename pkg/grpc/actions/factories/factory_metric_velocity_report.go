package factories

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func buildFactoryMetricVelocityReport(data *models.FactoryMetricVelocityData, from, until, now time.Time, req *pb.DescribeFactoryMetricVelocityRequest) *pb.DescribeFactoryMetricVelocityResponse {
	choices := newMetricChoices(data.Automations)
	for _, run := range data.Runs {
		choices.addAutomation(run.AutomationID)
	}
	scope := velocityScope{
		data: data, req: req, now: now,
		tasks: make(map[uuid.UUID]*models.FactoryMetricVelocityTask),
	}
	for i := range data.Tasks {
		task := &data.Tasks[i]
		choices.addTask(task.Owners, task.Labels)
		if metricTaskMatches(req, task.Owners, task.Labels) {
			scope.tasks[task.ID] = task
		}
	}
	return &pb.DescribeFactoryMetricVelocityResponse{
		Current:     scope.period(from, until, true),
		Previous:    scope.period(from.Add(-until.Sub(from)), from, false),
		Owners:      choices.owners.sorted(),
		Labels:      choices.labels.sorted(),
		Automations: choices.automations.sorted(),
	}
}

type velocityScope struct {
	data  *models.FactoryMetricVelocityData
	req   *pb.DescribeFactoryMetricVelocityRequest
	now   time.Time
	tasks map[uuid.UUID]*models.FactoryMetricVelocityTask
}

type velocityPeriod struct {
	velocityWindow
	report                  *pb.FactoryMetricVelocityPeriod
	total                   velocityBucket
	daily                   []velocityBucket
	sources, people, labels velocityRows
}

func (scope velocityScope) period(from, until time.Time, details bool) *pb.FactoryMetricVelocityPeriod {
	report := &pb.FactoryMetricVelocityPeriod{}
	p := velocityPeriod{
		velocityWindow: velocityWindow{start: from, end: until},
		report:         report,
		daily:          make([]velocityBucket, int(until.Sub(from)/(24*time.Hour))),
	}
	if scope.now.Before(until) {
		p.end = scope.now
	}
	if details {
		p.sources, p.people, p.labels = make(velocityRows), make(velocityRows), make(velocityRows)
		report.Workspace, report.Imported = &pb.FactoryMetricVelocityPRs{}, &pb.FactoryMetricVelocityPRs{}
	}

	// Automation selection applies to tasks linked to matching runs in this
	// period. A run in the previous period cannot select a current task.
	linked := p.addRuns(scope)
	selected := func(id uuid.UUID) bool {
		task := scope.tasks[id]
		return task != nil && task.CreatedAt.Before(p.end) && (len(scope.req.AutomationIds) == 0 || linked[id])
	}
	for id, task := range scope.tasks {
		if selected(id) {
			p.addTask(task)
		}
	}
	for i := range scope.data.PullRequests {
		pr := &scope.data.PullRequests[i]
		if selected(pr.TaskID) && pr.CreatedAt.Before(p.end) {
			p.addPullRequest(pr)
		}
	}

	report.Totals = p.total.finish()
	for i := range p.daily {
		date := from.AddDate(0, 0, i).Format(time.DateOnly)
		report.Days = append(report.Days, &pb.FactoryMetricVelocityDay{Date: date, Totals: p.daily[i].finish()})
	}
	report.Sources, report.People, report.Labels = p.sources.sorted(), p.people.sorted(), p.labels.sorted()
	return report
}

func (p *velocityPeriod) day(at time.Time) *velocityBucket {
	return &p.daily[int(at.Sub(p.start)/(24*time.Hour))]
}

func (p *velocityPeriod) addRuns(scope velocityScope) map[uuid.UUID]bool {
	linked := make(map[uuid.UUID]bool)
	requiresTask := len(scope.req.OwnerIds) > 0 || len(scope.req.Labels) > 0
	for _, run := range scope.data.Runs {
		if !p.contains(run.FinishedAt) || !metricAutomationMatches(scope.req, run.AutomationID) {
			continue
		}
		if requiresTask && (run.TaskID == nil || scope.tasks[*run.TaskID] == nil) {
			continue
		}
		if run.TaskID != nil {
			linked[*run.TaskID] = true
		}
		day := p.day(run.FinishedAt)
		p.total.totals.FinishedRuns++
		day.totals.FinishedRuns++
		if run.Failed {
			p.total.totals.FailedRuns++
			day.totals.FailedRuns++
		}
	}
	return linked
}

// Preserve the first start across retries. Count the last closure in the
// period even if the task reopens. Count a reopened task once.
func (p *velocityPeriod) addTask(task *models.FactoryMetricVelocityTask) {
	var started, reopened time.Time
	var latest, closure models.FactoryMetricVelocityEvent
	for _, event := range task.Events {
		if !event.At.Before(p.end) {
			break
		}
		if started.IsZero() && event.State == models.FactoryWorkOrderStateOpen {
			started = event.At
		}
		if reopened.IsZero() && latest.Result == models.FactoryWorkOrderResultCompleted &&
			event.State != models.FactoryWorkOrderStateClosed && p.contains(event.At) {
			reopened = event.At
		}
		if event.State == models.FactoryWorkOrderStateClosed && p.contains(event.At) {
			closure = event
		}
		latest = event
	}
	if p.contains(task.CreatedAt) || p.contains(latest.At) || latest.State == models.FactoryWorkOrderStateOpen {
		p.report.HasTaskActivity = true
	}
	if !p.contains(started) && closure.At.IsZero() && reopened.IsZero() {
		return
	}
	buckets := p.taskBuckets(task)
	if p.contains(started) {
		for _, bucket := range append(buckets, p.day(started)) {
			bucket.totals.Started++
		}
	}
	if !reopened.IsZero() {
		for _, bucket := range append(buckets, p.day(reopened)) {
			bucket.totals.Reopened++
		}
	}
	if !closure.At.IsZero() {
		for _, bucket := range append(buckets, p.day(closure.At)) {
			bucket.closeTask(closure, started)
		}
	}
}

func (p *velocityPeriod) addPullRequest(pr *models.FactoryMetricVelocityPR) {
	linked := p.contains(pr.CreatedAt)
	merged := pr.MergedAt != nil && p.contains(*pr.MergedAt)
	closed := (pr.MergedAt == nil || !pr.MergedAt.Before(p.end)) && slices.ContainsFunc(pr.Closures, p.contains)
	if !linked && !merged && !closed {
		return
	}
	p.report.HasTaskActivity = true
	group := p.report.Workspace
	if pr.Imported {
		group = p.report.Imported
	}
	if group == nil {
		return
	}
	if linked {
		group.Linked++
	}
	if merged {
		group.Merged++
	}
	if closed {
		group.ClosedUnmerged++
	}
}

type velocityBucket struct {
	totals pb.FactoryMetricVelocityTotals
	cycles []float64
}

func (b *velocityBucket) closeTask(event models.FactoryMetricVelocityEvent, started time.Time) {
	startedByClosure := !started.IsZero() && !event.At.Before(started)
	switch event.Result {
	case models.FactoryWorkOrderResultCompleted:
		b.totals.Completed++
		if startedByClosure {
			b.cycles = append(b.cycles, event.At.Sub(started).Minutes())
		}
	case models.FactoryWorkOrderResultManualRejected, models.FactoryWorkOrderResultPRClosed:
		b.totals.Rejected++
		if startedByClosure {
			b.totals.RejectedAfterStart++
		}
	case models.FactoryWorkOrderResultFailed:
		b.totals.FailedTasks++
	case models.FactoryWorkOrderResultArchived, models.FactoryWorkOrderResultRejected:
		b.totals.Archived++
	}
}

func (b *velocityBucket) finish() *pb.FactoryMetricVelocityTotals {
	b.totals.TimedTasks = int32(len(b.cycles))
	b.totals.MedianCycleMinutes = medianFloats(b.cycles)
	return &b.totals
}

type velocityRow struct {
	name, avatar string
	velocityBucket
}

type velocityRows map[string]*velocityRow

func (rows velocityRows) get(id, name string) *velocityRow {
	if rows[id] == nil {
		rows[id] = &velocityRow{name: name}
	}
	return rows[id]
}

func (p *velocityPeriod) taskBuckets(task *models.FactoryMetricVelocityTask) []*velocityBucket {
	buckets := []*velocityBucket{&p.total}
	if p.people == nil {
		return buckets
	}
	person := p.people.get(metricPrimaryOwner(task.Owners))
	person.avatar = task.OwnerAvatarURL
	source := cmp.Or(task.Source, "Unknown source")
	origin := p.sources.get("source-"+source, source)
	buckets = append(buckets, &person.velocityBucket, &origin.velocityBucket)
	if len(task.Labels) == 0 {
		return append(buckets, &p.labels.get("unlabeled", "Unlabeled").velocityBucket)
	}
	if len(task.Labels) > 1 {
		p.report.OverlappingLabels = true
	}
	for _, label := range task.Labels {
		buckets = append(buckets, &p.labels.get("label-"+label, label).velocityBucket)
	}
	return buckets
}

func (rows velocityRows) sorted() []*pb.FactoryMetricVelocityRow {
	var result []*pb.FactoryMetricVelocityRow
	for id, row := range rows {
		result = append(result, &pb.FactoryMetricVelocityRow{
			Id: id, Name: row.name, AvatarUrl: row.avatar, Totals: row.finish(),
		})
	}
	slices.SortFunc(result, func(a, b *pb.FactoryMetricVelocityRow) int {
		return cmp.Or(cmp.Compare(b.Totals.Completed, a.Totals.Completed), cmp.Compare(b.Totals.Started, a.Totals.Started), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Id, b.Id))
	})
	return result
}
