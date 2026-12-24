package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
)

func TestFactoryLoadHealth(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "health")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	task, err := f.CreateWorkOrder(db, "Fix tests", "", &user, []uuid.UUID{user}, nil)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Tests"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	_, err = task.Close(db, FactoryWorkOrderResultArchived, &user)
	require.NoError(t, err)
	_, err = task.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
	require.NoError(t, err)
	_, err = task.SetStatusNote(db, FactoryWorkOrderStatusNoteParams{Key: "review", Headline: "Waiting for review"})
	require.NoError(t, err)

	from := time.Now().UTC().Truncate(time.Second)
	until := from.Add(time.Hour)
	start := from.Add(-time.Minute)
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	shared, sharedNode := createPlanningCanvas(t, org.ID, f.ID, user)
	require.NoError(t, db.Model(shared).UpdateColumn("factory_id", nil).Error)
	run := func(result string, at time.Time, parent *uuid.UUID, useShared bool) uuid.UUID {
		t.Helper()
		r := CanvasRun{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
			State: CanvasRunStateFinished, Result: result, CreatedAt: &start, FinishedAt: &at,
			Errors: []RunError{{Message: "Private provider error"}},
		}
		if parent != nil {
			r.ParentRunID = parent
			r.ParentWorkflowID = &canvas.ID
		}
		if useShared {
			r.WorkflowID, r.NodeID, r.VersionID = shared.ID, sharedNode, *shared.LiveVersionID
		}
		require.NoError(t, db.Create(&r).Error)
		return r.ID
	}
	failed := run(CanvasRunResultFailed, from.Add(time.Minute), nil, false)
	require.NoError(t, task.RecordRefinementRun(db, failed))
	child := run(CanvasRunResultFailed, from, &failed, true)
	independent := run(CanvasRunResultPassed, from, &failed, false)
	run(CanvasRunResultCancelled, from, nil, false)
	run(CanvasRunResultFailed, until, nil, false)
	// A task-scoped automation can have no line execution or attached run.
	active := from.Add(2 * time.Minute)
	done := active.Add(time.Minute)
	require.NoError(t, db.Create(&CanvasRun{
		ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
		State: CanvasRunStateFinished, Result: CanvasRunResultPassed, CreatedAt: &active, FinishedAt: &done,
		FactoryContext: factoryRunContext(FactoryRunContext{FactoryID: f.ID.String(), WorkOrderID: task.ID.String()}),
	}).Error)

	charge := func(id uuid.UUID, at time.Time, cost int64) {
		t.Helper()
		require.NoError(t, db.Create(&WorkspaceUsageEvent{
			ID: uuid.New(), OrganizationID: org.ID, FactoryID: &f.ID,
			CanvasRunID: id, NodeExecutionID: uuid.New(), IdempotencyKey: uuid.NewString(),
			UsageKind: UsageKindModel, CostMicros: cost, OccurredAt: at, Model: "gpt-5",
		}).Error)
	}
	charge(failed, from, 120)
	charge(child, start, 4)
	charge(independent, from, 650)
	charge(failed, until, 5)

	report, err := f.LoadHealth(db, from, until, true)
	require.NoError(t, err)
	require.Len(t, report.Runs, 3)
	require.Equal(t, &task.ID, report.Runs[0].TaskID)
	require.Equal(t, failed, report.Runs[1].ID)
	require.Equal(t, &task.ID, report.Runs[1].TaskID)
	require.True(t, report.Runs[1].Failed)
	require.EqualValues(t, 124, report.Runs[1].CostMicros)
	require.NotContains(t, report.Runs[1].Failure, "Private provider error")
	require.Equal(t, independent, report.Runs[2].ID)
	require.False(t, report.Runs[2].Failed)
	require.Zero(t, report.Runs[2].CostMicros)

	require.Len(t, report.Tasks, 1)
	row := report.Tasks[0]
	require.Equal(t, f.WorkOrderKey(task.Number), row.Key)
	require.Equal(t, &user, row.OwnerID)
	require.Equal(t, []string{"Tests"}, row.Labels)
	require.Equal(t, "Waiting for review", row.WaitingFor)
	require.GreaterOrEqual(t, len(row.Events), 2)
	require.Equal(t, FactoryWorkOrderResultArchived, row.Events[len(row.Events)-2].Result)
	require.Equal(t, FactoryWorkOrderStateOpen, row.Events[len(row.Events)-1].State)
	require.Len(t, row.Executions, 2)
	require.True(t, row.Executions[0].StartedAt.Equal(start))
	require.True(t, row.Executions[0].FinishedAt.Equal(from.Add(time.Minute)))
	require.True(t, row.Executions[1].StartedAt.Equal(active))
	require.True(t, row.Executions[1].FinishedAt.Equal(done))

	next, err := f.LoadHealth(db, until.Add(time.Hour), until.Add(2*time.Hour), false)
	require.NoError(t, err)
	require.Empty(t, next.Runs)
	require.Equal(t, canvas.Name, next.Automations[canvas.ID])
	require.Len(t, next.Tasks, 1)
	require.Empty(t, next.Tasks[0].Labels)
}
