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
	from := time.Now().UTC().Truncate(time.Microsecond)
	_, err = task.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
	require.NoError(t, err)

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
	line, err := f.CreateLine(db, "Check", nil)
	require.NoError(t, err)
	insertOrderLineDispatch(t, db, line, task, FactoryWorkOrderLineDispatchStateFinished)
	dispatch, err := task.LatestLineDispatch(db)
	require.NoError(t, err)
	require.NoError(t, db.Create(&FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: task.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, RunID: &failed, StepName: "Check",
		Status: FactoryWorkOrderExecutionStatusFinished, Result: CanvasRunResultFailed,
	}).Error)
	child := run(CanvasRunResultFailed, from, &failed, true)
	independent := run(CanvasRunResultPassed, from, &failed, false)
	standalone := run(CanvasRunResultPassed, from.Add(time.Second), nil, false)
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
	require.Len(t, report.Runs, 4)
	require.Equal(t, &task.ID, report.Runs[0].TaskID)
	require.Equal(t, failed, report.Runs[1].ID)
	require.Equal(t, &task.ID, report.Runs[1].TaskID)
	require.True(t, report.Runs[1].Failed)
	require.EqualValues(t, 124, report.Runs[1].CostMicros)
	require.NotContains(t, report.Runs[1].Failure, "Private provider error")
	require.Equal(t, standalone, report.Runs[2].ID)
	require.Nil(t, report.Runs[2].TaskID)
	require.Equal(t, independent, report.Runs[3].ID)
	require.Equal(t, &task.ID, report.Runs[3].TaskID)
	require.False(t, report.Runs[3].Failed)
	require.EqualValues(t, 650, report.Runs[3].CostMicros)

	require.Len(t, report.Tasks, 1)
	row := report.Tasks[0]
	require.Equal(t, f.WorkOrderKey(task.Number), row.Key)
	require.Equal(t, &user, row.OwnerID)
	require.Equal(t, []string{"Tests"}, row.Labels)
	require.Len(t, row.Events, 2)
	require.Equal(t, FactoryWorkOrderStateClosed, row.Events[0].State)
	require.Equal(t, FactoryWorkOrderResultArchived, row.Events[0].Result)
	require.Equal(t, FactoryWorkOrderStateOpen, row.Events[1].State)
	require.Empty(t, row.Events[1].Result)

	next, err := f.LoadHealth(db, until.Add(time.Hour), until.Add(2*time.Hour), false)
	require.NoError(t, err)
	require.Empty(t, next.Runs)
	require.Equal(t, canvas.Name, next.Automations[canvas.ID])
	require.Len(t, next.Tasks, 1)
	require.Empty(t, next.Tasks[0].Labels)
}

func TestFactoryLoadHealthFailureReasons(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "health")
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	now := time.Now().UTC().Truncate(time.Second)
	failedRun := func(channel, eventType string, data map[string]any) uuid.UUID {
		t.Helper()
		run := CanvasRun{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
			State: CanvasRunStateFinished, Result: CanvasRunResultFailed, CreatedAt: &now, FinishedAt: &now,
		}
		require.NoError(t, db.Create(&run).Error)
		root := CanvasEvent{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, RunID: run.ID, Channel: "default",
			State: CanvasEventStateRouted, Data: NewJSONValue(map[string]any{}), CreatedAt: &now,
		}
		require.NoError(t, db.Create(&root).Error)
		// A component can finish successfully and still emit a failure.
		execution := CanvasNodeExecution{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, RunID: run.ID, RootEventID: root.ID, EventID: root.ID,
			State: CanvasNodeExecutionStateFinished, Result: CanvasNodeExecutionResultPassed,
		}
		require.NoError(t, db.Create(&execution).Error)
		require.NoError(t, db.Create(&CanvasEvent{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, RunID: run.ID, ExecutionID: &execution.ID,
			Channel: channel, State: CanvasEventStateRouted, CreatedAt: &now,
			Data: NewJSONValue(map[string]any{"type": eventType, "data": data}),
		}).Error)
		return run.ID
	}

	want := make(map[uuid.UUID]string)
	want[failedRun("failed", "runnerSuperPlane.finished", map[string]any{
		"exit_code": 1, "error": "private command",
	})] = "Runner exited with code 1"
	want[failedRun("failed", "runner.finished", map[string]any{
		"exit_code": "private value",
	})] = "Run failed"
	pending := map[string]any{"key": "status:build", "name": "build", "status": "pending"}
	missing := map[string]any{"key": "", "name": "deploy", "status": "pending"}
	want[failedRun("timedOut", "github.pullRequestChecks", map[string]any{
		"checks": []any{pending}, "selectedChecks": []any{pending, missing},
	})] = "Expected CI check missing"
	want[failedRun("timedOut", "github.pullRequestChecks", map[string]any{
		"checks": []any{pending}, "selectedChecks": []any{pending},
	})] = "CI check still pending"
	want[failedRun("limitReached", "pullRequest.activityAdded", nil)] = "Automatic fixes reached the attempt limit"

	report, err := f.LoadHealth(db, now.Add(-time.Minute), now.Add(time.Minute), false)
	require.NoError(t, err)
	got := make(map[uuid.UUID]string)
	for _, run := range report.Runs {
		got[run.ID] = run.Failure
	}
	require.Equal(t, want, got)
}
