package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/datatypes"
)

func TestFactoryLoadSpend(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "spend")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	other, err := CreateFactory(db, org.ID, "Another workspace", "", "")
	require.NoError(t, err)
	from := time.Now().UTC().Truncate(24 * time.Hour)
	until := from.AddDate(0, 0, 1)
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	_, err = f.CreateIntake(db, canvas.ID, FactoryIntakeSourceGitHubIssues)
	require.NoError(t, err)
	finishRun := func(at time.Time, result string) uuid.UUID {
		t.Helper()
		run := CanvasRun{
			ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
			State: CanvasRunStateFinished, Result: result, FinishedAt: &at,
		}
		require.NoError(t, db.Create(&run).Error)
		return run.ID
	}
	paid := finishRun(from, CanvasRunResultPassed)
	ledgerOnly := finishRun(from.Add(time.Hour), CanvasRunResultPassed)
	cancelled := finishRun(from.Add(2*time.Hour), CanvasRunResultCancelled)
	free := finishRun(until.Add(-time.Second), CanvasRunResultFailed)
	finishRun(until, CanvasRunResultFailed)
	// The child runs on a shared canvas. Its charge belongs to the parent.
	shared, sharedNode := createPlanningCanvas(t, org.ID, f.ID, user)
	require.NoError(t, db.Model(shared).UpdateColumn("factory_id", nil).Error)
	child := CanvasRun{
		ID: uuid.New(), WorkflowID: shared.ID, NodeID: sharedNode, VersionID: *shared.LiveVersionID,
		State: CanvasRunStateStarted, ParentRunID: &paid, ParentWorkflowID: &canvas.ID,
	}
	require.NoError(t, db.Create(&child).Error)

	owner := createOrgUser(t, org.ID, "owner")
	task, err := f.CreateWorkOrderWithOrigin(db, "Patch dependency", "", nil, []uuid.UUID{owner.ID, user}, &paid,
		WorkOrderOrigin{URL: "https://github.com/example/repo/security/dependabot/42"})
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Tests", "Security"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	withoutSpend, err := f.CreateWorkOrder(db, "No charges", "", &user, nil, nil)
	require.NoError(t, err)
	require.NoError(t, withoutSpend.RecordRefinementRun(db, free))
	attached := finishRun(from.Add(2*time.Hour), CanvasRunResultPassed)
	require.NoError(t, db.Create(&FactoryWorkOrderAttachedRun{RunID: attached, WorkOrderID: task.ID, StageKey: "test", CreatedAt: from}).Error)
	// A second attachment must not duplicate charges or take precedence over the first.
	require.NoError(t, db.Create(&FactoryWorkOrderAttachedRun{RunID: attached, WorkOrderID: withoutSpend.ID, StageKey: "test", CreatedAt: from.Add(time.Minute)}).Error)
	attachedChild := child
	attachedChild.ID, attachedChild.ParentRunID = uuid.New(), &attached
	require.NoError(t, db.Create(&attachedChild).Error)
	_, err = other.CreateWorkOrder(db, "Unrelated", "", &user, nil, nil)
	require.NoError(t, err)
	originalName := canvas.Name
	require.NoError(t, db.Model(canvas).UpdateColumns(map[string]any{
		"deleted_at": time.Now(), "name": originalName + " (deleted-1234567890)",
	}).Error)

	charge := func(workspace, run uuid.UUID, order *uuid.UUID, at time.Time, kind string, cost int64) {
		t.Helper()
		event := WorkspaceUsageEvent{
			ID: uuid.New(), OrganizationID: org.ID, FactoryID: &workspace, WorkOrderID: order,
			CanvasRunID: run, NodeExecutionID: uuid.New(), IdempotencyKey: uuid.NewString(),
			UsageKind: kind, CostMicros: cost, OccurredAt: at, Model: "gpt-5",
		}
		if kind == UsageKindCompute {
			event.MachineType = "e1-large-amd64"
			event.Model = ""
		}
		require.NoError(t, db.Create(&event).Error)
	}
	charge(f.ID, paid, &task.ID, from.Add(-time.Second), UsageKindModel, 345)
	charge(f.ID, paid, &task.ID, from, UsageKindModel, 120)
	charge(f.ID, ledgerOnly, &task.ID, from.Add(time.Hour), UsageKindModel, 1)
	charge(f.ID, paid, &task.ID, from, UsageKindCompute, 13)
	charge(f.ID, child.ID, &task.ID, from, UsageKindCompute, 4)
	charge(f.ID, attached, nil, from.Add(-time.Minute), UsageKindModel, 10)
	charge(f.ID, attached, nil, from.Add(time.Hour), UsageKindModel, 20)
	charge(f.ID, attachedChild.ID, nil, from.Add(-time.Minute), UsageKindModel, 40)
	charge(f.ID, attachedChild.ID, nil, from.Add(time.Hour), UsageKindModel, 50)
	charge(f.ID, attached, &withoutSpend.ID, from.Add(-time.Minute), UsageKindModel, 30)
	// A cancelled run can incur charges without a pass or fail result.
	charge(f.ID, cancelled, &task.ID, from.Add(time.Hour), UsageKindCompute, 8)
	charge(f.ID, uuid.New(), nil, until.Add(-time.Second), UsageKindCompute, 5)
	charge(f.ID, paid, &task.ID, until, UsageKindModel, 99)
	charge(other.ID, uuid.New(), nil, from, UsageKindModel, 100)

	// The line snapshot can identify the automation after run retention.
	line, err := f.CreateLine(db, "Check", nil)
	require.NoError(t, err)
	dispatch := FactoryWorkOrderLineDispatch{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: task.ID,
		LineID: line.ID, LineName: line.Name, State: FactoryWorkOrderLineDispatchStateFinished,
		Steps: datatypes.JSONSlice[FactoryLineStep]{{AppID: uuid.New()}, {AppID: canvas.ID}},
	}
	require.NoError(t, db.Create(&dispatch).Error)
	execution := FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: f.ID, WorkOrderID: task.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, StepIndex: 1, StepName: "Check",
		Status: FactoryWorkOrderExecutionStatusFinished, Result: CanvasRunResultPassed,
	}
	require.NoError(t, db.Create(&execution).Error)
	require.NoError(t, db.Create(&WorkspaceUsageEvent{
		ID: uuid.New(), OrganizationID: org.ID, FactoryID: &f.ID, WorkOrderID: &task.ID,
		WorkOrderExecutionID: &execution.ID, CanvasRunID: uuid.New(), NodeExecutionID: uuid.New(),
		IdempotencyKey: uuid.NewString(), UsageKind: UsageKindModel, CostMicros: 45, OccurredAt: from, Model: "gpt-5",
	}).Error)

	report, err := f.LoadSpend(db, from, until, true)
	require.NoError(t, err)
	require.Equal(t, originalName+" (deleted)", report.Automations[canvas.ID])
	require.Len(t, report.Runs, 4)
	require.Equal(t, free, report.Runs[0].ID)
	require.True(t, report.Runs[0].Failed)
	require.Equal(t, &withoutSpend.ID, report.Runs[0].TaskID)
	require.Equal(t, attached, report.Runs[1].ID)
	require.Equal(t, &task.ID, report.Runs[1].TaskID)
	require.Equal(t, ledgerOnly, report.Runs[2].ID)
	require.Equal(t, &task.ID, report.Runs[2].TaskID)
	require.Equal(t, paid, report.Runs[3].ID)
	require.Equal(t, &task.ID, report.Runs[3].TaskID)
	day := from.Format(time.DateOnly)
	require.ElementsMatch(t, []FactorySpendUsage{
		{Date: day, AutomationID: canvas.ID, TaskID: &task.ID, Model: "gpt-5", ModelMicros: 236},
		{Date: day, AutomationID: canvas.ID, TaskID: &task.ID, ComputeMicros: 25},
		{Date: day, ComputeMicros: 5},
	}, report.Usage)
	require.Len(t, report.Tasks, 2)
	for _, row := range report.Tasks {
		if row.ID == withoutSpend.ID {
			require.Equal(t, "Created manually", row.Source)
			require.Empty(t, row.Owners)
			require.EqualValues(t, 30, row.OpeningMicros)
			continue
		}
		require.Equal(t, task.ID, row.ID)
		require.Len(t, row.Owners, 2)
		require.Equal(t, FactoryMetricOwner{ID: owner.ID, Name: owner.Name}, row.Owners[0])
		require.Equal(t, user, row.Owners[1].ID)
		require.Equal(t, "Dependabot alerts", row.Source)
		require.Equal(t, []string{"Security", "Tests"}, row.Labels)
		require.EqualValues(t, 395, row.OpeningMicros)
	}

	hidden, err := f.LoadSpend(db, from, until, false)
	require.NoError(t, err)
	for _, row := range hidden.Tasks {
		require.Empty(t, row.Labels)
	}

	// Retention removes the run and its attachments, but keeps the ledger.
	_, err = attachedChild.DeleteChain(db)
	require.NoError(t, err)
	retired := CanvasRun{ID: attached}
	_, err = retired.DeleteChain(db)
	require.NoError(t, err)
	require.NoError(t, db.Unscoped().Model(canvas).UpdateColumn("deleted_at", from.Add(-time.Minute)).Error)
	retained, err := f.LoadSpend(db, from, until, false)
	require.NoError(t, err)
	require.Equal(t, originalName+" (deleted)", retained.Automations[canvas.ID])
	for _, row := range retained.Tasks {
		if row.ID == task.ID {
			require.EqualValues(t, 345, row.OpeningMicros)
		} else {
			require.EqualValues(t, 30, row.OpeningMicros)
		}
	}
	require.Len(t, retained.Tasks, 2)
	// The two attachment-only charges remain in total spend without a task.
	require.ElementsMatch(t, []FactorySpendUsage{
		{Date: day, AutomationID: canvas.ID, TaskID: &task.ID, Model: "gpt-5", ModelMicros: 166},
		{Date: day, AutomationID: canvas.ID, TaskID: &task.ID, ComputeMicros: 25},
		{Date: day, Model: "gpt-5", ModelMicros: 70},
		{Date: day, ComputeMicros: 5},
	}, retained.Usage)
}

func TestFactoryMetricsKeepNewChargesAfterRetention(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "charge-retention")
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	run := CanvasRun{WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID, State: CanvasRunStateStarted}
	require.NoError(t, db.Create(&run).Error)
	task, err := f.CreateWorkOrder(db, "Check deployment", "", &user, nil, nil)
	require.NoError(t, err)
	require.NoError(t, db.Create(&FactoryWorkOrderAttachedRun{RunID: run.ID, WorkOrderID: task.ID, StageKey: "check"}).Error)
	charge := func(cost int64) {
		t.Helper()
		require.NoError(t, RecordUsage(db, WorkspaceUsageEventInput{
			OrganizationID: org.ID, CanvasRunID: run.ID, NodeExecutionID: uuid.New(),
			NodeID: node, Provider: UsageProviderCustom, Model: "test-model", CostMicros: &cost,
		}))
	}
	charge(100)
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryMetrics))
	charge(200)
	require.NoError(t, RecordComputeUsage(db, ComputeUsageEventInput{
		OrganizationID: org.ID, CanvasRunID: run.ID, NodeExecutionID: uuid.New(), NodeID: node,
		MachineType: "e1-large-amd64", FleetID: "e1-large-amd64", DurationSeconds: 300,
	}))
	_, err = run.DeleteChain(db)
	require.NoError(t, err)
	now := time.Now().UTC()
	report, err := f.LoadSpend(db, now.Add(-time.Hour), now.Add(time.Hour), false)
	require.NoError(t, err)
	require.Len(t, report.Usage, 3)
	var attached int64
	for _, row := range report.Usage {
		if row.ModelMicros == 100 {
			require.Nil(t, row.TaskID)
			require.Equal(t, uuid.Nil, row.AutomationID)
			continue
		}
		require.Equal(t, &task.ID, row.TaskID)
		require.Equal(t, canvas.ID, row.AutomationID)
		attached += row.ComputeMicros + row.ModelMicros
	}
	require.Greater(t, attached, int64(200))
	later, err := f.LoadSpend(db, now.Add(time.Hour), now.Add(2*time.Hour), false)
	require.NoError(t, err)
	require.Len(t, later.Tasks, 1)
	require.Equal(t, attached, later.Tasks[0].OpeningMicros)
	var billed int64
	require.NoError(t, db.Model(&WorkspaceUsageEvent{}).Where("work_order_id = ?", task.ID).Count(&billed).Error)
	require.Zero(t, billed)
}

func TestFactoryMetricsKeepTaskSourceAfterRetention(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "source-retention")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryMetrics))
	from := time.Now().UTC().Add(-time.Hour)
	until := from.Add(2 * time.Hour)
	want := make(map[uuid.UUID]string)
	for _, source := range []string{"", FactoryIntakeSourceWebhook} {
		canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
		name := canvas.Name
		if source != "" {
			_, err := f.CreateIntake(db, canvas.ID, source)
			require.NoError(t, err)
			name = "Webhook"
		}
		run := CanvasRun{WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID, State: CanvasRunStateStarted}
		require.NoError(t, db.Create(&run).Error)
		task, err := f.CreateWorkOrder(db, "Automation task", "", nil, nil, &run.ID)
		require.NoError(t, err)
		want[task.ID] = name
		_, err = run.DeleteChain(db)
		require.NoError(t, err)
		require.NoError(t, DeleteFactoryIntakesByCanvas(db, canvas.ID))
		require.NoError(t, canvas.SoftDeleteInTransaction(db))
	}
	spend, err := f.LoadSpend(db, from, until, false)
	require.NoError(t, err)
	velocity, err := f.LoadMetricVelocity(db, from, until, false)
	require.NoError(t, err)
	spendSources, velocitySources := make(map[uuid.UUID]string), make(map[uuid.UUID]string)
	for _, task := range spend.Tasks {
		spendSources[task.ID] = task.Source
	}
	for _, task := range velocity.Tasks {
		velocitySources[task.ID] = task.Source
	}
	require.Equal(t, want, spendSources)
	require.Equal(t, want, velocitySources)
}

func TestFactoryMetricsLegacyAndImportedTaskSources(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "legacy-source")
	want := make(map[uuid.UUID]string)
	// The creation event still identifies the source after a hard delete.
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	intake, err := f.CreateIntake(db, canvas.ID, FactoryIntakeSourceWebhook)
	require.NoError(t, err)
	run := CanvasRun{WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID, State: CanvasRunStateStarted}
	require.NoError(t, db.Create(&run).Error)
	task, err := f.CreateWorkOrder(db, "Automation task", "", nil, nil, &run.ID)
	require.NoError(t, err)
	_, err = run.DeleteChain(db)
	require.NoError(t, err)
	require.NoError(t, intake.Delete(db))
	require.NoError(t, db.Unscoped().Where("workflow_id = ?", canvas.ID).Delete(&CanvasNode{}).Error)
	require.NoError(t, db.Unscoped().Delete(canvas).Error)
	want[task.ID] = "Automation " + canvas.ID.String()
	for origin, source := range map[string]string{
		"https://acme.ghe.com/acme/api/pull/34/files?diff=split": "GitHub pull requests",
		"https://acme.ghe.com/acme/api/issues/34":                "GitHub issues",
		"https://acme.ghe.com/acme/api/security/dependabot/42":   "Dependabot alerts",
		"https://acme.ghe.com.example.org/acme/api/pull/34":      "Imported",
	} {
		task, err := f.CreateWorkOrderWithOrigin(db, "Imported task", "", &user, nil, nil, WorkOrderOrigin{URL: origin})
		require.NoError(t, err)
		want[task.ID] = source
	}

	now := time.Now().UTC()
	spend, err := f.LoadSpend(db, now.Add(-time.Hour), now.Add(time.Hour), false)
	require.NoError(t, err)
	got := make(map[uuid.UUID]string)
	for _, task := range spend.Tasks {
		got[task.ID] = task.Source
	}
	require.Equal(t, want, got)
}

func TestFactoryLoadSpendUsesActualClosureTime(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, f := setupFactoryWithUser(t, "spend-window")
	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryTaskLabels))
	task, err := f.CreateWorkOrder(db, "Archived", "", &user, []uuid.UUID{user}, nil)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Security"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	_, err = task.Close(db, FactoryWorkOrderResultArchived, &user)
	require.NoError(t, err)
	var closed FactoryWorkOrderEvent
	require.NoError(t, db.Where("work_order_id = ? AND type = ? AND data->>'toState' = ?",
		task.ID, factory.EventTypeOrderStatusUpdated, FactoryWorkOrderStateClosed).First(&closed).Error)
	from := closed.CreatedAt.Add(time.Hour)
	until := from.Add(time.Hour)
	require.NoError(t, db.Model(task).UpdateColumn("updated_at", from).Error)

	after, err := f.LoadSpend(db, from, until, false)
	require.NoError(t, err)
	require.Empty(t, after.Tasks)
	during, err := f.LoadSpend(db, closed.CreatedAt, until, false)
	require.NoError(t, err)
	require.Len(t, during.Tasks, 1)
	require.Equal(t, &closed.CreatedAt, during.Tasks[0].ClosedAt)

	// A free run can finish after closure. Filters still need its owner and labels.
	canvas, node := createPlanningCanvas(t, org.ID, f.ID, user)
	run := CanvasRun{
		ID: uuid.New(), WorkflowID: canvas.ID, NodeID: node, VersionID: *canvas.LiveVersionID,
		State: CanvasRunStateFinished, Result: CanvasRunResultPassed, FinishedAt: &from,
	}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, task.RecordRefinementRun(db, run.ID))
	late, err := f.LoadSpend(db, from, until, true)
	require.NoError(t, err)
	require.Len(t, late.Runs, 1)
	require.Equal(t, &task.ID, late.Runs[0].TaskID)
	require.Len(t, late.Tasks, 1)
	require.Len(t, late.Tasks[0].Owners, 1)
	require.Equal(t, user, late.Tasks[0].Owners[0].ID)
	require.Equal(t, []string{"Security"}, late.Tasks[0].Labels)
	require.Equal(t, &closed.CreatedAt, late.Tasks[0].ClosedAt)

	_, err = task.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
	require.NoError(t, err)
	require.NoError(t, db.Model(&FactoryWorkOrderEvent{}).
		Where("work_order_id = ? AND type = ? AND data->>'fromState' = ?", task.ID, factory.EventTypeOrderStatusUpdated, FactoryWorkOrderStateClosed).
		UpdateColumn("created_at", from).Error)
	reopened, err := f.LoadSpend(db, from, until, false)
	require.NoError(t, err)
	require.Len(t, reopened.Tasks, 1)
	require.Nil(t, reopened.Tasks[0].ClosedAt)
	require.Len(t, reopened.Tasks[0].ClosedGaps, 1)
	gap := reopened.Tasks[0].ClosedGaps[0]
	require.True(t, gap.ClosedAt.Equal(closed.CreatedAt))
	require.True(t, gap.ReopenedAt.Equal(from))
}
