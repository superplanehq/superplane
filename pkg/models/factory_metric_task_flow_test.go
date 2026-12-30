package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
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
	require.NoError(t, db.Model(line).UpdateColumn("stages", line.Stages).Error)

	start := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Second)
	until := start.Add(time.Hour)
	empty := &FactoryMetricVelocityData{}
	require.NoError(t, f.LoadMetricTaskFlow(db, empty, start, until))
	require.Equal(t, line.StagesValue(), empty.TaskColumns)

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
	create("Outside cohort", start.Add(-time.Hour), false)

	archived := create("Multiple steps", start, true)
	finished := start.Add(6 * time.Hour)
	dispatch := FactoryWorkOrderLineDispatch{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: archived.ID,
		LineID: line.ID, LineName: line.Name, State: FactoryWorkOrderLineDispatchStateFinished,
		Result: CanvasRunResultPassed, CurrentStageKey: CanvasColumnKeyVerify,
		Steps: datatypes.JSONSlice[FactoryLineStep]{
			{StageKey: "phase-0"}, {StageKey: "custom-docs", StageName: "Old name"}, {StageKey: "custom-docs"},
		},
		CreatedAt: start.Add(time.Hour), FinishedAt: &finished, UpdatedAt: finished,
	}
	require.NoError(t, db.Create(&dispatch).Error)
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
	require.NoError(t, f.LoadMetricTaskFlow(db, data, start, until))
	require.Len(t, data.Tasks, 4)
	for _, task := range data.Tasks {
		switch task.ID {
		case draft.ID:
			require.Equal(t, []FactoryMetricTaskVisit{{Key: "backlog", Name: "Backlog"}}, task.Visits)
		case imported.ID:
			require.Equal(t, []FactoryMetricTaskVisit{{Key: "verify", Name: "Verify", Position: 3}}, task.Visits)
			require.Nil(t, task.TimeToClose)
		case archived.ID:
			require.Equal(t, 10*time.Hour, *task.TimeToClose)
			require.Equal(t, []FactoryMetricTaskVisit{
				{Key: "backlog", Name: "Backlog", Duration: new(time.Hour)},
				{Key: "phase-0", Name: "Implement", Position: 1, Duration: new(2 * time.Hour)},
				{Key: "custom-docs", Name: "Docs", Position: 2, Duration: new(3 * time.Hour)},
				{Key: "verify", Name: "Verify", Position: 3, Duration: new(4 * time.Hour)},
			}, task.Visits)
		default:
			require.Empty(t, task.Visits)
		}
	}
}

func TestMetricTaskFlowRetry(t *testing.T) {
	start := time.Now().UTC().Add(-time.Hour)
	columns := map[string]FactoryMetricTaskVisit{
		"backlog": {Key: "backlog"},
		"review":  {Key: "review", Position: 1},
		"verify":  {Key: "verify", Position: 2},
	}
	history := metricTaskHistory{
		Returns: []time.Time{start.Add(10 * time.Minute)},
		Dispatches: []metricTaskDispatch{
			{Started: start.Add(time.Minute), Current: "review"},
			{Started: start.Add(14 * time.Minute), Updated: start.Add(17 * time.Minute), Current: "verify",
				Steps: []metricTaskStep{{Key: "review", At: start.Add(14 * time.Minute)}}},
		},
	}
	task := FactoryMetricVelocityTask{CreatedAt: start, State: FactoryWorkOrderStateOpen}
	history.apply(&task, columns)
	require.Len(t, task.Visits, 3)
	require.Equal(t, "backlog", task.Visits[0].Key)
	require.Equal(t, new(5*time.Minute), task.Visits[0].Duration)
	require.Equal(t, "review", task.Visits[1].Key)
	require.Equal(t, new(12*time.Minute), task.Visits[1].Duration)
	require.Equal(t, "verify", task.Visits[2].Key)
	require.Nil(t, task.Visits[2].Duration)
}
