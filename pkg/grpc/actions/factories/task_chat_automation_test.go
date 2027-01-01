package factories

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestListTaskChatAutomationsMarksAWorkspaceAutomation(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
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
	support.EnableTaskChat(t, r)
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

// setCanvasTrigger changes the trigger of the canvas's only node. Template
// metadata stays empty, as on automations that the workspace defines in code.
func setCanvasTrigger(t *testing.T, db *gorm.DB, canvas *models.Canvas, trigger string) {
	t.Helper()
	require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ?", canvas.ID).
		Update("ref", datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: trigger}})).Error)
}

func findTaskChatAutomation(t *testing.T, views []TaskChatAutomationView, canvas *models.Canvas) TaskChatAutomationView {
	t.Helper()
	for _, view := range views {
		if view.CanvasID == canvas.ID.String() {
			return view
		}
	}
	require.FailNow(t, "automation is not in the list")
	return TaskChatAutomationView{}
}

func TestListTaskChatAutomationsRefusesAGitHubOnlyAutomation(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Address feedback", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Address PR feedback", "on-pr-comment")
	setCanvasTrigger(t, db, canvas, "github.onPRComment")

	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	found := findTaskChatAutomation(t, views, canvas)
	assert.False(t, found.CanRun)
	assert.Contains(t, found.Reason, "other events")
}

func TestListTaskChatAutomationsAllowsATaskAutomation(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Task automation", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Summarize", "on-work-order")
	setCanvasTrigger(t, db, canvas, "onWorkOrder")

	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	found := findTaskChatAutomation(t, views, canvas)
	assert.True(t, found.CanRun)
	assert.Empty(t, found.Reason)
}

func TestAskTaskChatUserRefusesAnOptionThatCannotStart(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Offer feedback", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Address PR feedback", "on-pr-comment")
	setCanvasTrigger(t, db, canvas, "github.onPRComment")

	_, err = AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{{
		Prompt: "How should we fix it?",
		Options: []models.TaskChatQuestionOption{{
			Label:  "Bump the packages on the pull request",
			Action: &models.TaskChatOptionAction{Type: models.TaskChatActionStartAutomation, Automation: canvas.ID.String()},
		}, {Label: "Do nothing"}},
	}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "other events")
}

func TestResolveTaskChatCanvasRefusesAnotherWorkspace(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	other, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("other"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, other.ID, "Nightly", "nightly")

	_, _, err = resolveTaskChatCanvas(db, factory, canvas.ID.String(), uuid.Nil)
	assert.ErrorIs(t, err, models.ErrTaskChatRequestConflict)
}

func TestTaskChatResolvesUUIDManifestIDsBeforeCanvasIDs(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	line, err := factory.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Plan", "start")
	other, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Build", "start")
	manifestID := other.ID.String()
	binding := models.FactoryConfigurationAutomation{
		OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID,
		StageKey: "backlog", ManifestID: manifestID, CanvasID: canvas.ID,
	}
	require.NoError(t, binding.Save(db))
	resolved, id, err := resolveTaskChatCanvas(db, factory, manifestID, uuid.Nil)
	require.NoError(t, err)
	assert.Equal(t, canvas.ID, resolved.ID)
	assert.Equal(t, manifestID, id)
	resolved, _, err = resolveTaskChatCanvas(db, factory, "", other.ID)
	require.NoError(t, err)
	assert.Equal(t, other.ID, resolved.ID)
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
	support.EnableTaskChat(t, r)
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

func TestKeyedStartWaitsForAdmissionBeforeLockingChat(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Start during admission", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	admission := db.Begin()
	require.NoError(t, admission.Error)
	defer admission.Rollback()
	_, err = models.AdmitQueuedForStep(admission, line.ID, canvas.ID, "")
	require.NoError(t, err)
	var backendPID int
	require.NoError(t, admission.Raw("SELECT pg_backend_pid()").Scan(&backendPID).Error)
	done := make(chan error, 1)
	go func() {
		done <- db.Transaction(func(tx *gorm.DB) error {
			_, _, err := StartTaskChatAutomationFromRunner(ctx, IntakeDependencies{AuthService: r.AuthService}, tx, factory, order, RunnerTaskChatStart{
				CanvasID: canvas.ID, RequestID: "admission", Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
			})
			return err
		})
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", backendPID).Scan(&waiting).Error
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond)
	// Admission must still be able to append a run event to this chat.
	_, err = chat.AppendMessage(admission, models.TaskChatMessageInput{Kind: models.TaskChatMessageRunEvent, Text: "Run admitted"})
	if err != nil {
		require.NoError(t, admission.Rollback().Error)
		<-done
		require.NoError(t, err)
	}
	require.NoError(t, admission.Commit().Error)
	require.NoError(t, <-done)
}

func TestReusedRequestIDDoesNotResetAQueuedStart(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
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

func TestFinishedQueuedRequestCanBeReused(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	occupies, err := factory.CreateWorkOrder(db, "Occupies the stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	waiting, err := factory.CreateWorkOrder(db, "Reuses a finished request", "", &r.User, nil, nil)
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
		Automation: canvas.ID.String(), Instructions: "Keep the helper for A", RequestID: "r1",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	var queued models.FactoryWorkOrderQueueItem
	require.NoError(t, db.Where("work_order_id = ?", waiting.ID).First(&queued).Error)
	var execution models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("run_id = ?", startedRun).First(&execution).Error)
	require.NoError(t, execution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, admitErr := models.AdmitQueuedForStep(tx, line.ID, canvas.ID, queued.StageKey)
		return admitErr
	}))
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	require.NotNil(t, request.RunID)
	admitted := *request.RunID
	admittedExecution := models.FactoryWorkOrderExecution{}
	require.NoError(t, db.Where("run_id = ?", admitted).First(&admittedExecution).Error)
	require.NoError(t, admittedExecution.MarkFinished(db, models.CanvasRunResultPassed))
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", admitted).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed,
	}).Error)

	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Do the next change", RequestID: "r1",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	assert.Equal(t, "Do the next change", request.Instructions)
	require.NotNil(t, request.RunID)
	assert.NotEqual(t, admitted, *request.RunID)
}

func TestMoveCancelsAQueuedChatStart(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	occupies, err := factory.CreateWorkOrder(db, "Occupies the stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	waiting, err := factory.CreateWorkOrder(db, "Leaves the queue", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	limit := 1
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry, MaxParallelism: &limit,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := occupies.PlaceAutomation(tx, canvas.ID, &r.User)
		return placeErr
	}))
	input := RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Wait for a slot", RequestID: "r-move",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	}
	initial, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, input)
	require.NoError(t, err)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, moveErr := waiting.MoveToStage(tx, models.FactoryLineStageBacklog, &r.User)
		return moveErr
	}))

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r-move").First(&request).Error)
	assert.Equal(t, models.TaskChatActionCancelled, request.Status)
	var queued int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderQueueItem{}).Where("work_order_id = ?", waiting.ID).Count(&queued).Error)
	assert.Zero(t, queued)
	chat, err := models.FindTaskChatByWorkOrder(db, waiting.ID)
	require.NoError(t, err)
	var card models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&card).Error)
	assert.Contains(t, string(card.Data), `"state": "cancelled"`)
	replayed, effects, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, input)
	require.NoError(t, err)
	assert.Equal(t, initial, replayed)
	assert.Nil(t, effects)
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, "The queued action was cancelled.").Count(&notices).Error)
	assert.Equal(t, int64(1), notices)
}

func TestCanvasDeletionCancelsAQueuedChatStart(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, occupies, waiting, canvas, _ := queuedChatStart(t, r, db, "r-delete")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return canvas.CancelQueuedFactoryDispatches(tx)
	}))
	assertQueuedCardCancelled(t, db, waiting.ID)
	_, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Start after the canvas queue is gone", RequestID: "r-delete",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r-delete").First(&request).Error)
	assert.Equal(t, "Start after the canvas queue is gone", request.Instructions)
	_ = occupies
}

func TestClosedOrderAdmissionCancelsAQueuedChatStart(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, occupies, waiting, canvas, line := queuedChatStart(t, r, db, "r-closed")
	require.NoError(t, db.Model(waiting).Update("state", models.FactoryWorkOrderStateClosed).Error)
	dispatch, err := occupies.LatestLineDispatch(db)
	require.NoError(t, err)
	var execution models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("line_dispatch_id = ?", dispatch.ID).First(&execution).Error)
	require.NoError(t, execution.MarkFinished(db, models.CanvasRunResultPassed))
	var queued models.FactoryWorkOrderQueueItem
	require.NoError(t, db.Where("work_order_id = ?", waiting.ID).First(&queued).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, admitErr := models.AdmitQueuedForStep(tx, line.ID, canvas.ID, queued.StageKey)
		return admitErr
	}))
	assertQueuedCardCancelled(t, db, waiting.ID)
	waiting, err = factory.FindWorkOrder(db, waiting.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(waiting).Update("state", models.FactoryWorkOrderStateOpen).Error)
	waiting.State = models.FactoryWorkOrderStateOpen
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Start after the closed admission", RequestID: "r-closed",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r-closed").First(&request).Error)
	assert.Equal(t, "Start after the closed admission", request.Instructions)
}

func queuedChatStart(t *testing.T, r *support.ResourceRegistry, db *gorm.DB, requestID string) (*models.Factory, *models.FactoryWorkOrder, *models.FactoryWorkOrder, *models.Canvas, *models.FactoryLine) {
	t.Helper()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	occupies, err := factory.CreateWorkOrder(db, "Occupies the stage", "", &r.User, nil, nil)
	require.NoError(t, err)
	waiting, err := factory.CreateWorkOrder(db, "Waits in the queue", "", &r.User, nil, nil)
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
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := occupies.PlaceAutomation(tx, canvas.ID, &r.User)
		return placeErr
	}))
	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, waiting, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Wait for a slot", RequestID: requestID,
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	return factory, occupies, waiting, canvas, line
}

func assertQueuedCardCancelled(t *testing.T, db *gorm.DB, orderID uuid.UUID) {
	t.Helper()
	var queued int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderQueueItem{}).Where("work_order_id = ?", orderID).Count(&queued).Error)
	assert.Zero(t, queued)
	chat, err := models.FindTaskChatByWorkOrder(db, orderID)
	require.NoError(t, err)
	var card models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&card).Error)
	assert.Contains(t, string(card.Data), `"state": "cancelled"`)
}

func TestAssistantRunEventStaysOutOfTheTranscript(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Hide the assistant run")
	assistantCanvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Assistant", "start")
	require.NoError(t, db.Model(factory).Update("assistant_canvas_id", assistantCanvas.ID).Error)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	assistantRun, err := models.CreateCanvasRunInTransaction(db, assistantCanvas.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, models.RecordTaskChatRunEvent(db, order, assistantRun, "started", "Assistant", ""))
	otherCanvas, otherEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	otherRun, err := models.CreateCanvasRunInTransaction(db, otherCanvas.ID, otherEntry, models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	require.NoError(t, models.RecordTaskChatRunEvent(db, order, otherRun, "finished", "Implement", "Build"))

	var stored models.TaskChatMessage
	require.NoError(t, db.Where("author_run_id = ?", assistantRun.ID).First(&stored).Error)
	var storedData map[string]any
	require.NoError(t, json.Unmarshal(stored.Data, &storedData))
	assert.Equal(t, true, storedData["assistant"])
	body, err := taskChatResponse(db, factory, order, chat, 0)
	require.NoError(t, err)
	var runEvents int
	for _, message := range body.GetMessages() {
		if message.GetKind() != models.TaskChatMessageRunEvent {
			continue
		}
		runEvents++
		var data map[string]any
		require.NoError(t, json.Unmarshal([]byte(message.GetDataJson()), &data))
		assert.NotEqual(t, true, data["assistant"])
		assert.Equal(t, otherRun.ID.String(), data["run_id"])
	}
	assert.Equal(t, 1, runEvents)
}

func TestStartTaskChatAutomationReusesOneRequestID(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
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
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	locked := db.WithContext(ctx).Begin()
	require.NoError(t, locked.Error)
	defer locked.Rollback()
	require.NoError(t, chat.LockForUpdate(locked))
	var backendPID int
	require.NoError(t, locked.Raw("SELECT pg_backend_pid()").Scan(&backendPID).Error)
	newTurn := input
	newTurn.OriginID = uuid.New()
	done := make(chan error, 1)
	go func() {
		done <- db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			_, _, err := StartTaskChatAutomationFromRunner(ctx, IntakeDependencies{AuthService: r.AuthService}, tx, factory, order, newTurn)
			return err
		})
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", backendPID).Scan(&waiting).Error
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond)
	var lockedRequest models.TaskChatRunRequest
	lockErr := locked.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Where("chat_id = ? AND request_id = ?", chat.ID, input.RequestID).Take(&lockedRequest).Error
	require.NoError(t, locked.Rollback().Error)
	require.NoError(t, <-done)
	require.NoError(t, lockErr, "a runner waiting for the chat must not hold the request row")

	// The newer turn can reset a proposal, but the selector replay must stay in that turn.
	input.OriginID = newTurn.OriginID
	first, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, input)
	require.NoError(t, err)
	input.Automation, input.CanvasID = "", canvas.ID
	second, _, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, input)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	// Simulate a pre-upgrade request whose queue admission updated the card, not Result.
	legacyHash := models.TaskChatRunRequestHash(canvas.ID.String(), input.Instructions, "", input.Intent)
	require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("action_message_id = ?", first["card_id"]).Updates(map[string]any{
		"initial_result": nil,
		"payload_hash":   legacyHash,
		"result":         datatypes.JSON(`{"state":"queued"}`),
	}).Error)
	runID := uuid.NewString()
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("id = ?", first["card_id"]).Update("data",
		datatypes.JSON(`{"state":"running","run_id":"`+runID+`"}`)).Error)
	legacy, effects, err := StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, input)
	require.NoError(t, err)
	assert.Nil(t, effects)
	assert.Equal(t, map[string]any{"status": "accepted", "run_id": runID, "card_id": first["card_id"], "result_source": "current_card"}, legacy)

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
	support.EnableTaskChat(t, r)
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

func TestListTaskChatAutomationsRefusesAStepOfAnotherLine(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	own, ownEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: own.ID, Entrypoint: ownEntry}})
	require.NoError(t, err)
	other, otherEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Other", "start")
	_, err = factory.CreateLine(db, "other", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: other.ID, Entrypoint: otherEntry}})
	require.NoError(t, err)
	done, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "PR closure", "on-close")
	require.NoError(t, done.SetColumnKey(db, models.CanvasColumnKeyDone))
	order, err := factory.CreateWorkOrder(db, "Two lines", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := line.Dispatch(tx, order)
		return err
	}))

	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	assert.True(t, findTaskChatAutomation(t, views, own).CanRun)
	assert.False(t, findTaskChatAutomation(t, views, other).CanRun)
	closure := findTaskChatAutomation(t, views, done)
	assert.False(t, closure.CanRun)
	assert.Contains(t, closure.Reason, "Move the task to Done")
}

func TestOperatorStartsFromTheChatWhenNothingStops(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Verify", "verify")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Operator start", "", &r.User, nil, nil)
	require.NoError(t, err)
	operator := support.CreateUser(t, r, r.Organization.ID)
	require.NoError(t, r.AuthService.AssignRole(operator.ID.String(), models.RoleOrgOperator, r.Organization.ID.String(), models.DomainTypeOrganization))
	start := func(canvas *models.Canvas, choice string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			chat, err := models.EnsureTaskChat(tx, order)
			if err != nil {
				return err
			}
			_, err = runTaskChatStart(t.Context(), taskChatDeps(r), tx, factory, order, chat, canvas, taskChatStartInput{Actor: operator.ID}, uuid.Nil, choice)
			return err
		})
	}

	require.NoError(t, start(first, ""))
	require.ErrorContains(t, start(second, ""), "You cannot do that on this task")
	require.ErrorContains(t, start(first, "stop_and_start"), "You cannot do that on this task")
}

func TestConfirmedQueuedStartBelongsToTheConfirmer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	r := support.Setup(t)
	db := database.DB(t.Context())
	_, order := taskChatFactoryOrder(t, r, "Queue as the confirmer")
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	proposer := support.CreateUser(t, r, r.Organization.ID)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-queued-confirm", PayloadHash: "hash", ActingUserID: &proposer.ID,
	})
	require.NoError(t, err)
	require.NoError(t, markTaskChatRequestQueued(db, chat, taskChatStartInput{RequestID: request.RequestID, Actor: r.User}, uuid.New(), nil))
	require.NoError(t, db.First(request, "id = ?", request.ID).Error)
	require.NotNil(t, request.ActingUserID)
	assert.Equal(t, r.User, *request.ActingUserID)
	assert.Equal(t, models.TaskChatActionQueued, request.Status)
}
