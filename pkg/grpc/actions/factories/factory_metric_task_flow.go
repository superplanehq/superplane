package factories

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

type velocityColumns map[string]models.FactoryMetricTaskVisit

func newVelocityColumns(board []models.FactoryLineStage) velocityColumns {
	columns := make(velocityColumns, len(board))
	for position, stage := range board {
		// A removed column can have a position beyond the current board.
		// Keep Done last even when the selected tasks used that column.
		if stage.Key == models.CanvasColumnKeyDone {
			position = math.MaxInt
		}
		columns[stage.Key] = models.FactoryMetricTaskVisit{Key: stage.Key, Name: stage.Name, Position: position}
	}
	return columns
}

func (columns velocityColumns) sorted() []*pb.FactoryMetricTaskColumn {
	ordered := slices.SortedFunc(maps.Values(columns), compareVelocityColumns)
	result := make([]*pb.FactoryMetricTaskColumn, 0, len(ordered))
	for _, column := range ordered {
		result = append(result, &pb.FactoryMetricTaskColumn{Key: column.Key, Name: column.Name})
	}
	return result
}

func compareVelocityColumns(a, b models.FactoryMetricTaskVisit) int {
	return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.Key, b.Key))
}

type velocityTaskFlow struct {
	elapsed map[string]*time.Duration
	path    []string
	current string
	closure *time.Duration
}

// Measure every visit. Erase loops only on the path drawn by the chart.
func (columns velocityColumns) recordTask(task *models.FactoryMetricVelocityTask) velocityTaskFlow {
	flow := velocityTaskFlow{elapsed: make(map[string]*time.Duration), closure: task.TimeToClose}
	for i, visit := range task.Visits {
		key := visit.Key
		if _, exists := columns[key]; !exists {
			columns[key] = visit
		}
		flow.current = key
		total, seen := flow.elapsed[key]
		switch {
		case !seen:
			flow.elapsed[key] = visit.Duration
		case total != nil && visit.Duration != nil:
			flow.elapsed[key] = new(*total + *visit.Duration)
		case i < len(task.Visits)-1 || task.State == models.FactoryWorkOrderStateClosed:
			// An untimed completed visit makes the total unknown. An ongoing
			// visit leaves the previous completed duration intact.
			flow.elapsed[key] = nil
		}
		if index := slices.Index(flow.path, key); index >= 0 {
			flow.path = flow.path[:index+1]
			continue
		}
		flow.path = append(flow.path, key)
	}
	// Reordering a board can make a past path impossible to draw. Never
	// reorder visits or invent a shortcut between unrelated columns.
	if !slices.IsSortedFunc(flow.path, func(a, b string) int {
		return compareVelocityColumns(columns[a], columns[b])
	}) {
		flow.path = nil
	}
	return flow
}

type velocityTransition struct {
	from, to, outcome string
}

type velocityTransitions map[velocityTransition]*pb.FactoryMetricTaskTransition

func (b *velocityBucket) addTaskFlow(flow velocityTaskFlow, outcome string) {
	if b.transitions == nil {
		b.transitions = make(velocityTransitions)
		b.visits = make(map[string]*pb.FactoryMetricTaskVisit)
		b.totals.TaskFlow = &pb.FactoryMetricTaskFlow{}
	}
	if flow.closure != nil && (outcome == "completed" || outcome == "rejected" || outcome == "failed") {
		b.totals.TaskFlow.TimedClosures++
		b.totals.TaskFlow.TotalCloseSeconds += flow.closure.Seconds()
	}
	for key, duration := range flow.elapsed {
		visit := b.visits[key]
		if visit == nil {
			visit = &pb.FactoryMetricTaskVisit{ColumnKey: key}
			b.visits[key] = visit
		}
		visit.Tasks++
		if duration != nil {
			visit.TimedTasks++
			visit.TotalSeconds += duration.Seconds()
		}
		if key == flow.current {
			switch outcome {
			case models.FactoryWorkOrderStateOpen:
				visit.Open++
			case models.FactoryWorkOrderStateDraft:
				visit.Draft++
			}
		}
	}

	// An entry measures time in the first column. Each subsequent link
	// measures time in the column the task left.
	for i, key := range flow.path {
		if i == 0 {
			b.transitions.add(velocityTransition{to: key}, flow.elapsed[key])
		}
		if i+1 == len(flow.path) {
			b.transitions.add(velocityTransition{from: key, outcome: outcome}, flow.elapsed[key])
			break
		}
		b.transitions.add(velocityTransition{from: key, to: flow.path[i+1]}, flow.elapsed[key])
	}
}

func (b *velocityBucket) finishTaskFlow() {
	b.totals.TaskFlow.Transitions = b.transitions.sorted()
	b.totals.TaskFlow.Visits = slices.SortedFunc(maps.Values(b.visits), func(a, b *pb.FactoryMetricTaskVisit) int {
		return cmp.Compare(a.ColumnKey, b.ColumnKey)
	})
}

func (transitions velocityTransitions) add(key velocityTransition, duration *time.Duration) {
	link := transitions[key]
	if link == nil {
		link = &pb.FactoryMetricTaskTransition{FromColumn: key.from, ToColumn: key.to, Outcome: key.outcome}
		transitions[key] = link
	}
	link.Tasks++
	if duration != nil {
		link.TimedTasks++
		link.TotalSeconds += duration.Seconds()
	}
}

func (transitions velocityTransitions) sorted() []*pb.FactoryMetricTaskTransition {
	return slices.SortedFunc(maps.Values(transitions), func(a, b *pb.FactoryMetricTaskTransition) int {
		return cmp.Or(cmp.Compare(a.FromColumn, b.FromColumn), cmp.Compare(a.ToColumn, b.ToColumn), cmp.Compare(a.Outcome, b.Outcome))
	})
}
