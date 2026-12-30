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

func (columns velocityColumns) sorted(board []models.FactoryLineStage) []*pb.FactoryMetricTaskColumn {
	for position, stage := range board {
		// A removed column can have a position beyond the current board.
		// Keep Done last even when the selected tasks used that column.
		if stage.Key == models.CanvasColumnKeyDone {
			position = math.MaxInt
		}
		columns[stage.Key] = models.FactoryMetricTaskVisit{Key: stage.Key, Name: stage.Name, Position: position}
	}
	ordered := slices.SortedFunc(maps.Values(columns), func(a, b models.FactoryMetricTaskVisit) int {
		return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.Key, b.Key))
	})
	result := make([]*pb.FactoryMetricTaskColumn, 0, len(ordered))
	for _, column := range ordered {
		result = append(result, &pb.FactoryMetricTaskColumn{Key: column.Key, Name: column.Name})
	}
	return result
}

type velocityTransition struct {
	from, to, outcome string
}

type velocityTransitions map[velocityTransition]*pb.FactoryMetricTaskTransition

func (b *velocityBucket) addTaskFlow(task *models.FactoryMetricVelocityTask, outcome string) {
	if len(task.Visits) == 0 {
		return
	}
	if b.transitions == nil {
		b.transitions = make(velocityTransitions)
		b.totals.TaskFlow = &pb.FactoryMetricTaskFlow{}
	}
	if task.TimeToClose != nil && (outcome == "completed" || outcome == "rejected" || outcome == "failed") {
		b.totals.TaskFlow.TimedClosures++
		b.totals.TaskFlow.TotalCloseSeconds += task.TimeToClose.Seconds()
	}

	// An entry measures time in the first column. Each subsequent link
	// measures time in the column the task left.
	first := task.Visits[0]
	b.transitions.add(velocityTransition{to: first.Key}, first.Duration)
	for i, visit := range task.Visits {
		if i+1 == len(task.Visits) {
			b.transitions.add(velocityTransition{from: visit.Key, outcome: outcome}, visit.Duration)
			return
		}
		b.transitions.add(velocityTransition{from: visit.Key, to: task.Visits[i+1].Key}, visit.Duration)
	}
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
