package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestListTaskChatAutomationsMarksAWorkspaceAutomation(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "List automations", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Nightly", "nightly")
	require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ?", canvas.ID).Update("metadata", datatypes.NewJSONType(map[string]any{
		models.FactoryAppTemplateMetadataKey: map[string]any{"runsOnTask": false, "startMode": "webhook"},
	})).Error)

	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	var found *TaskChatAutomationView
	for i := range views {
		if views[i].CanvasID == canvas.ID.String() {
			found = &views[i]
		}
	}
	require.NotNil(t, found)
	assert.False(t, found.CanRun)
	assert.Equal(t, "workspace", found.RunContext)
	assert.Equal(t, []string{"webhook"}, found.TriggerModes)
	assert.Contains(t, found.Reason, "workspace")
}

func TestListTaskChatAutomationsRefusesAScheduleAutomation(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Schedule", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Nightly", "nightly")
	require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ?", canvas.ID).Update("metadata", datatypes.NewJSONType(map[string]any{
		models.FactoryAppTemplateMetadataKey: map[string]any{"runsOnTask": true, "startMode": "scheduled"},
	})).Error)

	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	var found *TaskChatAutomationView
	for i := range views {
		if views[i].CanvasID == canvas.ID.String() {
			found = &views[i]
		}
	}
	require.NotNil(t, found)
	assert.False(t, found.CanRun)
	assert.Contains(t, found.Reason, "does not start")
}

func TestResolveTaskChatCanvasRefusesAnotherWorkspace(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	other, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("other"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, other.ID, "Nightly", "nightly")

	_, _, err = resolveTaskChatCanvas(db, factory, canvas.ID.String())
	assert.ErrorIs(t, err, models.ErrTaskChatRequestConflict)
}

func TestAutomationRunBlockRefusesAWorkspaceAutomation(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Nightly", "nightly")
	require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ?", canvas.ID).Update("metadata", datatypes.NewJSONType(map[string]any{
		models.FactoryAppTemplateMetadataKey: map[string]any{"runsOnTask": false},
	})).Error)
	assert.Contains(t, automationRunBlock(db, canvas), "workspace")
}

func TestImmediateStartIntoAFullStageBindsOnAdmission(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	firstOrder, err := factory.CreateWorkOrder(db, "Occupies the stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	secondOrder, err := factory.CreateWorkOrder(db, "Waits for a slot", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	limit := 1
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry, MaxParallelism: &limit,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	var startedRun uuid.UUID
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		placement, placeErr := firstOrder.PlaceAutomation(tx, canvas.ID, &r.User)
		if placeErr != nil {
			return placeErr
		}
		require.NotNil(t, placement.Started)
		require.NotNil(t, placement.Started.Run)
		startedRun = placement.Started.Run.ID
		return nil
	}))

	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, secondOrder, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Start when a slot is free", RequestID: "req-queue",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "req-queue").First(&request).Error)
	assert.Contains(t, string(request.Result), "queue_item_id")
	assert.Equal(t, models.TaskChatActionQueued, request.Status)
	var queued models.FactoryWorkOrderQueueItem
	require.NoError(t, db.Where("work_order_id = ?", secondOrder.ID).First(&queued).Error)

	var execution models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("run_id = ?", startedRun).First(&execution).Error)
	require.NoError(t, execution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, admitErr := models.AdmitQueuedForStep(tx, line.ID, canvas.ID, queued.StageKey)
		return admitErr
	}))

	require.NoError(t, db.Where("request_id = ?", "req-queue").First(&request).Error)
	require.NotNil(t, request.RunID)
	chat, err := models.FindTaskChatByWorkOrder(db, secondOrder.ID)
	require.NoError(t, err)
	var card models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&card).Error)
	assert.Contains(t, string(card.Data), `"state": "running"`)
	assert.Contains(t, string(card.Data), request.RunID.String())
}

func TestReusedRequestIDDoesNotResetAQueuedStart(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	occupies, err := factory.CreateWorkOrder(db, "Occupies the stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	waiting, err := factory.CreateWorkOrder(db, "Keeps its request", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	limit := 1
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry, MaxParallelism: &limit,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	var startedRun uuid.UUID
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		placement, placeErr := occupies.PlaceAutomation(tx, canvas.ID, &r.User)
		if placeErr != nil {
			return placeErr
		}
		startedRun = placement.Started.Run.ID
		return nil
	}))

	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Keep the helper for A", RequestID: "x",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Do B instead", RequestID: "x",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.ErrorIs(t, err, models.ErrTaskChatRequestBusy)

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "x").First(&request).Error)
	assert.Equal(t, "Keep the helper for A", request.Instructions)
	assert.Contains(t, string(request.Result), "queue_item_id")
	var queued models.FactoryWorkOrderQueueItem
	require.NoError(t, db.Where("work_order_id = ?", waiting.ID).First(&queued).Error)
	var execution models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("run_id = ?", startedRun).First(&execution).Error)
	require.NoError(t, execution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, admitErr := models.AdmitQueuedForStep(tx, line.ID, canvas.ID, queued.StageKey)
		return admitErr
	}))

	require.NoError(t, db.Where("request_id = ?", "x").First(&request).Error)
	assert.Equal(t, "Keep the helper for A", request.Instructions)
	require.NotNil(t, request.RunID)
	chat, err := models.FindTaskChatByWorkOrder(db, waiting.ID)
	require.NoError(t, err)
	var card models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&card).Error)
	assert.Contains(t, string(card.Data), `"state": "running"`)
	assert.Contains(t, string(card.Data), request.RunID.String())
}

func TestStartTaskChatAutomationReusesOneRequestID(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Start once", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	input := RunnerTaskChatStart{
		Automation:   canvas.ID.String(),
		Instructions: "Keep the helper",
		RequestID:    "req-start",
		Intent:       models.TaskChatActionIntentExplicit,
		OriginID:     uuid.New(),
		Actor:        r.User,
	}

	first, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, input)
	require.NoError(t, err)
	second, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, input)
	require.NoError(t, err)
	assert.Equal(t, first["card_id"], second["card_id"])

	input.Instructions = "Change the helper"
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, input)
	assert.ErrorIs(t, err, models.ErrTaskChatRequestConflict)

	var count int64
	require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("request_id = ?", "req-start").Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestPostTaskChatRunMessageRefusesAnEndedChat(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ended", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Update("wait_kind", models.TaskChatWaitKindEnded).Error)

	_, err = PostTaskChatRunMessage(db, order, uuid.New(), "Still here")
	assert.ErrorIs(t, err, models.ErrTaskChatReadOnly)
}

func TestWakeTaskChatForFinishedRunNotifiesARunningAssistant(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Wake", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "assistant", Name: "Assistant", Type: models.NodeTypeComponent,
	}}, nil)
	root := support.EmitCanvasEventForNode(t, canvas.ID, "assistant", "default", nil)
	assistant, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, root)
	require.NoError(t, err)
	assistantRun := assistant.ID
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"state":         models.TaskChatStateRunning,
		"canvas_run_id": assistantRun,
	}).Error)
	finished := uuid.New()
	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-finished", PayloadHash: "hash", Status: "accepted",
	})
	require.NoError(t, err)
	request, err := findTaskChatRequest(db, chat.ID, "req-finished")
	require.NoError(t, err)
	require.NoError(t, request.BindRun(db, finished, "accepted", nil))

	events, _, _, err := WakeTaskChatForFinishedRun(t.Context(), IntakeDependencies{}, db, finished)
	require.NoError(t, err)
	assert.Empty(t, events)

	var notices []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageNotice).Find(&notices).Error)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0].Text, "has finished")

	reloaded, err := models.FindTaskChat(db, chat.ID)
	require.NoError(t, err)
	require.NotNil(t, reloaded.CanvasRunID)
	assert.Equal(t, assistantRun, *reloaded.CanvasRunID)

	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-assistant", PayloadHash: "hash-2", Status: "accepted",
	})
	require.NoError(t, err)
	assistantRequest, err := findTaskChatRequest(db, chat.ID, "req-assistant")
	require.NoError(t, err)
	require.NoError(t, assistantRequest.BindRun(db, assistantRun, "accepted", nil))
	_, _, _, err = WakeTaskChatForFinishedRun(t.Context(), IntakeDependencies{}, db, assistantRun)
	require.NoError(t, err)
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageNotice).Find(&notices).Error)
	assert.Len(t, notices, 1)
}
