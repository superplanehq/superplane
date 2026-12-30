package factories

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

const mergeTrendDays = 7

func buildFactoryMetricVelocityReport(data *models.FactoryMetricVelocityData, from, until, now time.Time, req *pb.DescribeFactoryMetricVelocityRequest) *pb.DescribeFactoryMetricVelocityResponse {
	choices := newMetricChoices(data.Automations)
	for _, run := range data.Runs {
		choices.addAutomation(run.AutomationID)
	}
	for i := range data.Tasks {
		task := &data.Tasks[i]
		choices.addTask(task.Owners, task.Labels)
	}
	scope := velocityScope{data: data, req: req, now: now}
	return &pb.DescribeFactoryMetricVelocityResponse{
		Current:     scope.period(from, until, true),
		Previous:    scope.period(from.Add(-until.Sub(from)), from, false),
		Owners:      choices.owners.sorted(),
		Labels:      choices.labels.sorted(),
		Automations: choices.automations.sorted(),
	}
}

type velocityScope struct {
	data *models.FactoryMetricVelocityData
	req  *pb.DescribeFactoryMetricVelocityRequest
	now  time.Time
}

type velocityPeriod struct {
	velocityWindow
	report                  *pb.FactoryMetricVelocityPeriod
	total                   velocityBucket
	daily                   []velocityBucket
	sources, people, labels velocityRows
	workspace, imported     *velocityPRGroup
	columns                 velocityColumns
}

func metricVelocityWindow(from, until, now time.Time) velocityWindow {
	if now.Before(until) {
		until = now
	}
	return velocityWindow{start: from, end: until}
}

func (w velocityWindow) matchesRun(req factoryMetricsRequest, run models.FactorySpendRun) bool {
	return w.contains(run.FinishedAt) && metricAutomationMatches(req, run.AutomationID)
}

// Load flow history only for the creation cohort. The activity report also
// counts tasks created earlier and runs linked to tasks created later.
func (w velocityWindow) createdTasks(data *models.FactoryMetricVelocityData, req factoryMetricsRequest) map[uuid.UUID]*models.FactoryMetricVelocityTask {
	tasks := w.velocityTasks(data, req)
	maps.DeleteFunc(tasks, func(_ uuid.UUID, task *models.FactoryMetricVelocityTask) bool {
		return !w.contains(task.CreatedAt)
	})
	return tasks
}

func (w velocityWindow) velocityTasks(data *models.FactoryMetricVelocityData, req factoryMetricsRequest) map[uuid.UUID]*models.FactoryMetricVelocityTask {
	var linked map[uuid.UUID]bool
	if len(req.GetAutomationIds()) > 0 {
		linked = make(map[uuid.UUID]bool)
		for _, run := range data.Runs {
			if run.TaskID != nil && w.matchesRun(req, run) {
				linked[*run.TaskID] = true
			}
		}
	}
	tasks := make(map[uuid.UUID]*models.FactoryMetricVelocityTask)
	for i := range data.Tasks {
		task := &data.Tasks[i]
		if (linked == nil || linked[task.ID]) && metricTaskMatches(req, task.Owners, task.Labels) {
			tasks[task.ID] = task
		}
	}
	return tasks
}

func (scope velocityScope) period(from, until time.Time, details bool) *pb.FactoryMetricVelocityPeriod {
	report := &pb.FactoryMetricVelocityPeriod{AsOf: scope.now.Format(time.DateOnly)}
	p := velocityPeriod{
		velocityWindow: metricVelocityWindow(from, until, scope.now),
		report:         report,
		daily:          make([]velocityBucket, int(until.Sub(from)/(24*time.Hour))),
	}
	if details {
		p.sources, p.people, p.labels = make(velocityRows), make(velocityRows), make(velocityRows)
		p.workspace, p.imported = newVelocityPRGroup(len(p.daily)), newVelocityPRGroup(len(p.daily))
		p.columns = newVelocityColumns(scope.data.TaskColumns)
	}

	tasks := p.velocityTasks(scope.data, scope.req)
	p.addRuns(scope, tasks)
	for _, task := range tasks {
		if task.CreatedAt.Before(p.end) {
			p.addTask(task)
		}
	}
	for i := range scope.data.PullRequests {
		pr := &scope.data.PullRequests[i]
		task := tasks[pr.TaskID]
		if task != nil && task.CreatedAt.Before(p.end) && pr.CreatedAt.Before(p.end) {
			p.addPullRequest(pr)
		}
	}

	report.Totals = p.total.finish()
	if details {
		report.TaskColumns = p.columns.sorted()
		report.Workspace, report.Imported = p.workspace.finish(), p.imported.finish()
		report.Repositories = scope.data.RepositoryMerges.Repositories
		report.RepositoryMergesIncomplete = scope.data.RepositoryMerges.Incomplete
		report.RepositoryMergesPending = scope.data.RepositoryMerges.Pending
	}
	for i := range p.daily {
		date := from.AddDate(0, 0, i).Format(time.DateOnly)
		day := &pb.FactoryMetricVelocityDay{Date: date, Totals: p.daily[i].finish()}
		if details {
			day.Workspace, day.Imported = &p.workspace.days[i], &p.imported.days[i]
			day.CreatedMerges, day.ImportedMerges = p.workspace.merges[i], p.imported.merges[i]
			created, imported := p.workspace.rollingMinutes[i], p.imported.rollingMinutes[i]
			day.CreatedMedianMergeMinutes = mergeMedian(created)
			day.ImportedMedianMergeMinutes = mergeMedian(imported)
			day.CombinedMedianMergeMinutes = mergeMedian(slices.Concat(created, imported))
			day.OtherMerges = scope.data.RepositoryMerges.ByDay[date]
		}
		report.Days = append(report.Days, day)
	}
	report.Sources, report.People, report.Labels = p.sources.sorted(), p.people.sorted(), p.labels.sorted()
	return report
}

func (p *velocityPeriod) day(at time.Time) *velocityBucket {
	return &p.daily[p.dayIndex(at)]
}

func (p *velocityPeriod) dayIndex(at time.Time) int {
	return int(at.Sub(p.start) / (24 * time.Hour))
}

func (p *velocityPeriod) addRuns(scope velocityScope, tasks map[uuid.UUID]*models.FactoryMetricVelocityTask) {
	requiresTask := len(scope.req.OwnerIds) > 0 || len(scope.req.Labels) > 0
	for _, run := range scope.data.Runs {
		if !p.matchesRun(scope.req, run) {
			continue
		}
		if requiresTask && (run.TaskID == nil || tasks[*run.TaskID] == nil) {
			continue
		}
		day := p.day(run.FinishedAt)
		p.total.totals.FinishedRuns++
		day.totals.FinishedRuns++
		if run.Failed {
			p.total.totals.FailedRuns++
			day.totals.FailedRuns++
		}
	}
}

// Preserve the first start across retries. Only the last transition before
// the cutoff can establish a closed outcome. Count a reopened task once.
func (p *velocityPeriod) addTask(task *models.FactoryMetricVelocityTask) {
	var started, reopened time.Time
	var latest models.FactoryMetricVelocityEvent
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
		latest = event
	}
	created := p.contains(task.CreatedAt)
	if created || p.contains(latest.At) || latest.State == models.FactoryWorkOrderStateOpen {
		p.report.HasTaskActivity = true
	}
	closed := latest.State == models.FactoryWorkOrderStateClosed && p.contains(latest.At)
	if !created && !p.contains(started) && !closed && reopened.IsZero() {
		return
	}
	buckets := p.taskBuckets(task)
	if created {
		p.day(task.CreatedAt).addCreatedTask(task)
		var flow velocityTaskFlow
		if p.columns != nil {
			flow = p.columns.recordTask(task)
		}
		for _, bucket := range buckets {
			outcome := bucket.addCreatedTask(task)
			if p.columns != nil {
				bucket.addTaskFlow(flow, outcome)
			}
		}
	}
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
	if closed {
		for _, bucket := range append(buckets, p.day(latest.At)) {
			bucket.closeTask(latest, started)
		}
	}
}

func (p *velocityPeriod) addPullRequest(pr *models.FactoryMetricVelocityPR) {
	group := p.workspace
	if pr.Imported {
		group = p.imported
	}
	// Earlier merges can affect the line without counting as activity in this period.
	if group != nil && pr.MergedAt != nil && pr.MergedAt.Before(p.end) && !pr.MergedAt.Before(pr.CreatedAt) {
		index := p.dayIndex(pr.MergedAt.UTC().Truncate(24 * time.Hour))
		minutes := pr.MergedAt.Sub(pr.CreatedAt).Minutes()
		for i := max(0, index); i < min(index+mergeTrendDays, len(p.daily)); i++ {
			group.rollingMinutes[i] = append(group.rollingMinutes[i], minutes)
		}
	}
	linked := p.contains(pr.CreatedAt)
	merged := pr.MergedAt != nil && p.contains(*pr.MergedAt)
	closed := (pr.MergedAt == nil || !pr.MergedAt.Before(p.end)) && slices.ContainsFunc(pr.Closures, p.contains)
	if !linked && !merged && !closed {
		return
	}
	p.report.HasTaskActivity = true
	if group == nil {
		return
	}
	if merged {
		group.totals.Merged++
		group.merges[p.dayIndex(*pr.MergedAt)]++
	}
	if closed {
		group.totals.ClosedUnmerged++
	}
	if linked {
		group.addLinked(pr, p.dayIndex(pr.CreatedAt), p.end)
	}
}

type velocityPRGroup struct {
	totals         pb.FactoryMetricVelocityPRs
	days           []pb.FactoryMetricVelocityPRStatus
	merges         []int32
	minutes        []float64
	rollingMinutes [][]float64
}

func newVelocityPRGroup(days int) *velocityPRGroup {
	return &velocityPRGroup{
		totals:         pb.FactoryMetricVelocityPRs{Status: &pb.FactoryMetricVelocityPRStatus{}},
		days:           make([]pb.FactoryMetricVelocityPRStatus, days),
		merges:         make([]int32, days),
		rollingMinutes: make([][]float64, days),
	}
}

func mergeMedian(minutes []float64) *float64 {
	if len(minutes) == 0 {
		return nil
	}
	return new(medianFloats(minutes))
}

// A PR contributes to exactly one status on the day it entered the workspace.
func (g *velocityPRGroup) addLinked(pr *models.FactoryMetricVelocityPR, index int, end time.Time) {
	g.totals.Linked++
	day := &g.days[index]
	switch {
	case pr.MergedAt != nil && pr.MergedAt.Before(end):
		day.Merged++
		g.totals.Status.Merged++
		// A PR can already be merged when it is imported.
		if !pr.MergedAt.Before(pr.CreatedAt) {
			g.minutes = append(g.minutes, pr.MergedAt.Sub(pr.CreatedAt).Minutes())
		}
	case pr.ClosedAtEnd:
		day.Closed++
		g.totals.Status.Closed++
	default:
		day.Open++
		g.totals.Status.Open++
	}
}

func (g *velocityPRGroup) finish() *pb.FactoryMetricVelocityPRs {
	g.totals.TimedMerges = int32(len(g.minutes))
	g.totals.MedianMergeMinutes = medianFloats(g.minutes)
	return &g.totals
}

type velocityBucket struct {
	totals      pb.FactoryMetricVelocityTotals
	cycles      []float64
	transitions velocityTransitions
	visits      map[string]*pb.FactoryMetricTaskVisit
}

// Completion rate follows the current outcome of each task created in the
// period. A later completion changes this rate, but not the completion date.
func (b *velocityBucket) addCreatedTask(task *models.FactoryMetricVelocityTask) string {
	if b.totals.CreatedTasks == nil {
		b.totals.CreatedTasks = &pb.FactoryMetricVelocityOutcomes{}
	}
	counts := b.totals.CreatedTasks
	counts.Total++
	if len(task.Labels) > 1 {
		counts.OverlappingLabels = true
	}
	switch task.State {
	case models.FactoryWorkOrderStateDraft:
		counts.Draft++
	case models.FactoryWorkOrderStateOpen:
		counts.Open++
	case models.FactoryWorkOrderStateClosed:
		switch task.Result {
		case models.FactoryWorkOrderResultCompleted:
			counts.Completed++
			return "completed"
		case models.FactoryWorkOrderResultPRClosed:
			counts.PrClosed++
			return "rejected"
		case models.FactoryWorkOrderResultManualRejected:
			counts.Rejected++
			return "rejected"
		case models.FactoryWorkOrderResultArchived, models.FactoryWorkOrderResultRejected:
			counts.Archived++
			return "archived"
		case models.FactoryWorkOrderResultFailed:
			counts.Failed++
			return "failed"
		}
	}
	return task.State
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
	if b.totals.TaskFlow != nil {
		b.finishTaskFlow()
	}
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
