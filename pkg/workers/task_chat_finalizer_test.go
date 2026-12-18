package workers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestFinalizerCreatesTheAssistantCanvasWithTheWebhookURL(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "Assistant canvas")
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Hello", AuthorUserID: &r.User, Delivered: false,
	})
	require.NoError(t, err)
	finalizer := NewRunFinalizer("", r.Registry).WithEncryptor(r.Encryptor).WithAuthService(r.AuthService).WithWebhookBaseURL("https://hooks.example")

	require.NoError(t, factoryactions.RetryIdleTaskChatWakes(taskChatContext(t, r), finalizer.factoryIntakeDeps(), db))

	stored, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.AssistantCanvasID)
	var canvas models.Canvas
	require.NoError(t, db.First(&canvas, "id = ?", *stored.AssistantCanvasID).Error)
	require.NotNil(t, canvas.LiveVersionID)

	otherFactory, otherOrder := taskChatOrder(t, r, db, "Missing webhook URL")
	otherChat, err := models.EnsureTaskChat(db, otherOrder)
	require.NoError(t, err)
	_, err = otherChat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Hello", AuthorUserID: &r.User, Delivered: false,
	})
	require.NoError(t, err)
	withoutURL := NewRunFinalizer("", r.Registry).WithEncryptor(r.Encryptor).WithAuthService(r.AuthService)
	require.NoError(t, factoryactions.RetryIdleTaskChatWakes(taskChatContext(t, r), withoutURL.factoryIntakeDeps(), db))
	otherStored, err := models.FindFactory(db, r.Organization.ID, otherFactory.ID)
	require.NoError(t, err)
	assert.Nil(t, otherStored.AssistantCanvasID)
}

func TestFinalizerResumesAQueuedCard(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	_, order, _, writerRun := queuedTaskChatCard(t, r, db, "Resume through the finalizer")
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)

	_, _, err := models.RecordFinishedTaskChatRun(db, writerRun)
	require.NoError(t, err)
	require.NoError(t, factoryactions.ResumeQueuedTaskChatCards(context.Background(), finalizer.factoryIntakeDeps(), db, writerRun))

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	require.Len(t, executions, 1)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var stored models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&stored).Error)
	assert.Contains(t, string(stored.Data), `"state": "running"`)
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, "The queued action did not start.").Count(&notices).Error)
	assert.Zero(t, notices)
}

func TestFinalizerRetriesAFailedAssistantRun(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "Fail through the finalizer")
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)
	deps := finalizer.factoryIntakeDeps()
	ctx := taskChatContext(t, r)
	_, err := factoryactions.SendTaskChatMessage(ctx, taskChatAPIDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	firstRun := *chat.CanvasRunID

	finishTaskChatRun(t, db, firstRun, models.CanvasRunResultFailed)
	_, _, err = models.RecordFinishedTaskChatRun(db, firstRun)
	require.NoError(t, err)
	_, _, _, err = factoryactions.WakeTaskChatForFinishedRun(context.Background(), deps, db, firstRun)
	require.NoError(t, err)
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	assert.NotEqual(t, firstRun, *chat.CanvasRunID)
	secondRun := *chat.CanvasRunID
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageNotice, Text: "A run the chat started has finished.", Delivered: false,
	})
	require.NoError(t, err)
	during, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Sent during the second run", AuthorUserID: &r.User, Delivered: false,
	})
	require.NoError(t, err)

	finishTaskChatRun(t, db, secondRun, models.CanvasRunResultFailed)
	_, _, err = models.RecordFinishedTaskChatRun(db, secondRun)
	require.NoError(t, err)
	_, _, _, err = factoryactions.WakeTaskChatForFinishedRun(context.Background(), deps, db, secondRun)
	require.NoError(t, err)
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Nil(t, chat.CanvasRunID)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(2), runs)
	var notices []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ? AND text = ?", chat.ID, models.TaskChatMessageNotice, "The assistant failed to start. Send a new message to try again.").Find(&notices).Error)
	assert.Len(t, notices, 1)
	var pending models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND text = ?", chat.ID, "A run the chat started has finished.").First(&pending).Error)
	assert.Contains(t, string(pending.Data), "wake_failed")
	require.NoError(t, db.First(during, "id = ?", during.ID).Error)
	assert.NotContains(t, string(during.Data), "wake_failed")
	require.NoError(t, db.Model(during).Update("delivered", true).Error)

	require.NoError(t, factoryactions.RetryIdleTaskChatWakes(context.Background(), deps, db))
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(2), runs)

	_, err = factoryactions.SendTaskChatMessage(ctx, taskChatAPIDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Try again",
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(3), runs)
}

func TestFinalizerDoesNotRetryAfterAnotherRunFails(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "Another run failed")
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)
	deps := finalizer.factoryIntakeDeps()
	_, err := factoryactions.SendTaskChatMessage(taskChatContext(t, r), taskChatAPIDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	finishTaskChatRun(t, db, *chat.CanvasRunID, models.CanvasRunResultPassed)
	_, _, err = models.RecordFinishedTaskChatRun(db, *chat.CanvasRunID)
	require.NoError(t, err)
	_, _, _, err = factoryactions.WakeTaskChatForFinishedRun(context.Background(), deps, db, *chat.CanvasRunID)
	require.NoError(t, err)

	otherCanvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "start", Type: models.NodeTypeComponent,
	}}, nil)
	otherRun, err := models.CreateCanvasRunInTransaction(db, otherCanvas.ID, "start", models.CanvasRunStateFinished, models.CanvasRunResultFailed)
	require.NoError(t, err)
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageRunEvent, Text: "The run failed.", AuthorRunID: &otherRun.ID, Delivered: true,
	})
	require.NoError(t, err)
	_, _, _, err = factoryactions.WakeTaskChatForFinishedRun(context.Background(), deps, db, otherRun.ID)
	require.NoError(t, err)

	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, "The assistant failed to start. Send a new message to try again.").Count(&notices).Error)
	assert.Zero(t, notices)
}

func TestChatRerunLetsTheStageAdvance(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Rerun one sibling", "", &r.User, nil, nil)
	require.NoError(t, err)
	lineStep, lineEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: lineStep.ID, Entrypoint: lineEntry,
	}})
	require.NoError(t, err)
	stageID := uuid.New()
	auto := true
	stage := models.FactoryLineStage{
		ID: stageID, Key: "custom-" + stageID.String(), Name: "QA", Kind: models.FactoryLineStagePhase, AutoAdvance: &auto,
	}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	first, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Lint", "lint")
	second, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Test", "test")
	require.NoError(t, first.SetColumnKey(db, stage.Key))
	require.NoError(t, second.SetColumnKey(db, stage.Key))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := order.PlaceAutomation(tx, first.ID, &r.User)
		return err
	}))
	var failed models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).First(&failed).Error)
	require.NoError(t, failed.MarkFinished(db, models.CanvasRunResultFailed))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := order.PlaceAutomation(tx, second.ID, &r.User)
		return err
	}))
	var passed models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ? AND id <> ?", order.ID, failed.ID).First(&passed).Error)
	require.NoError(t, passed.MarkFinished(db, models.CanvasRunResultPassed))
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	result, err := dispatch.StageResult(db, passed.StepIndex)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunResultPassed, result)

	order, err = factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	current, ok := dispatch.StageByKey(dispatch.CurrentStageKey)
	require.True(t, ok)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		locked, lockErr := models.LockWorkOrderLineDispatch(tx, dispatch.ID)
		if lockErr != nil {
			return lockErr
		}
		_, _, advanceErr := NewRunFinalizer("", r.Registry).advancePassedFactoryStage(tx, locked, factory, order, current, *passed.RunID)
		return advanceErr
	}))
	dispatch, err = order.LatestLineDispatch(db)
	require.NoError(t, err)
	assert.NotEqual(t, stage.Key, dispatch.CurrentStageKey)
	assert.Nil(t, dispatch.PlacementStepIndex)
	var nextRuns int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", lineStep.ID).Count(&nextRuns).Error)
	assert.Equal(t, int64(1), nextRuns)
}

func TestStoppedRunDoesNotRetryWhenItIsRecordedFailed(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "Stop while the run fails")
	deps := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService).factoryIntakeDeps()
	ctx := taskChatContext(t, r)
	_, err := factoryactions.SendTaskChatMessage(ctx, taskChatAPIDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	runID := *chat.CanvasRunID
	_, err = factoryactions.StopTaskChatAssistant(ctx, deps, r.Organization.ID.String(), &pb.StopTaskChatAssistantRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	finishTaskChatRun(t, db, runID, models.CanvasRunResultFailed)
	_, _, err = models.RecordFinishedTaskChatRun(db, runID)
	require.NoError(t, err)
	_, _, _, err = factoryactions.WakeTaskChatForFinishedRun(context.Background(), deps, db, runID)
	require.NoError(t, err)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
}

func TestFinalizerPostsOneNoticeWhenTheAssistantDoesNotStart(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "No owner")
	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)
	deps := finalizer.factoryIntakeDeps()
	_, err := factoryactions.SendTaskChatMessage(taskChatContext(t, r), taskChatAPIDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageNotice, Text: "A run the chat started has finished.", Delivered: false,
	})
	require.NoError(t, err)

	var before int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text LIKE ?", chat.ID, "The assistant did not start%").Count(&before).Error)
	for range 3 {
		require.NoError(t, factoryactions.RetryIdleTaskChatWakes(context.Background(), deps, db))
	}
	var after int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text LIKE ?", chat.ID, "The assistant did not start%").Count(&after).Error)
	assert.Equal(t, before+1, after)
}

func TestFinalizerDoesNotWakeAStoppedTurn(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "Stop the pending notice")
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)
	deps := finalizer.factoryIntakeDeps()
	ctx := taskChatContext(t, r)
	_, err := factoryactions.SendTaskChatMessage(ctx, taskChatAPIDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: "Start",
	})
	require.NoError(t, err)
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NotNil(t, chat.CanvasRunID)
	runID := *chat.CanvasRunID
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageNotice, Text: "A run the chat started has finished.", Delivered: false,
	})
	require.NoError(t, err)
	_, err = factoryactions.StopTaskChatAssistant(ctx, deps, r.Organization.ID.String(), &pb.StopTaskChatAssistantRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	finishTaskChatRun(t, db, runID, models.CanvasRunResultCancelled)

	_, _, err = models.RecordFinishedTaskChatRun(db, runID)
	require.NoError(t, err)
	_, _, _, err = factoryactions.WakeTaskChatForFinishedRun(context.Background(), deps, db, runID)
	require.NoError(t, err)
	require.NoError(t, factoryactions.RetryIdleTaskChatWakes(context.Background(), deps, db))

	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", *chat.CanvasID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
	assert.Nil(t, chat.CanvasRunID)
}

func TestFinalizerDoesNotClaimAnUnrelatedQueuedStep(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Queued step", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, placeErr := order.PlaceAutomation(tx, canvas.ID, &r.User)
		return placeErr
	}))
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("line_dispatch_id = ?", dispatch.ID).Update("status", models.FactoryWorkOrderExecutionStatusFinished).Error)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", canvas.ID).Update("state", models.CanvasRunStateFinished).Error)
	queued := models.FactoryWorkOrderQueueItem{
		ID: uuid.New(), OrganizationID: factory.OrganizationID, FactoryID: factory.ID, WorkOrderID: order.ID,
		LineID: dispatch.LineID, LineDispatchID: dispatch.ID, AppID: canvas.ID, StageKey: dispatch.CurrentStageKey,
		StepIndex: 0, StepName: "Implement", CreatedAt: time.Now(),
	}
	require.NoError(t, db.Create(&queued).Error)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	effects := preview.SideEffects
	effects.CancelsRunIDs = append(effects.CancelsRunIDs, writer.ID.String())
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	card := map[string]any{
		"state": models.TaskChatActionQueued, "type": models.TaskChatActionStartAutomation,
		"automation": canvas.ID.String(), "canvas_id": canvas.ID.String(), "run_id": writer.ID.String(),
		"acting_user_id": r.User.String(), "request_id": "req-resume", "instructions": "Keep the helper",
		"fingerprint": models.TaskChatSideEffectFingerprint(effects), "side_effects": effects,
	}
	encoded, err := json.Marshal(card)
	require.NoError(t, err)
	_, _, err = chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-resume", PayloadHash: models.TaskChatRunRequestHash(canvas.ID.String(), "Keep the helper", "", models.TaskChatActionIntentExplicit),
		AutomationID: canvas.ID.String(), Instructions: "Keep the helper", Status: models.TaskChatActionQueued,
		ActingUserID: &r.User, Result: datatypes.JSON(encoded),
	})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "Queued", Data: datatypes.JSON(encoded), AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)

	_, _, err = models.RecordFinishedTaskChatRun(db, writer.ID)
	require.NoError(t, err)
	require.NoError(t, factoryactions.ResumeQueuedTaskChatCards(context.Background(), finalizer.factoryIntakeDeps(), db, writer.ID))

	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "req-resume").First(&request).Error)
	assert.Contains(t, string(request.Result), "Keep the helper")
	assert.NotContains(t, string(request.Result), queued.ID.String())
	var stored models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&stored).Error)
	assert.Contains(t, string(stored.Data), `"state": "proposed"`)
	var failed int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND text = ?", chat.ID, "The queued action did not start.").Count(&failed).Error)
	assert.Zero(t, failed)
}

func TestFinalizerDoesNotWakeAHeldAnswer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatOrder(t, r, db, "Hold the first answer")
	message, err := factoryactions.AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{
		{Prompt: "First?", Options: []models.TaskChatQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Prompt: "Second?", Options: []models.TaskChatQuestionOption{{Label: "C"}, {Label: "D"}}},
	})
	require.NoError(t, err)
	_, err = factoryactions.AnswerTaskChatQuestion(taskChatContext(t, r), NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService).factoryIntakeDeps(), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "A",
	})
	require.NoError(t, err)

	require.NoError(t, factoryactions.RetryIdleTaskChatWakes(context.Background(), NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService).factoryIntakeDeps(), db))

	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.TaskChatStateIdle, chat.State)
	assert.Nil(t, chat.CanvasRunID)
	var answer models.TaskChatMessage
	require.NoError(t, db.Where("source_message_id = ? AND kind = ?", message.ID, models.TaskChatMessageAnswer).First(&answer).Error)
	assert.False(t, answer.Delivered)
}

func TestBillingBlockedWakeMovesToTheBackOfTheSweep(t *testing.T) {
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	plan := billingmodels.BillingPlan{
		Key: "task_chat_" + uuid.NewString()[:8], Name: "Card required", Category: "paid",
		Visibility: "private", CreditFrequency: "none", CreditExpiration: "never",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, r.Organization.ID, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"pagination":{"max_page":1}}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("POLAR_ACCESS_TOKEN", "test")
	t.Setenv("POLAR_API_BASE_URL", server.URL)
	_, order := taskChatOrder(t, r, db, "Billing blocks the wake")
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Still waiting", AuthorUserID: &r.User, Delivered: false,
	})
	require.NoError(t, err)
	past := time.Now().Add(-2 * time.Hour)
	require.NoError(t, db.Model(chat).Update("updated_at", past).Error)
	finalizer := NewRunFinalizer("", r.Registry).WithAuthService(r.AuthService)

	require.NoError(t, factoryactions.RetryIdleTaskChatWakes(context.Background(), finalizer.factoryIntakeDeps(), db))

	var stored models.TaskChat
	require.NoError(t, db.First(&stored, "id = ?", chat.ID).Error)
	assert.True(t, stored.UpdatedAt.After(past.Add(time.Minute)), stored.UpdatedAt.String())
}

func queuedTaskChatCard(t *testing.T, r *support.ResourceRegistry, db *gorm.DB, title string) (*models.Factory, *models.FactoryWorkOrder, *models.Canvas, uuid.UUID) {
	t.Helper()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, title, "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	stageID := uuid.New()
	stage := models.FactoryLineStage{
		ID: stageID, Key: "custom-" + stageID.String(), Name: "Build", Kind: models.FactoryLineStagePhase,
	}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, canvas.SetColumnKey(db, stage.Key))
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateFinished, models.CanvasRunResultPassed)
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	effects := preview.SideEffects
	effects.CancelsRunIDs = append(effects.CancelsRunIDs, writer.ID.String())
	encoded, err := json.Marshal(map[string]any{
		"state": models.TaskChatActionQueued, "type": models.TaskChatActionStartAutomation,
		"automation": canvas.ID.String(), "canvas_id": canvas.ID.String(), "run_id": writer.ID.String(),
		"acting_user_id": r.User.String(), "side_effects": effects,
		"fingerprint": models.TaskChatSideEffectFingerprint(effects),
	})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "Queued", Data: datatypes.JSON(encoded), AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	return factory, order, canvas, writer.ID
}

func taskChatOrder(t *testing.T, r *support.ResourceRegistry, db *gorm.DB, title string) (*models.Factory, *models.FactoryWorkOrder) {
	t.Helper()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, title, "", &r.User, nil, nil)
	require.NoError(t, err)
	return factory, order
}

func taskChatAPIDeps(r *support.ResourceRegistry) factoryactions.IntakeDependencies {
	return factoryactions.IntakeDependencies{
		Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000",
	}
}

func taskChatContext(t *testing.T, r *support.ResourceRegistry) context.Context {
	t.Helper()
	return metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-user-id", r.User.String()))
}

func finishTaskChatRun(t *testing.T, db *gorm.DB, runID uuid.UUID, result string) {
	t.Helper()
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", runID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": result,
	}).Error)
}
