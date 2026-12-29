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
	workspace, imported     *velocityPRGroup
}

func (scope velocityScope) period(from, until time.Time, details bool) *pb.FactoryMetricVelocityPeriod {
	report := &pb.FactoryMetricVelocityPeriod{AsOf: scope.now.Format(time.DateOnly)}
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
		report.PrActivity = scope.prActivity(p.velocityWindow)
		p.workspace, p.imported = newVelocityPRGroup(len(p.daily)), newVelocityPRGroup(len(p.daily))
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
	if details {
		report.Workspace, report.Imported = p.workspace.finish(), p.imported.finish()
	}
	for i := range p.daily {
		date := from.AddDate(0, 0, i).Format(time.DateOnly)
		day := &pb.FactoryMetricVelocityDay{Date: date, Totals: p.daily[i].finish()}
		if details {
			day.Workspace, day.Imported = &p.workspace.days[i], &p.imported.days[i]
		}
		report.Days = append(report.Days, day)
	}
	report.Sources, report.People, report.Labels = p.sources.sorted(), p.people.sorted(), p.labels.sorted()
	return report
}

// GitHub provides only the PRs outside the workspace task report.
func (scope velocityScope) prActivity(window velocityWindow) *pb.FactoryMetricPRActivity {
	data := scope.data.PRActivity
	if data == nil {
		return nil
	}
	result := &pb.FactoryMetricPRActivity{}
	if data.GroupLinked {
		result.Linked = &pb.FactoryMetricLinkedPRs{}
	}
	if hasMetricTaskFilters(scope.req) {
		return result
	}
	// Allow a scheduled refresh to start on the next tick and finish its read.
	const staleAfter = models.FactoryVelocityPRRefreshInterval + 15*time.Minute
	stale := !data.SyncedThrough.IsZero() && data.SyncedThrough.Before(window.end.Add(-staleAfter))
	result.Repositories = data.Repositories
	result.GithubAvailable = true
	result.GithubPending = data.Pending
	result.GithubFailed = data.Failed
	result.GithubBackfilling = data.Backfilling
	result.GithubIncomplete = data.Incomplete || window.start.AddDate(0, 0, -6).Before(data.HistoryStart) || stale
	for _, pr := range data.PRs {
		closed := pr.ClosedAt != nil && pr.ClosedAt.Before(window.end)
		if row := metricPRAt(window, pr.OpenedAt, pr.MergedAt, closed); row != nil {
			result.Github = append(result.Github, row)
		}
	}
	return result
}

// Earlier PRs only contribute to the rolling median on their merge date.
func metricPRAt(window velocityWindow, start time.Time, mergedAt *time.Time, closed bool) *pb.FactoryMetricPR {
	merged := mergedAt != nil && mergedAt.Before(window.end)
	if !start.Before(window.end) || (start.Before(window.start) && (!merged || mergedAt.Before(window.start.AddDate(0, 0, -6)))) {
		return nil
	}
	row := &pb.FactoryMetricPR{Opened: start.UTC().Format(time.DateOnly), Closed: closed && !merged}
	if merged {
		row.Merged = mergedAt.UTC().Format(time.DateOnly)
		if !mergedAt.Before(start) {
			minutes := mergedAt.Sub(start).Minutes()
			row.MergeMinutes = &minutes
		}
	}
	return row
}

func (p *velocityPeriod) addTrackedPR(pr *models.FactoryMetricVelocityPR) {
	activity := p.report.PrActivity
	if activity == nil {
		return
	}
	row := metricPRAt(p.velocityWindow, pr.CreatedAt, pr.MergedAt, pr.ClosedAtEnd)
	if row == nil {
		return
	}
	switch {
	case activity.Linked != nil:
		activity.Linked.Prs = append(activity.Linked.Prs, row)
	case pr.Imported:
		activity.Imported = append(activity.Imported, row)
	default:
		activity.Created = append(activity.Created, row)
	}
}

func (p *velocityPeriod) day(at time.Time) *velocityBucket {
	return &p.daily[p.dayIndex(at)]
}

func (p *velocityPeriod) dayIndex(at time.Time) int {
	return int(at.Sub(p.start) / (24 * time.Hour))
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
		for _, bucket := range append(buckets, p.day(task.CreatedAt)) {
			bucket.addCreatedTask(task)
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
	p.addTrackedPR(pr)
	linked := p.contains(pr.CreatedAt)
	merged := pr.MergedAt != nil && p.contains(*pr.MergedAt)
	closed := (pr.MergedAt == nil || !pr.MergedAt.Before(p.end)) && slices.ContainsFunc(pr.Closures, p.contains)
	if !linked && !merged && !closed {
		return
	}
	p.report.HasTaskActivity = true
	group := p.workspace
	if pr.Imported {
		group = p.imported
	}
	if group == nil {
		return
	}
	if merged {
		group.totals.Merged++
	}
	if closed {
		group.totals.ClosedUnmerged++
	}
	if linked {
		group.addLinked(pr, p.dayIndex(pr.CreatedAt), p.end)
	}
}

type velocityPRGroup struct {
	totals  pb.FactoryMetricVelocityPRs
	days    []pb.FactoryMetricVelocityPRStatus
	minutes []float64
}

func newVelocityPRGroup(days int) *velocityPRGroup {
	return &velocityPRGroup{
		totals: pb.FactoryMetricVelocityPRs{Status: &pb.FactoryMetricVelocityPRStatus{}},
		days:   make([]pb.FactoryMetricVelocityPRStatus, days),
	}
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
	totals pb.FactoryMetricVelocityTotals
	cycles []float64
}

// Completion rate follows the current outcome of each task created in the
// period. A later completion changes this rate, but not the completion date.
func (b *velocityBucket) addCreatedTask(task *models.FactoryMetricVelocityTask) {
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
		case models.FactoryWorkOrderResultPRClosed:
			counts.PrClosed++
		case models.FactoryWorkOrderResultManualRejected:
			counts.Rejected++
		case models.FactoryWorkOrderResultArchived, models.FactoryWorkOrderResultRejected:
			counts.Archived++
		case models.FactoryWorkOrderResultFailed:
			counts.Failed++
		}
	}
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
