package models

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
)

func TestFactoryColumnEntries(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, user, workspace := setupFactoryWithUser(t, "column-entries")
	canvas, start := createPlanningCanvas(t, org.ID, workspace.ID, user)
	line, err := workspace.CreateLine(db, "Ship", []FactoryLineStep{{
		Type: FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: start,
	}})
	require.NoError(t, err)
	open := func(title string) *FactoryWorkOrder {
		t.Helper()
		task, err := workspace.CreateWorkOrder(db, title, "", &user, nil, nil)
		require.NoError(t, err)
		require.NoError(t, task.TransitionOnDispatch(db, &user))
		return task
	}
	entries := func(task *FactoryWorkOrder) []FactoryWorkOrderEvent {
		t.Helper()
		var events []FactoryWorkOrderEvent
		require.NoError(t, db.Where("work_order_id = ? AND type = ?", task.ID, "order.column.entered").
			Order("created_at").Find(&events).Error)
		return events
	}

	disabled := open("Metrics disabled")
	_, _, err = line.Dispatch(db, disabled)
	require.NoError(t, err)
	require.Empty(t, entries(disabled))

	require.NoError(t, EnableExperimentalFeature(org.ID, features.FeatureFactoryMetrics))
	imported := open("Direct to Verify")
	before, err := imported.ListEvents(db, 0, nil)
	require.NoError(t, err)
	_, _, err = line.RecordPassedStageWithoutRun(db, imported, 0)
	require.NoError(t, err)
	events := entries(imported)
	require.Len(t, events, 1)
	visible, err := imported.ListEvents(db, 1, nil)
	require.NoError(t, err)
	require.Equal(t, before[:1], visible)
	count, err := imported.CountEvents(db)
	require.NoError(t, err)
	require.EqualValues(t, len(before), count)

	task := open("Move to Verify")
	dispatch, result, err := line.Dispatch(db, task)
	require.NoError(t, err)
	move := func(tx *gorm.DB) error {
		_, err := task.MoveFromRun(tx, result.Run.ID, FactoryTaskMoveTo{Stage: CanvasColumnKeyVerify})
		return err
	}
	rollback := errors.New("cancel move")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		if err := move(tx); err != nil {
			return err
		}
		return rollback
	}), rollback)
	require.NoError(t, db.Transaction(move))
	waiting, err := task.LatestLineDispatch(db)
	require.NoError(t, err)
	require.NoError(t, waiting.EnterStage(db, CanvasColumnKeyVerify))
	events = entries(task)
	require.Len(t, events, 2)
	require.Equal(t, dispatch.CreatedAt, events[0].CreatedAt)

	// Moving on to Done replaces the dispatch's current column. Only the
	// recorded entry can identify when the manual wait in Verify began.
	caller, err := CreateCanvasRunInTransaction(db, canvas.ID, start, CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := task.MoveWaitingFromRun(tx, caller.ID, CanvasColumnKeyVerify, FactoryTaskMoveTo{Stage: CanvasColumnKeyDone})
		return err
	}))
	selected := map[uuid.UUID]*FactoryMetricVelocityTask{
		task.ID:     {ID: task.ID, State: task.State, CreatedAt: task.CreatedAt},
		imported.ID: {ID: imported.ID, State: imported.State, CreatedAt: imported.CreatedAt},
	}
	_, err = workspace.LoadMetricTaskFlow(db, selected)
	require.NoError(t, err)
	require.Len(t, selected[imported.ID].Visits, 1)
	require.Equal(t, CanvasColumnKeyVerify, selected[imported.ID].Visits[0].Key)
	visits := selected[task.ID].Visits
	require.Len(t, visits, 3)
	require.Equal(t, "phase-0", visits[1].Key)
	require.Equal(t, new(events[1].CreatedAt.Sub(events[0].CreatedAt)), visits[1].Duration)
	require.Equal(t, CanvasColumnKeyVerify, visits[2].Key)
	require.NotNil(t, visits[2].Duration)
}
