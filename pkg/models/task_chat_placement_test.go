package models_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestPlaceAutomationStartsOnlyTheRequestedStep(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Place one automation", "", &r.User, nil, nil)
	require.NoError(t, err)
	lineStep, lineEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: lineStep.ID, Entrypoint: lineEntry,
	}})
	require.NoError(t, err)

	stageID := uuid.New()
	customStage := models.FactoryLineStage{
		ID: stageID, Key: "custom-" + stageID.String(), Name: "QA", Kind: models.FactoryLineStagePhase,
	}
	auto := true
	customStage.AutoAdvance = &auto
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], customStage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	first, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Lint", "lint")
	second, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Test", "test")
	require.NoError(t, first.SetColumnKey(db, customStage.Key))
	require.NoError(t, second.SetColumnKey(db, customStage.Key))

	var placement *models.TaskChatPlacement
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var placeErr error
		placement, placeErr = order.PlaceAutomation(tx, first.ID, &r.User)
		return placeErr
	}))

	require.NotNil(t, placement.Started)
	require.NotNil(t, placement.Started.Execution)
	assert.Equal(t, customStage.Key, placement.ToStage)
	assert.True(t, placement.Moved)
	assert.False(t, placement.StartCanvas)

	stored, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, stored.State)
	dispatch, err := stored.LatestLineDispatch(db)
	require.NoError(t, err)
	assert.Equal(t, customStage.Key, dispatch.CurrentStageKey)

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	require.Len(t, executions, 1)
	require.NotNil(t, executions[0].RunID)
	run, err := models.FindUnscopedCanvasRun(db, *executions[0].RunID)
	require.NoError(t, err)
	assert.Equal(t, first.ID, run.WorkflowID)

	var otherRuns int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", second.ID).Count(&otherRuns).Error)
	assert.Zero(t, otherRuns)
	var lineRuns int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", lineStep.ID).Count(&lineRuns).Error)
	assert.Zero(t, lineRuns)
}

func TestPlaceAutomationCancelsThePreviousStage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Move and cancel", "", &r.User, nil, nil)
	require.NoError(t, err)
	first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Verify step", "verify")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := line.Dispatch(tx, order)
		return err
	}))

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := order.PlaceAutomation(tx, second.ID, &r.User)
		return err
	}))

	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("line_dispatch_id = ?", dispatch.ID).Order("step_index ASC").Find(&executions).Error)
	require.Len(t, executions, 2)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusFinished, executions[0].Status)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, executions[1].Status)
	assert.Equal(t, 1, executions[1].StepIndex)
}

func TestPreviewTaskChatMoveOrdersOpenRuns(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Order the cancels", "", &r.User, nil, nil)
	require.NoError(t, err)
	first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Verify step", "verify")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := line.Dispatch(tx, order)
		return err
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := order.PlaceAutomation(tx, second.ID, &r.User)
		return err
	}))
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("line_dispatch_id = ?", dispatch.ID).Find(&executions).Error)
	require.Len(t, executions, 2)
	high, err := models.CreateCanvasRunInTransaction(db, first.ID, firstEntry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	low, err := models.CreateCanvasRunInTransaction(db, second.ID, secondEntry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(&executions[0]).Updates(map[string]any{
		"status": models.FactoryWorkOrderExecutionStatusRunning, "run_id": high.ID,
	}).Error)
	require.NoError(t, db.Model(&executions[1]).Updates(map[string]any{
		"status": models.FactoryWorkOrderExecutionStatusRunning, "run_id": low.ID,
	}).Error)

	preview, err := order.PreviewTaskChatMove(db, models.FactoryLineStageBacklog)
	require.NoError(t, err)
	want := []string{high.ID.String(), low.ID.String()}
	slices.Sort(want)
	assert.Equal(t, want, preview.SideEffects.CancelsRunIDs)
}

func TestTaskChatRunRequestIsIdempotent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Retry", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)

	hash := models.TaskChatRunRequestHash("implement", "keep the helper", "", "explicit")
	first, created, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-1", PayloadHash: hash, AutomationID: "implement", Instructions: "keep the helper", Status: "accepted",
	})
	require.NoError(t, err)
	assert.True(t, created)
	second, created, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-1", PayloadHash: hash, AutomationID: "implement", Instructions: "keep the helper", Status: "accepted",
	})
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first.ID, second.ID)

	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-1", PayloadHash: models.TaskChatRunRequestHash("implement", "other", "", "explicit"), Status: "accepted",
	})
	assert.ErrorIs(t, err, models.ErrTaskChatRequestConflict)
}

func TestPlanningMessageCopyIsIdempotent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Copied plan", "", &r.User, nil, nil)
	require.NoError(t, err)
	session := &models.FactoryPlanningSession{
		OrganizationID:   factory.OrganizationID,
		FactoryID:        factory.ID,
		Repository:       "acme/app",
		Kind:             models.PlanningSessionKindWorkOrderAnalysis,
		State:            models.PlanningSessionStateRunning,
		DraftWorkOrderID: &order.ID,
		HeartbeatAt:      time.Now(),
	}
	require.NoError(t, db.Create(session).Error)
	require.NoError(t, db.Create(&models.PlanningSessionMessage{
		SessionID: session.ID,
		Role:      models.PlanningSessionMessageRoleUser,
		Text:      "Narrow the refund helper.",
		UserID:    &r.User,
	}).Error)

	sqlBytes, err := os.ReadFile("../../db/migrations/20261207000151_copy-planning-messages-to-task-chat.up.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(sqlBytes)).Error)
	require.NoError(t, db.Exec(string(sqlBytes)).Error)

	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	messages, err := chat.ListMessages(db, 20)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, models.TaskChatMessageUser, messages[0].Kind)
	assert.Equal(t, "Narrow the refund helper.", messages[0].Text)
}
