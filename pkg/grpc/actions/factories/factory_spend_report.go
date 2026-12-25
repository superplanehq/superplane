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

func buildFactorySpendReport(data *models.FactorySpendData, from, until time.Time, req *pb.DescribeFactorySpendRequest) *pb.DescribeFactorySpendResponse {
	options := newMetricChoices(data.Automations)
	for _, item := range data.Usage {
		options.addAutomation(item.AutomationID)
	}
	for _, run := range data.Runs {
		options.addAutomation(run.AutomationID)
	}
	for i := range data.Tasks {
		task := &data.Tasks[i]
		options.addTask(task.Owners, task.Labels)
	}

	previous := from.Add(-until.Sub(from))
	return &pb.DescribeFactorySpendResponse{
		Current:     buildSpendPeriod(data, from, until, req, options.automations),
		Previous:    buildSpendPeriod(data, previous, from, req, options.automations),
		Owners:      options.owners.sorted(),
		Labels:      options.labels.sorted(),
		Automations: options.automations.sorted(),
	}
}

type metricOptions map[string]string

type metricChoices struct {
	owners      metricOptions
	labels      metricOptions
	automations metricOptions
}

func newMetricChoices(names map[uuid.UUID]string) metricChoices {
	choices := metricChoices{
		owners:      metricOptions{"unassigned": "No Owner"},
		labels:      make(metricOptions),
		automations: make(metricOptions),
	}
	for id, name := range names {
		choices.automations[id.String()] = cmp.Or(name, "Unknown automation")
	}
	return choices
}

func (choices metricChoices) addAutomation(id uuid.UUID) {
	key := id.String()
	if _, known := choices.automations[key]; !known {
		if id == uuid.Nil {
			choices.automations[key] = "Unknown automation"
			return
		}
		choices.automations[key] = "Deleted automation"
	}
}

func (choices metricChoices) addTask(owners []models.FactoryMetricOwner, labels []string) {
	for _, owner := range owners {
		choices.owners[owner.ID.String()] = owner.Name
	}
	for _, label := range labels {
		choices.labels[label] = label
	}
}

func (options metricOptions) sorted() []*pb.FactorySpendOption {
	rows := make([]*pb.FactorySpendOption, 0, len(options))
	for id, name := range options {
		rows = append(rows, &pb.FactorySpendOption{Id: id, Name: name})
	}
	slices.SortFunc(rows, func(a, b *pb.FactorySpendOption) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Id, b.Id))
	})
	return rows
}

// Breakdowns credit the first assignee, even when another assignee matches the filter.
func metricPrimaryOwner(owners []models.FactoryMetricOwner) (string, string) {
	if len(owners) == 0 {
		return "unassigned", "No Owner"
	}
	return owners[0].ID.String(), owners[0].Name
}

func metricAutomationMatches(req factoryMetricsRequest, id uuid.UUID) bool {
	ids := req.GetAutomationIds()
	return len(ids) == 0 || slices.Contains(ids, id.String())
}

func metricTaskMatches(req factoryMetricsRequest, owners []models.FactoryMetricOwner, labels []string) bool {
	if !metricOwnersMatch(owners, req.GetOwnerIds()) {
		return false
	}
	selected := req.GetLabels()
	return len(selected) == 0 || slices.ContainsFunc(labels, func(label string) bool { return slices.Contains(selected, label) })
}

func metricOwnersMatch(owners []models.FactoryMetricOwner, selected []string) bool {
	if len(selected) == 0 {
		return true
	}
	if len(owners) == 0 {
		return slices.Contains(selected, "unassigned")
	}
	return slices.ContainsFunc(owners, func(owner models.FactoryMetricOwner) bool {
		return slices.Contains(selected, owner.ID.String())
	})
}

type spendRows map[string]*pb.FactorySpendRow

func (rows spendRows) get(id, name string, days int) *pb.FactorySpendRow {
	if rows[id] == nil {
		rows[id] = &pb.FactorySpendRow{Id: id, Name: name}
		if days > 0 {
			rows[id].DailyMicros = make([]int64, days)
		}
	}
	return rows[id]
}

func (rows spendRows) sorted() []*pb.FactorySpendRow {
	return slices.SortedFunc(maps.Values(rows), func(a, b *pb.FactorySpendRow) int {
		return cmp.Or(cmp.Compare(b.SpendMicros, a.SpendMicros), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Id, b.Id))
	})
}

type spendPeriod struct {
	*pb.FactorySpendPeriod
	names       metricOptions
	dayIndex    map[string]int
	models      spendRows
	people      spendRows
	sources     spendRows
	labels      spendRows
	automations spendRows
}

func buildSpendPeriod(data *models.FactorySpendData, from, until time.Time, req *pb.DescribeFactorySpendRequest, names metricOptions) *pb.FactorySpendPeriod {
	p := &spendPeriod{
		FactorySpendPeriod: &pb.FactorySpendPeriod{},
		names:              names,
		dayIndex:           make(map[string]int),
		models:             make(spendRows),
		people:             make(spendRows),
		sources:            make(spendRows),
		labels:             make(spendRows),
		automations:        make(spendRows),
	}
	for date := from; date.Before(until); date = date.AddDate(0, 0, 1) {
		key := date.Format(time.DateOnly)
		p.dayIndex[key] = len(p.Days)
		p.Days = append(p.Days, &pb.FactorySpendDay{Date: key})
	}

	tasks := p.selectTasks(data, from, until, req)
	requiresTask := len(req.Labels) > 0 || len(req.OwnerIds) > 0
	for _, run := range data.Runs {
		if run.FinishedAt.Before(from) || !run.FinishedAt.Before(until) || !metricAutomationMatches(req, run.AutomationID) {
			continue
		}
		if requiresTask && (run.TaskID == nil || tasks[*run.TaskID] == nil) {
			continue
		}
		p.addRun(run)
	}
	for _, usage := range data.Usage {
		var task *spendTask
		if usage.TaskID != nil {
			task = tasks[*usage.TaskID]
		}
		if requiresTask && task == nil {
			continue
		}

		// Task costs include all automations and earlier charges through this cutoff.
		day, inPeriod := p.dayIndex[usage.Date]
		if task != nil && (inPeriod || usage.Date < p.Days[0].Date) {
			p.addTaskCost(task, day, usage.ModelMicros+usage.ComputeMicros)
		}
		if inPeriod && metricAutomationMatches(req, usage.AutomationID) {
			p.addUsage(usage, task, day)
		}
	}

	// Each task adds its balance on creation or reopening and removes it after closure.
	for i := 1; i < len(p.Days); i++ {
		p.Days[i].TaskCount += p.Days[i-1].TaskCount
		p.Days[i].TaskCostMicros += p.Days[i-1].TaskCostMicros
	}
	for _, row := range p.automations {
		slices.Reverse(row.RecentFailures)
	}
	p.Models, p.People, p.Sources = p.models.sorted(), p.people.sorted(), p.sources.sorted()
	p.Labels, p.Automations = p.labels.sorted(), p.automations.sorted()
	return p.FactorySpendPeriod
}

// A finished run can have no cost. A charge can arrive before a run finishes.
func (p *spendPeriod) linkedTasks(data *models.FactorySpendData, req *pb.DescribeFactorySpendRequest) map[uuid.UUID]bool {
	if len(req.AutomationIds) == 0 {
		return nil
	}
	linked := make(map[uuid.UUID]bool)
	for _, run := range data.Runs {
		_, inPeriod := p.dayIndex[run.FinishedAt.UTC().Format(time.DateOnly)]
		if inPeriod && run.TaskID != nil && metricAutomationMatches(req, run.AutomationID) {
			linked[*run.TaskID] = true
		}
	}
	for _, usage := range data.Usage {
		_, inPeriod := p.dayIndex[usage.Date]
		if inPeriod && usage.TaskID != nil && metricAutomationMatches(req, usage.AutomationID) {
			linked[*usage.TaskID] = true
		}
	}
	return linked
}

type spendTask struct {
	windows  []spendWindow
	metadata *models.FactorySpendTask
	rows     []*pb.FactorySpendRow
}

type spendWindow struct{ first, end int }

// Count a task once per period, and only on days when it was open for some
// part of the day. Closing and reopening on the same day leaves no gap.
func spendWindows(task *models.FactorySpendTask, from, until time.Time) []spendWindow {
	if !task.CreatedAt.Before(until) || (task.ClosedAt != nil && task.ClosedAt.Before(from)) {
		return nil
	}
	index := func(at time.Time) int { return int(at.UTC().Truncate(24*time.Hour).Sub(from) / (24 * time.Hour)) }
	first := max(0, index(task.CreatedAt))
	end := index(until)
	if task.ClosedAt != nil {
		end = min(end, index(*task.ClosedAt)+1)
	}
	var windows []spendWindow
	for _, gap := range task.ClosedGaps {
		stop := min(end, index(gap.ClosedAt)+1)
		restart := index(gap.ReopenedAt)
		if restart <= stop {
			continue
		}
		if first < stop {
			windows = append(windows, spendWindow{first, stop})
		}
		first = max(first, restart)
	}
	if first < end {
		windows = append(windows, spendWindow{first, end})
	}
	return windows
}

func (p *spendPeriod) selectTasks(data *models.FactorySpendData, from, until time.Time, req *pb.DescribeFactorySpendRequest) map[uuid.UUID]*spendTask {
	linked := p.linkedTasks(data, req)
	tasks := make(map[uuid.UUID]*spendTask)
	for i := range data.Tasks {
		task := &data.Tasks[i]
		if linked != nil && !linked[task.ID] {
			continue
		}
		if !metricTaskMatches(req, task.Owners, task.Labels) {
			continue
		}

		entry := &spendTask{metadata: task, windows: spendWindows(task, from, until)}
		tasks[task.ID] = entry
		if len(entry.windows) == 0 {
			// Intake and late charges still belong to the original owner and source.
			continue
		}
		entry.rows = p.taskRows(task)
		p.TaskCount++
		for _, window := range entry.windows {
			p.Days[window.first].TaskCount++
			if window.end < len(p.Days) {
				p.Days[window.end].TaskCount--
			}
		}
		for _, row := range entry.rows {
			row.TaskCount++
		}
		p.addTaskCost(entry, 0, task.OpeningMicros)
	}
	return tasks
}

func (p *spendPeriod) addTaskCost(task *spendTask, day int, amount int64) {
	if len(task.windows) == 0 {
		return
	}
	p.TaskCostMicros += amount
	for _, row := range task.rows {
		row.TaskCostMicros += amount
	}
	for _, window := range task.windows {
		if day >= window.end {
			continue
		}
		p.Days[max(window.first, day)].TaskCostMicros += amount
		if window.end < len(p.Days) {
			p.Days[window.end].TaskCostMicros -= amount
		}
	}
}

func (p *spendPeriod) taskRows(task *models.FactorySpendTask) []*pb.FactorySpendRow {
	id, name := metricPrimaryOwner(task.Owners)
	owner := p.people.get(id, name, len(p.Days))
	owner.AvatarUrl = task.OwnerAvatarURL
	source := cmp.Or(task.Source, "Unknown source")
	rows := []*pb.FactorySpendRow{owner, p.sources.get("source-"+source, source, len(p.Days))}
	if len(task.Labels) == 0 {
		return append(rows, p.labels.get("unlabeled", "Unlabeled", 0))
	}
	for _, label := range task.Labels {
		rows = append(rows, p.labels.get("label-"+label, label, 0))
	}
	return rows
}

func (p *spendPeriod) automation(id uuid.UUID) *pb.FactorySpendRow {
	key := id.String()
	return p.automations.get(key, p.names[key], len(p.Days))
}

func (p *spendPeriod) addRun(run models.FactorySpendRun) {
	row := p.automation(run.AutomationID)
	row.FinishedRuns++
	if run.Failed {
		row.FailedRuns++
	}
	// LoadSpend returns the newest runs first.
	if len(row.RecentFailures) < 24 {
		row.RecentFailures = append(row.RecentFailures, run.Failed)
	}
}

func (p *spendPeriod) addUsage(usage models.FactorySpendUsage, task *spendTask, day int) {
	p.ModelMicros += usage.ModelMicros
	p.ComputeMicros += usage.ComputeMicros
	p.Days[day].ModelMicros += usage.ModelMicros
	p.Days[day].ComputeMicros += usage.ComputeMicros
	if usage.ModelMicros != 0 {
		model := cmp.Or(usage.Model, "Unknown model")
		p.models.get(model, model, 0).SpendMicros += usage.ModelMicros
	}
	cost := usage.ModelMicros + usage.ComputeMicros
	automation := p.automation(usage.AutomationID)
	automation.SpendMicros += cost
	automation.DailyMicros[day] += cost
	for _, row := range p.usageRows(task) {
		row.SpendMicros += cost
		if len(row.DailyMicros) > 0 {
			row.DailyMicros[day] += cost
		}
	}
}

func (p *spendPeriod) usageRows(task *spendTask) []*pb.FactorySpendRow {
	if task == nil {
		return []*pb.FactorySpendRow{
			p.people.get("standalone", "Standalone runs", len(p.Days)),
			p.sources.get("standalone", "Standalone runs", len(p.Days)),
		}
	}
	if task.rows == nil {
		task.rows = p.taskRows(task.metadata)
	}
	return task.rows
}
