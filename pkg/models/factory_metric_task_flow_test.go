package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactoryLoadMetricTaskFlow(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "task-flow")
	canvas, _ := createPlanningCanvas(t, org.ID, f.ID, user)
	line, err := f.CreateLine(db, "Delivery", []FactoryLineStep{{AppID: canvas.ID}})
	require.NoError(t, err)
	line.Stages[1].Name = "Implement"
	line.Stages = append(line.Stages[:2:2], FactoryLineStage{Key: "custom-docs", Name: "Docs", Kind: FactoryLineStagePhase},
		line.Stages[2], line.Stages[3])
	line.Stages[4].Name = "Delivered"
	line.Stages[3].AutoAdvance = new(false)
	require.NoError(t, db.Model(line).UpdateColumn("stages", line.Stages).Error)

	start := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	until := start.Add(time.Hour)
	board, err := f.LoadMetricTaskFlow(db, nil)
	require.NoError(t, err)
	require.Equal(t, line.StagesValue(), board)

	create := func(name string, at time.Time, open bool) *FactoryWorkOrder {
		t.Helper()
		task, err := f.CreateWorkOrder(db, name, "", &user, nil, nil)
		require.NoError(t, err)
		require.NoError(t, db.Model(task).UpdateColumn("created_at", at).Error)
		if open {
			_, err = task.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
			require.NoError(t, err)
		}
		return task
	}
	draft := create("Waiting", start, false)
	imported := create("Imported PR", start, true)
	_, _, err = line.RecordPassedStageWithoutRun(db, imported, 0)
	require.NoError(t, err)
	caller, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, moveErr := imported.MoveWaitingFromRun(tx, caller.ID, CanvasColumnKeyVerify, FactoryTaskMoveTo{Stage: CanvasColumnKeyDone})
		return moveErr
	}))
	create("Outside cohort", start.Add(-time.Hour), false)

	archived := create("Multiple steps", start, true)
	docs := uuid.New()
	finished := start.Add(6 * time.Hour)
	dispatch := FactoryWorkOrderLineDispatch{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: archived.ID,
		LineID: line.ID, LineName: line.Name, State: FactoryWorkOrderLineDispatchStateFinished,
		Result: CanvasRunResultPassed, CurrentStageKey: CanvasColumnKeyVerify,
		Stages: line.Stages,
		Steps: datatypes.JSONSlice[FactoryLineStep]{
			{StageKey: "phase-0"}, {AppID: docs, StageKey: "custom-docs", StageName: "Old name"}, {StageKey: "custom-docs"},
		},
		CreatedAt: start.Add(time.Hour), FinishedAt: &finished, UpdatedAt: start.Add(8 * time.Hour),
	}
	require.NoError(t, db.Create(&dispatch).Error)
	// The second column queues half an hour before its first run.
	require.NoError(t, dispatch.RecordStepExecutionQueued(db, archived, &FactoryWorkOrderQueueItem{StepName: "Docs"}, &dispatch.Steps[1]))
	require.NoError(t, db.Model(&FactoryWorkOrderEvent{}).Where("work_order_id = ? AND type = ?", archived.ID, factory.EventTypeLineStepExecutionQueued).
		UpdateColumn("created_at", start.Add(150*time.Minute)).Error)
	for i, hour := range []time.Duration{2, 3, 4} {
		execution := FactoryWorkOrderExecution{
			ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: archived.ID,
			LineID: line.ID, LineDispatchID: dispatch.ID, StepIndex: i, CreatedAt: start.Add(hour * time.Hour),
			Status: FactoryWorkOrderExecutionStatusFinished, Result: CanvasRunResultPassed,
		}
		require.NoError(t, db.Create(&execution).Error)
	}
	_, err = archived.Close(db, FactoryWorkOrderResultArchived, &user)
	require.NoError(t, err)
	require.NoError(t, db.Model(&FactoryWorkOrderEvent{}).
		Where("work_order_id = ? AND type = ? AND data->>'toState' = ?", archived.ID, factory.EventTypeOrderStatusUpdated, FactoryWorkOrderStateClosed).
		UpdateColumn("created_at", start.Add(10*time.Hour)).Error)

	// Velocity follows a creation cohort to its current state, even when it
	// finishes after the selected period.
	data, err := f.LoadMetricVelocity(db, start.Add(-time.Hour), until, start, false)
	require.NoError(t, err)
	selected := map[uuid.UUID]*FactoryMetricVelocityTask{}
	for i := range data.Tasks {
		task := &data.Tasks[i]
		if !task.CreatedAt.Before(start) && task.CreatedAt.Before(until) {
			selected[task.ID] = task
		}
	}
	_, err = f.LoadMetricTaskFlow(db, selected)
	require.NoError(t, err)
	require.Len(t, data.Tasks, 4)
	for _, task := range data.Tasks {
		switch task.ID {
		case draft.ID:
			require.Equal(t, []FactoryMetricTaskVisit{{Key: "backlog", Name: "Backlog"}}, task.Visits)
		case imported.ID:
			require.Len(t, task.Visits, 1)
			require.Equal(t, "verify", task.Visits[0].Key)
			require.NotNil(t, task.Visits[0].Duration)
			require.NotNil(t, task.TimeToClose)
		case archived.ID:
			require.Equal(t, 10*time.Hour, *task.TimeToClose)
			require.Equal(t, []FactoryMetricTaskVisit{
				{Key: "backlog", Name: "Backlog", Duration: new(time.Hour)},
				{Key: "phase-0", Name: "Implement", Position: 1, Duration: new(90 * time.Minute)},
				{Key: "custom-docs", Name: "Docs", Position: 2, Duration: new(210 * time.Minute)},
				{Key: "verify", Name: "Verify", Position: 3, Duration: new(4 * time.Hour)},
			}, task.Visits)
		default:
			require.Empty(t, task.Visits)
		}
	}
}

func TestMetricTaskFlowReturnToDraft(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	columns := map[string]FactoryMetricTaskVisit{
		"backlog": {Key: "backlog"},
		"review":  {Key: "review", Position: 1},
	}
	history := metricTaskHistory{
		Events:     []metricTaskEvent{{At: start.Add(10 * time.Minute), State: FactoryWorkOrderStateDraft}},
		Dispatches: []metricTaskDispatch{{Started: start.Add(time.Minute), Current: "review", Steps: []metricTaskStep{{Key: "review", At: start.Add(time.Minute)}}}},
	}
	task := FactoryMetricVelocityTask{CreatedAt: start, State: FactoryWorkOrderStateDraft}
	history.apply(&task, columns)
	require.Equal(t, []FactoryMetricTaskVisit{
		{Key: "backlog", Duration: new(time.Minute)},
		{Key: "review", Position: 1, Duration: new(9 * time.Minute)},
		{Key: "backlog"},
	}, task.Visits)
}

func TestMetricTaskFlowRetry(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	at := func(minute int) time.Time { return start.Add(time.Duration(minute) * time.Minute) }
	a, b := uuid.New(), uuid.New()
	columns := map[string]FactoryMetricTaskVisit{
		"backlog": {Key: "backlog"},
		"review":  {Key: "review", Position: 1},
		"verify":  {Key: "verify", Position: 2},
	}
	history := metricTaskHistory{
		Events: []metricTaskEvent{
			{At: at(1), DispatchID: a, Key: "review", Initial: true},
			{At: at(4), State: FactoryWorkOrderStateClosed},
			{At: at(10), State: FactoryWorkOrderStateDraft},
			{At: at(14), DispatchID: b, Key: "review", Initial: true},
			{At: at(17), DispatchID: b, Key: "verify"},
			{At: at(25), DispatchID: b, Key: "done"},
			{At: at(25), State: FactoryWorkOrderStateClosed},
		},
		Dispatches: []metricTaskDispatch{
			{ID: a, Started: at(1), Current: "review"},
			{ID: b, Started: at(14), Current: "done", Steps: []metricTaskStep{{Key: "review", At: at(16)}}},
		},
	}
	task := FactoryMetricVelocityTask{CreatedAt: start, State: FactoryWorkOrderStateClosed}
	history.apply(&task, columns)
	require.Equal(t, new(19*time.Minute), task.TimeToClose)
	require.Equal(t, []FactoryMetricTaskVisit{
		{Key: "backlog", Duration: new(time.Minute)},
		{Key: "review", Position: 1, Duration: new(3 * time.Minute)},
		{Key: "backlog", Duration: new(4 * time.Minute)},
		{Key: "review", Position: 1, Duration: new(3 * time.Minute)},
		{Key: "verify", Position: 2, Duration: new(8 * time.Minute)},
	}, task.Visits)
}

func TestMetricTaskFlowPartialHistory(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	id := uuid.New()
	columns := map[string]FactoryMetricTaskVisit{
		"backlog": {Key: "backlog"}, "implement": {Key: "implement"}, "verify": {Key: "verify"},
	}
	history := metricTaskHistory{
		Events: []metricTaskEvent{
			{At: start.Add(10 * time.Minute), DispatchID: id, Key: "verify"},
			{At: start.Add(30 * time.Minute), State: FactoryWorkOrderStateClosed},
		},
		Dispatches: []metricTaskDispatch{
			{ID: id, Started: start.Add(time.Minute), Current: "verify", Steps: []metricTaskStep{
				{Key: "implement", At: start.Add(2 * time.Minute)},
				{Key: "verify", At: start.Add(15 * time.Minute)},
			}},
		},
	}
	task := FactoryMetricVelocityTask{CreatedAt: start, State: FactoryWorkOrderStateClosed}
	history.apply(&task, columns)
	require.Equal(t, []FactoryMetricTaskVisit{
		{Key: "backlog", Duration: new(time.Minute)},
		{Key: "implement"},
		{Key: "verify", Duration: new(20 * time.Minute)},
	}, task.Visits)
}

func TestMetricTaskFlowMissingBoundary(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	id := uuid.New()
	columns := map[string]FactoryMetricTaskVisit{
		"backlog": {Key: "backlog"}, "implement": {Key: "implement"}, "verify": {Key: "verify"},
	}
	for _, recorded := range []bool{false, true} {
		history := metricTaskHistory{
			Events: []metricTaskEvent{{At: start.Add(30 * time.Minute), State: FactoryWorkOrderStateClosed}},
			Dispatches: []metricTaskDispatch{
				{ID: id, Started: start.Add(time.Minute), Current: "done", Steps: []metricTaskStep{
					{Key: "implement", At: start.Add(2 * time.Minute)},
					{Key: "implement", At: start.Add(3 * time.Minute)},
				}},
			},
		}
		if recorded {
			// A writer was disabled while this dispatch was active.
			history.Events = append(history.Events, metricTaskEvent{At: start.Add(time.Minute), DispatchID: id, Initial: true, Key: "implement"})
			history.Dispatches[0].Current = "verify"
		}
		task := FactoryMetricVelocityTask{CreatedAt: start, State: FactoryWorkOrderStateClosed}
		history.apply(&task, columns)
		require.GreaterOrEqual(t, len(task.Visits), 2)
		require.Nil(t, task.Visits[1].Duration)
		if recorded {
			require.Equal(t, FactoryMetricTaskVisit{Key: "verify"}, task.Visits[2])
		}
	}
}
