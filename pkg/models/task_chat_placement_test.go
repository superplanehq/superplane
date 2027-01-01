package models_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/test/support"
)

func TestPlaceAutomationStartsOnlyTheRequestedStep(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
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
	support.EnableTaskChat(t, r)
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
	support.EnableTaskChat(t, r)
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

func TestPreviewTaskChatStartRequiresConfirmationToDropQueuedWork(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Verify", "verify")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry, MaxParallelism: new(1)},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)
	for _, title := range []string{"Running", "Waiting"} {
		order, err := factory.CreateWorkOrder(db, title, "", &r.User, nil, nil)
		require.NoError(t, err)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, _, err := line.Dispatch(tx, order)
			return err
		}))
		if title != "Waiting" {
			continue
		}
		preview, err := order.PreviewTaskChatStart(db, second.ID)
		require.NoError(t, err)
		require.Empty(t, preview.SideEffects.CancelsRunIDs)
		assert.False(t, models.TaskChatActionRunsImmediately(models.ClassifyTaskChatAction(models.TaskChatActionProposal{
			Type: models.TaskChatActionStartAutomation, Intent: models.TaskChatActionIntentExplicit, SideEffects: preview.SideEffects,
		})))
	}
}

func TestEnsureTaskChatReturnsTheSameChat(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "One chat", "", &r.User, nil, nil)
	require.NoError(t, err)

	err = db.Transaction(func(tx *gorm.DB) error {
		first, err := models.EnsureTaskChat(tx, order)
		if err != nil {
			return err
		}
		second, err := models.EnsureTaskChat(tx, order)
		if err != nil {
			return err
		}
		if first.ID != second.ID || first.ID == uuid.Nil {
			t.Errorf("expected one chat, got %s and %s", first.ID, second.ID)
		}
		return nil
	})
	require.NoError(t, err)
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

	sqlBytes, err := os.ReadFile("../../db/migrations/20261231220003_copy-planning-messages-to-task-chat.up.sql")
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

func TestPlanningSurveyCopyKeepsTheQuestionAnswerable(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Draft with a survey", "", &r.User, nil, nil)
	require.NoError(t, err)
	session := &models.FactoryPlanningSession{
		ID: uuid.New(), OrganizationID: factory.OrganizationID, FactoryID: factory.ID, DraftWorkOrderID: &order.ID,
		Kind: models.PlanningSessionKindWorkOrderAnalysis, State: models.PlanningSessionStateRunning, HeartbeatAt: time.Now(),
	}
	require.NoError(t, db.Create(session).Error)
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{Questions: []models.PlanningSessionSurveyQuestion{
		{Prompt: "Which scope?", Options: []string{"Narrow", "Broad"}, RecommendedOption: "Narrow"},
		{Prompt: "Include tests?", Options: []string{"Yes", "No"}},
	}}))
	// A session ends when its run finishes. Its survey stays open.
	require.NoError(t, db.Model(session).Update("state", models.PlanningSessionStateEnded).Error)
	migration, err := os.ReadFile("../../db/migrations/20261231220018_copy-open-planning-surveys-to-task-chat.up.sql")
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return tx.Exec(string(migration)).Error }))
	}
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	messages, err := chat.ListMessages(db, 10)
	require.NoError(t, err)
	require.Len(t, messages, 1)
	card := &messages[0]
	assert.Equal(t, models.TaskChatMessageQuestion, card.Kind)
	assert.Equal(t, session.SurveyID, card.SourceMessageID)
	assert.Contains(t, string(card.Data), `"recommended_option": "Narrow"`)
	assert.Equal(t, "Include tests?", models.QuestionPrompt(card, 1))
	closed, err := models.AnswerTaskChatQuestion(db, card, 0, "Narrow", r.User)
	require.NoError(t, err)
	assert.False(t, closed)
	closed, err = models.AnswerTaskChatQuestion(db, card, 1, "Yes", r.User)
	require.NoError(t, err)
	assert.True(t, closed)
}

func TestPlaceAutomationRefusesAnUnknownStage(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Unknown stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	step, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: step.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	other, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Extra", "extra")
	require.NoError(t, other.SetColumnKey(db, "custom-"+uuid.NewString()))

	err = db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := order.PlaceAutomation(tx, other.ID, &r.User)
		return placeErr
	})
	require.ErrorIs(t, err, models.ErrFactoryTaskMoveInvalid)

	var dispatches int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderLineDispatch{}).Where("work_order_id = ?", order.ID).Count(&dispatches).Error)
	assert.Zero(t, dispatches)
}

func TestPlacementCountsTheStageCompleteWhenTheStartedAutomationPasses(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "One of two", "", &r.User, nil, nil)
	require.NoError(t, err)
	lineStep, lineEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: lineStep.ID, Entrypoint: lineEntry,
	}})
	require.NoError(t, err)
	stageID := uuid.New()
	stage := models.FactoryLineStage{ID: stageID, Key: "custom-" + stageID.String(), Name: "QA", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	first, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Lint", "lint")
	second, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Test", "test")
	require.NoError(t, first.SetColumnKey(db, stage.Key))
	require.NoError(t, second.SetColumnKey(db, stage.Key))

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := order.PlaceAutomation(tx, first.ID, &r.User)
		return placeErr
	}))
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	var started models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("line_dispatch_id = ? AND status = ?", dispatch.ID, models.FactoryWorkOrderExecutionStatusPending).First(&started).Error)
	require.NoError(t, started.MarkFinished(db, models.CanvasRunResultPassed))

	dispatch, err = order.LatestLineDispatch(db)
	require.NoError(t, err)
	require.NotNil(t, dispatch.PlacementStepIndex)
	assert.Equal(t, started.StepIndex, *dispatch.PlacementStepIndex)

	result, err := dispatch.StageResult(db, started.StepIndex)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunResultPassed, result)

	var executions int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("line_dispatch_id = ?", dispatch.ID).Count(&executions).Error)
	assert.Equal(t, int64(1), executions)
}

func TestPlaceAutomationRefusesAQueuedStep(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Queued step", "", &r.User, nil, nil)
	require.NoError(t, err)
	step, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: step.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := order.PlaceAutomation(tx, step.ID, &r.User)
		return placeErr
	}))
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("line_dispatch_id = ?", dispatch.ID).Update("status", models.FactoryWorkOrderExecutionStatusFinished).Error)
	require.NoError(t, db.Create(&models.FactoryWorkOrderQueueItem{
		ID: uuid.New(), OrganizationID: factory.OrganizationID, FactoryID: factory.ID, WorkOrderID: order.ID,
		LineID: dispatch.LineID, LineDispatchID: dispatch.ID, AppID: step.ID, StageKey: dispatch.CurrentStageKey,
		StepIndex: 0, StepName: "Implement", CreatedAt: time.Now(),
	}).Error)

	err = db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := order.PlaceAutomation(tx, step.ID, &r.User)
		return placeErr
	})
	require.ErrorIs(t, err, models.ErrTaskChatAutomationActive)
}

func TestSettleTaskChatAutomationRecordsTheActor(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Restart", "", &r.User, nil, nil)
	require.NoError(t, err)
	step, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: step.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	var firstRun uuid.UUID
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		placement, placeErr := order.PlaceAutomation(tx, step.ID, &r.User)
		if placeErr != nil {
			return placeErr
		}
		firstRun = placement.Started.Run.ID
		return nil
	}))

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, settleErr := order.SettleTaskChatAutomation(tx, step.ID, &r.User)
		return settleErr
	}))
	cancelled, err := models.FindUnscopedCanvasRun(db, firstRun)
	require.NoError(t, err)
	require.NotNil(t, cancelled.CancelledBy)
	assert.Equal(t, r.User, *cancelled.CancelledBy)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		placement, placeErr := order.PlaceAutomation(tx, step.ID, &r.User)
		if placeErr != nil {
			return placeErr
		}
		require.NotNil(t, placement.Started.Run)
		assert.NotEqual(t, firstRun, placement.Started.Run.ID)
		return nil
	}))
}

func TestFinishedTaskChatRunRecordsTheStage(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Finish the run", "", &r.User, nil, nil)
	require.NoError(t, err)
	step, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: step.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	var runID uuid.UUID
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		placement, placeErr := order.PlaceAutomation(tx, step.ID, &r.User)
		if placeErr != nil {
			return placeErr
		}
		runID = placement.Started.Run.ID
		return nil
	}))
	finished := time.Now()
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", runID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed, "finished_at": finished,
	}).Error)

	factoryID, orderID, err := models.RecordFinishedTaskChatRun(db, runID)
	require.NoError(t, err)
	assert.Equal(t, factory.ID, factoryID)
	assert.Equal(t, order.ID, orderID)

	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var events []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageRunEvent).Order("sequence ASC").Find(&events).Error)
	require.NotEmpty(t, events)
	assert.Contains(t, events[len(events)-1].Text, "finished")
}

func TestBindAdmittedTaskChatRequestLeavesAWriterWait(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Writer wait", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvasID := uuid.New()
	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-writer", PayloadHash: "hash", AutomationID: "implement", CanvasID: &canvasID,
		Instructions: "Wait for the writer.", Status: "queued",
	})
	require.NoError(t, err)

	require.NoError(t, models.BindAdmittedTaskChatRequest(db, order.ID, canvasID, uuid.New(), uuid.New()))
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("chat_id = ?", chat.ID).First(&request).Error)
	assert.Nil(t, request.RunID)
}

func TestBindAdmittedTaskChatRequestShowsTheNewRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Admitted", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvasID := uuid.New()
	itemID := uuid.New()
	card, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "queued",
		Data: []byte(`{"state":"queued","canvas_id":"` + canvasID.String() + `"}`),
	})
	require.NoError(t, err)
	encoded, err := json.Marshal(map[string]string{"queue_item_id": itemID.String()})
	require.NoError(t, err)
	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-item", PayloadHash: "hash", CanvasID: &canvasID, Status: "queued",
		Result: encoded,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("chat_id = ?", chat.ID).Update("action_message_id", card.ID).Error)

	runID := uuid.New()
	require.NoError(t, models.BindAdmittedTaskChatRequest(db, order.ID, canvasID, runID, itemID))

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("chat_id = ?", chat.ID).First(&request).Error)
	require.NotNil(t, request.RunID)
	assert.Equal(t, runID, *request.RunID)
	reloaded, err := chat.FindMessage(db, card.ID)
	require.NoError(t, err)
	assert.Contains(t, string(reloaded.Data), runID.String())
	assert.Contains(t, string(reloaded.Data), "running")
}

func TestBindQueuedTaskChatRequestKeepsTheInstructions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Queued instructions", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvasID := uuid.New()
	itemID := uuid.New()
	encoded, err := json.Marshal(map[string]string{"queue_item_id": itemID.String()})
	require.NoError(t, err)
	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-queue", PayloadHash: "hash", AutomationID: "implement", CanvasID: &canvasID,
		Instructions: "Use the refund copy.", Status: "queued", Result: encoded,
	})
	require.NoError(t, err)
	runID := uuid.New()
	require.NoError(t, models.BindAdmittedTaskChatRequest(db, order.ID, canvasID, runID, itemID))

	text, err := models.TaskChatDispatchInstructions(db, runID)
	require.NoError(t, err)
	assert.Contains(t, text, "Use the refund copy.")
}

func TestReportAgentChecksSavesPlanningScoresOnlyForPlanning(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Scored", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: models.FactoryAppBacklogTriggerID, Name: "Backlog", Type: models.NodeTypeTrigger,
		Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 1)),
	}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	require.NoError(t, order.RecordRefinementRun(db, run.ID))
	other, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "build", Name: "Build", Type: models.NodeTypeComponent,
		Configuration: datatypes.NewJSONType(map[string]any{"steps": []any{map[string]any{"name": "Refine Task"}}}),
	}}, nil)
	otherRun, err := models.CreateCanvasRunInTransaction(db, other.ID, "build", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)

	score := func(key string, runID uuid.UUID) models.FactoryWorkOrderCheckParams {
		return models.FactoryWorkOrderCheckParams{Key: key, Name: key, Score: 2, MaxScore: 3, Run: &factoryevents.RunRef{ID: runID}}
	}
	_, err = order.ReportAgentChecks(db, []models.FactoryWorkOrderCheckParams{
		score(models.PlanningClarityCheckKey, otherRun.ID),
		score(models.PlanningComplexityCheckKey, otherRun.ID),
		score(models.PlanningVerifiabilityCheckKey, otherRun.ID),
	})
	require.ErrorIs(t, err, models.ErrFactoryWorkOrderCheckOwned)

	otherOrder, err := factory.CreateWorkOrder(db, "Different task", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = otherOrder.ReportAgentChecks(db, []models.FactoryWorkOrderCheckParams{
		score(models.PlanningClarityCheckKey, run.ID),
		score(models.PlanningComplexityCheckKey, run.ID),
		score(models.PlanningVerifiabilityCheckKey, run.ID),
	})
	require.ErrorIs(t, err, models.ErrFactoryWorkOrderCheckOwned)

	for _, bad := range []struct{ score, max float64 }{{3, 5}, {2.5, 3}, {0, 3}} {
		clarity := score(models.PlanningClarityCheckKey, run.ID)
		clarity.Score, clarity.MaxScore = bad.score, bad.max
		_, err = order.ReportAgentChecks(db, []models.FactoryWorkOrderCheckParams{
			clarity,
			score(models.PlanningComplexityCheckKey, run.ID),
			score(models.PlanningVerifiabilityCheckKey, run.ID),
		})
		require.ErrorIs(t, err, models.ErrFactoryWorkOrderCheckInvalid)
		require.ErrorContains(t, err, "max_score 3")
	}

	_, err = order.ReportAgentChecks(db, []models.FactoryWorkOrderCheckParams{
		score(models.PlanningClarityCheckKey, run.ID),
		score(models.PlanningComplexityCheckKey, run.ID),
		score(models.PlanningVerifiabilityCheckKey, run.ID),
	})
	require.NoError(t, err)
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 3)
}

func TestPreviewTaskChatMoveSkipsAnEmptyStage(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Skip an empty stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Ship", "ship")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry, StageKey: "ship",
	}})
	require.NoError(t, err)
	base := line.StagesValue()
	require.GreaterOrEqual(t, len(base), 2)
	gap := models.FactoryLineStage{ID: uuid.New(), Key: "gap", Name: "Gap", Kind: models.FactoryLineStagePhase}
	ship := models.FactoryLineStage{ID: uuid.New(), Key: "ship", Name: "Ship", Kind: models.FactoryLineStagePhase}
	stages := []models.FactoryLineStage{base[0], gap, ship}
	stages = append(stages, base[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))

	preview, err := order.PreviewTaskChatMove(db, "gap")
	require.NoError(t, err)
	require.NotNil(t, preview)
	assert.NotEqual(t, "gap", preview.SideEffects.AutoAdvanceStage)
	assert.NotEqual(t, "ship", preview.SideEffects.AutoAdvanceStage)
	assert.Contains(t, preview.SideEffects.AutoAdvanceAutomationIDs, canvas.ID.String())

	result, err := order.MoveToStage(db, "gap", &r.User)
	require.NoError(t, err)
	assert.Equal(t, preview.SideEffects.AutoAdvanceStage, result.Stage)
}

func TestMoveToStageReactivatesAFinishedTraversal(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Finished traversal", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Ship", "ship")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry, StageKey: "ship",
	}})
	require.NoError(t, err)
	base := line.StagesValue()
	require.GreaterOrEqual(t, len(base), 2)
	ship := models.FactoryLineStage{ID: uuid.New(), Key: "ship", Name: "Ship", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{base[0], ship}, base[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	var dispatch *models.FactoryWorkOrderLineDispatch
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, _, dispatchErr = line.Dispatch(tx, order)
		return dispatchErr
	}))
	require.NoError(t, dispatch.Finish(db, models.CanvasRunResultPassed))

	_, err = order.MoveToStage(db, "ship", &r.User)
	require.NoError(t, err)

	reloaded, err := models.FindWorkOrderLineDispatch(db, dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, reloaded.State)
	var count int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderLineDispatch{}).Where("work_order_id = ?", order.ID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestPlacementStopsTheColumnAppRunOfTheOldStage(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Verify step", "verify")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)
	custom, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Inspect", "inspect")
	require.NoError(t, custom.SetColumnKey(db, models.CanvasColumnKeyImplement))
	workspace, workspaceEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Verify app", "check")
	require.NoError(t, workspace.SetColumnKey(db, models.CanvasColumnKeyVerify))

	for _, useMove := range []bool{false, true} {
		order, err := factory.CreateWorkOrder(db, "Leave Implement", "", &r.User, nil, nil)
		require.NoError(t, err)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, _, err := line.Dispatch(tx, order)
			return err
		}))
		inspect, err := models.CreateCanvasRunInTransaction(db, custom.ID, entry, models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		require.NoError(t, order.RecordRefinementRun(db, inspect.ID))
		other, err := models.CreateCanvasRunInTransaction(db, workspace.ID, workspaceEntry, models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		require.NoError(t, order.RecordRefinementRun(db, other.ID))

		preview, err := order.PreviewTaskChatStart(db, second.ID)
		require.NoError(t, err)
		assert.Contains(t, preview.SideEffects.CancelsRunIDs, inspect.ID.String())
		assert.NotContains(t, preview.SideEffects.CancelsRunIDs, other.ID.String())
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if useMove {
				_, err := order.MoveToStage(tx, preview.OwnerStage, &r.User)
				return err
			}
			_, err := order.PlaceAutomation(tx, second.ID, &r.User)
			return err
		}))
		stopped, err := models.FindUnscopedCanvasRun(db, inspect.ID)
		require.NoError(t, err)
		assert.NotEqual(t, models.CanvasRunStateStarted, stopped.State)
		kept, err := models.FindUnscopedCanvasRun(db, other.ID)
		require.NoError(t, err)
		assert.Equal(t, models.CanvasRunStateStarted, kept.State)
	}
}

func TestPreviewListsThePlanningRunThatAStartStops(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Still planning", "", &r.User, nil, nil)
	require.NoError(t, err)
	implement, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	backlog, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: models.FactoryAppBacklogTriggerID, Name: "Backlog", Type: models.NodeTypeTrigger,
		Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 1)),
	}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, backlog.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, order.RecordRefinementRun(db, run.ID))

	preview, err := order.PreviewTaskChatStart(db, implement.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{run.ID.String()}, preview.SideEffects.CancelsRunIDs)
	moved, err := order.PreviewTaskChatMove(db, preview.OwnerStage)
	require.NoError(t, err)
	assert.Equal(t, []string{run.ID.String()}, moved.SideEffects.CancelsRunIDs)

	require.NoError(t, db.Model(run).Update("state", models.CanvasRunStateFinished).Error)
	preview, err = order.PreviewTaskChatStart(db, implement.ID)
	require.NoError(t, err)
	assert.Empty(t, preview.SideEffects.CancelsRunIDs)
}
