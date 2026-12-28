package models

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
)

func TestFactoryLoadHealth(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "health")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	secondary := createOrgUser(t, org.ID, "secondary").ID
	task, err := f.CreateWorkOrder(db, "Fix tests", "", &user, []uuid.UUID{user, secondary}, nil)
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
	dispatch, err := task.FindCurrentLineDispatch(db)
	require.NoError(t, err)
	execution := FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: task.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, RunID: &failed, StepName: "Check",
		Status: FactoryWorkOrderExecutionStatusFinished, Result: CanvasRunResultFailed,
	}
	require.NoError(t, db.Create(&execution).Error)
	child := run(CanvasRunResultFailed, from, &failed, true)
	billedToParent := run(CanvasRunResultPassed, from.Add(500*time.Millisecond), &failed, false)
	independent := run(CanvasRunResultPassed, from.Add(450*time.Millisecond), &failed, false)
	independentExecution := execution
	independentExecution.ID, independentExecution.RunID, independentExecution.Result = uuid.New(), &independent, CanvasRunResultPassed
	require.NoError(t, db.Create(&independentExecution).Error)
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

	charge := func(id uuid.UUID, at time.Time, cost int64, executionID *uuid.UUID) {
		t.Helper()
		require.NoError(t, db.Create(&WorkspaceUsageEvent{
			ID: uuid.New(), OrganizationID: org.ID, FactoryID: &f.ID,
			WorkOrderExecutionID: executionID,
			CanvasRunID:          id, NodeExecutionID: uuid.New(), IdempotencyKey: uuid.NewString(),
			UsageKind: UsageKindModel, CostMicros: cost, OccurredAt: at, Model: "gpt-5",
		}).Error)
	}
	charge(failed, from, 120, nil)
	charge(child, start, 4, nil)
	charge(billedToParent, from, 65, &execution.ID)
	charge(independent, from, 650, &independentExecution.ID)
	charge(failed, until, 5, &execution.ID)

	report, err := f.LoadHealth(db, from, until, true)
	require.NoError(t, err)
	require.Len(t, report.Runs, 5)
	require.Equal(t, &task.ID, report.Runs[0].TaskID)
	require.Equal(t, failed, report.Runs[1].ID)
	require.Equal(t, &task.ID, report.Runs[1].TaskID)
	require.True(t, report.Runs[1].Failed)
	require.EqualValues(t, 189, report.Runs[1].CostMicros)
	require.NotContains(t, report.Runs[1].Failure, "Private provider error")
	require.Equal(t, standalone, report.Runs[2].ID)
	require.Nil(t, report.Runs[2].TaskID)
	require.Equal(t, billedToParent, report.Runs[3].ID)
	require.Zero(t, report.Runs[3].CostMicros)
	require.Equal(t, independent, report.Runs[4].ID)
	require.Equal(t, &task.ID, report.Runs[4].TaskID)
	require.False(t, report.Runs[4].Failed)
	require.EqualValues(t, 650, report.Runs[4].CostMicros)

	require.Len(t, report.Tasks, 1)
	row := report.Tasks[0]
	require.Equal(t, f.WorkOrderKey(task.Number), row.Key)
	require.Len(t, row.Owners, 2)
	require.Equal(t, user, row.Owners[0].ID)
	require.Equal(t, secondary, row.Owners[1].ID)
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

	t.Run("filter failed runs before taking a page", func(t *testing.T) {
		unassigned, err := f.CreateWorkOrder(db, "Fix build", "", &user, nil, nil)
		require.NoError(t, err)
		parent := run(CanvasRunResultPassed, start, nil, false)
		require.NoError(t, db.Create(&FactoryWorkOrderAttachedRun{RunID: parent, WorkOrderID: task.ID, StageKey: "test", CreatedAt: start}).Error)
		require.NoError(t, db.Create(&FactoryWorkOrderAttachedRun{RunID: parent, WorkOrderID: unassigned.ID, StageKey: "test", CreatedAt: from}).Error)
		inherited := run(CanvasRunResultFailed, active.Add(-time.Second), &parent, false)
		unowned := run(CanvasRunResultFailed, active, nil, false)
		require.NoError(t, unassigned.RecordRefinementRun(db, unowned))
		taskless := run(CanvasRunResultFailed, done, nil, false)
		run(CanvasRunResultFailed, done.Add(time.Minute), nil, false)
		run(CanvasRunResultFailed, start, nil, false)

		filters := FactoryHealthFailureFilter{Now: done.Add(time.Second), Limit: 10}
		page, err := f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Len(t, page, 4)
		require.Equal(t, taskless, page[0].ID)
		require.Empty(t, page[0].TaskKey)
		require.Equal(t, row.Key, page[2].TaskKey)

		filters.Limit = 1
		filters.OwnerIDs = []string{"unassigned"}
		page, err = f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, unowned, page[0].ID)

		filters.OwnerIDs = []string{secondary.String()}
		filters.AutomationIDs = []string{canvas.ID.String()}
		filters.Labels = []string{"Other", "Tests"}
		page, err = f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, inherited, page[0].ID)
		require.Equal(t, row.Key, page[0].TaskKey)
		inheritedRun := page[0].FactoryHealthRun

		filters.BeforeTime, filters.BeforeID = page[0].FinishedAt, page[0].ID
		page, err = f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, report.Runs[1], page[0].FactoryHealthRun)
		require.Equal(t, row.Key, page[0].TaskKey)
		require.Equal(t, canvas.Name, page[0].AutomationName)

		updated, err := f.LoadHealth(db, from, until, true)
		require.NoError(t, err)
		require.Contains(t, updated.Runs, inheritedRun)

		filters.BeforeTime, filters.BeforeID = time.Time{}, uuid.Nil
		filters.OwnerIDs = nil
		filters.Labels = []string{"tests"}
		page, err = f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Empty(t, page)
		filters.Labels = nil
		filters.AutomationIDs = []string{shared.ID.String()}
		page, err = f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Empty(t, page)
	})

	t.Run("charge nested usage to the nearest failure even across pages", func(t *testing.T) {
		outer := run(CanvasRunResultFailed, from.Add(420*time.Millisecond), &independent, false)
		handled := run(CanvasRunResultFailed, from.Add(400*time.Millisecond), &outer, false)
		paid := run(CanvasRunResultPassed, from.Add(300*time.Millisecond), &handled, false)
		beforeChild := from.Add(-2 * time.Hour)
		require.NoError(t, db.Model(&CanvasRun{}).Where("id = ?", independent).
			UpdateColumn("created_at", beforeChild.Add(-time.Minute)).Error)
		require.NoError(t, db.Model(&CanvasRun{}).Where("id = ?", handled).UpdateColumn("created_at", beforeChild).Error)
		charge(handled, beforeChild, 30, &independentExecution.ID)
		charge(handled, from, 20, &independentExecution.ID)
		charge(paid, from, 70, &independentExecution.ID)
		report, err := f.LoadHealth(db, from, until, false)
		require.NoError(t, err)
		costs := make(map[uuid.UUID]int64)
		for _, r := range report.Runs {
			costs[r.ID] = r.CostMicros
		}
		require.EqualValues(t, 120, costs[handled])
		require.Zero(t, costs[outer])
		require.Zero(t, costs[paid])
		require.EqualValues(t, 650, costs[independent])

		filters := FactoryHealthFailureFilter{
			Now: until, Limit: 1, BeforeTime: from.Add(time.Minute), BeforeID: failed,
		}
		page, err := f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, outer, page[0].ID)
		require.Zero(t, page[0].CostMicros)

		filters.BeforeTime, filters.BeforeID = page[0].FinishedAt, page[0].ID
		page, err = f.ListHealthFailures(db, from, until, filters)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, handled, page[0].ID)
		require.EqualValues(t, 120, page[0].CostMicros)
	})

	t.Run("an older failure keeps its cost outside the report window", func(t *testing.T) {
		earlier := run(CanvasRunResultFailed, from.Add(-time.Second), &failed, false)
		charge(earlier, start, 40, &execution.ID)
		report, err := f.LoadHealth(db, from, until, false)
		require.NoError(t, err)
		parent := slices.IndexFunc(report.Runs, func(r FactoryHealthRun) bool { return r.ID == failed })
		require.NotEqual(t, -1, parent)
		require.EqualValues(t, 189, report.Runs[parent].CostMicros)
	})
}

func TestFactoryHealthKeepsInitiatingTaskAndFormerOwner(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "health-initiator")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	former := createOrgUser(t, org.ID, "former")
	task, err := f.CreateWorkOrder(db, "Initiating task", "", &user, []uuid.UUID{former.ID}, nil)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Tests"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := CanvasRun{
		ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
		State: CanvasRunStateFinished, Result: CanvasRunResultFailed, FinishedAt: &now,
		FactoryContext: factoryRunContext(FactoryRunContext{FactoryID: f.ID.String(), WorkOrderID: task.ID.String()}),
	}
	require.NoError(t, db.Create(&run).Error)
	followUp, err := f.CreateWorkOrder(db, "Follow-up task", "", &user, nil, &run.ID)
	require.NoError(t, err)
	require.NoError(t, task.RecordRefinementRun(db, run.ID))
	childAt := now.Add(time.Minute)
	childCanvas, childNode := createPlanningCanvas(t, org.ID, f.ID, user)
	child := CanvasRun{
		ID: uuid.New(), WorkflowID: childCanvas.ID, NodeID: childNode, VersionID: *childCanvas.LiveVersionID,
		State: CanvasRunStateFinished, Result: CanvasRunResultFailed, FinishedAt: &childAt,
		ParentRunID: &run.ID, ParentWorkflowID: &canvas.ID,
	}
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, db.Create(&WorkspaceUsageEvent{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: &f.ID, WorkOrderID: &followUp.ID,
		CanvasRunID: run.ID, NodeExecutionID: uuid.New(), IdempotencyKey: uuid.NewString(),
		UsageKind: UsageKindModel, CostMicros: 50, OccurredAt: now, Model: "gpt-5",
	}).Error)
	from, until := now.Add(-time.Hour), now.Add(time.Hour)
	report, err := f.LoadHealth(db, from, until, false)
	require.NoError(t, err)
	require.Len(t, report.Runs, 2)
	require.Equal(t, child.ID, report.Runs[0].ID)
	for _, row := range report.Runs {
		assert.Equal(t, &task.ID, row.TaskID)
	}

	require.NoError(t, former.SoftDelete(db, now, ""))
	spend, err := f.LoadSpend(db, from, until, false)
	require.NoError(t, err)
	index := slices.IndexFunc(spend.Tasks, func(row FactorySpendTask) bool { return row.ID == task.ID })
	require.NotEqual(t, -1, index)
	require.Equal(t, []FactoryMetricOwner{{ID: former.ID, Name: former.Name + " (former member)"}}, spend.Tasks[index].Owners)
	filters := FactoryHealthFailureFilter{Now: until, Limit: 10, OwnerIDs: []string{former.ID.String()}, Labels: []string{"Tests"}}
	page, err := f.ListHealthFailures(db, from, until, filters)
	require.NoError(t, err)
	require.Len(t, page, 2)
	for _, failure := range page {
		require.Equal(t, f.WorkOrderKey(task.Number), failure.TaskKey)
	}
	filters.OwnerIDs = []string{"unassigned"}
	filters.Labels = nil
	page, err = f.ListHealthFailures(db, from, until, filters)
	require.NoError(t, err)
	require.Empty(t, page)

	other, err := CreateFactory(db, org.ID, "Another workspace", "", "")
	require.NoError(t, err)
	foreignTask, err := other.CreateWorkOrder(db, "Unrelated task", "", &user, nil, nil)
	require.NoError(t, err)
	for _, taskID := range []string{"invalid", foreignTask.ID.String()} {
		runContext := factoryRunContext(FactoryRunContext{FactoryID: f.ID.String(), WorkOrderID: taskID})
		require.NoError(t, db.Model(&run).UpdateColumn("factory_context", runContext).Error)
		report, err := f.LoadHealth(db, from, until, false)
		require.NoError(t, err)
		require.Len(t, report.Runs, 2)
		for _, row := range report.Runs {
			require.Equal(t, &followUp.ID, row.TaskID)
		}
	}
}

func TestFactoryHealthAttributesOnTaskRootEvent(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "health-on-task")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	task, err := f.CreateWorkOrder(db, "Trigger a run", "", &user, []uuid.UUID{user}, nil)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Tests"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	other, err := CreateFactory(db, org.ID, "Another workspace", "", "")
	require.NoError(t, err)
	foreignTask, err := other.CreateWorkOrder(db, "Unrelated task", "", &user, nil, nil)
	require.NoError(t, err)
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	now := time.Now().UTC().Truncate(time.Microsecond)
	failed := func(taskID string, at time.Time) uuid.UUID {
		t.Helper()
		run := CanvasRun{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
			State: CanvasRunStateFinished, Result: CanvasRunResultFailed, FinishedAt: &at,
		}
		require.NoError(t, db.Create(&run).Error)
		require.NoError(t, db.Create(&CanvasEvent{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, RunID: run.ID, Channel: "default",
			State: CanvasEventStateRouted, CreatedAt: &at,
			Data: NewJSONValue(map[string]any{"type": "workOrder.created", "data": map[string]any{
				"workOrder": map[string]any{"id": taskID},
			}}),
		}).Error)
		return run.ID
	}
	matched := failed(task.ID.String(), now)
	foreign := failed(foreignTask.ID.String(), now.Add(time.Second))
	invalid := failed("invalid", now.Add(2*time.Second))
	explicit := failed(task.ID.String(), now.Add(3*time.Second))
	linked, err := f.CreateWorkOrder(db, "Explicit link", "", &user, nil, nil)
	require.NoError(t, err)
	require.NoError(t, linked.RecordRefinementRun(db, explicit))

	from, until := now.Add(-time.Minute), now.Add(time.Minute)
	report, err := f.LoadHealth(db, from, until, true)
	require.NoError(t, err)
	attributions := make(map[uuid.UUID]*uuid.UUID)
	for _, run := range report.Runs {
		attributions[run.ID] = run.TaskID
	}
	require.Equal(t, map[uuid.UUID]*uuid.UUID{
		matched: &task.ID, foreign: nil, invalid: nil, explicit: &linked.ID,
	}, attributions)
	page, err := f.ListHealthFailures(db, from, until, FactoryHealthFailureFilter{
		Now: until, Limit: 1, OwnerIDs: []string{user.String()}, Labels: []string{"Tests"},
	})
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, matched, page[0].ID)
	assert.Equal(t, f.WorkOrderKey(task.Number), page[0].TaskKey)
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
	nodeFailure := failedRun("default", "", nil)
	require.NoError(t, db.Model(&CanvasNodeExecution{}).Where("run_id = ?", nodeFailure).
		UpdateColumn("result", CanvasNodeExecutionResultFailed).Error)
	require.NoError(t, db.Model(&CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, node).
		UpdateColumn("name", "Renamed planning").Error)
	want[nodeFailure] = "Planning failed"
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

	t.Run("continue across identical finish times without gaps or duplicates", func(t *testing.T) {
		filters := FactoryHealthFailureFilter{Now: now.Add(time.Minute), Limit: 2}
		for offset := 0; offset < len(report.Runs); offset += filters.Limit {
			page, err := f.ListHealthFailures(db, now, now.Add(time.Minute), filters)
			require.NoError(t, err)
			require.Len(t, page, min(filters.Limit, len(report.Runs)-offset))
			for i, failure := range page {
				require.Equal(t, report.Runs[offset+i].ID, failure.ID)
				require.Equal(t, want[failure.ID], failure.Failure)
			}
			last := page[len(page)-1]
			filters.BeforeTime, filters.BeforeID = last.FinishedAt, last.ID
		}
	})
}
