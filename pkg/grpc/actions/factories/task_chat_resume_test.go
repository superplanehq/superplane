package factories

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestResumeQueuedTaskChatCardStartsTheAutomation(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Resume the writer", "", &r.User, nil, nil)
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
	writerRun := uuid.New()
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	effects := preview.SideEffects
	effects.CancelsRunIDs = append(effects.CancelsRunIDs, writerRun.String())
	card := taskChatCard{
		State:        models.TaskChatActionQueued,
		Type:         models.TaskChatActionStartAutomation,
		Automation:   canvas.ID.String(),
		CanvasID:     canvas.ID.String(),
		RunID:        writerRun.String(),
		ActingUserID: r.User.String(),
		SideEffects:  effects,
		Fingerprint:  models.TaskChatSideEffectFingerprint(effects),
	}
	encoded, err := json.Marshal(card)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind:         models.TaskChatMessageAction,
		Text:         "Queued",
		Data:         datatypes.JSON(encoded),
		AuthorUserID: &r.User,
		Delivered:    true,
	})
	require.NoError(t, err)

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, writerRun))

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	require.Len(t, executions, 1)
	require.NotNil(t, executions[0].RunID)
	run, err := models.FindUnscopedCanvasRun(db, *executions[0].RunID)
	require.NoError(t, err)
	assert.Equal(t, canvas.ID, run.WorkflowID)

	var stored models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&stored).Error)
	var updated taskChatCard
	require.NoError(t, json.Unmarshal(stored.Data, &updated))
	assert.Equal(t, models.TaskChatActionRunning, updated.State)
	assert.Equal(t, run.ID.String(), updated.RunID)
}

func TestResumeQueuedCardWaitsForTheUnrelatedBuildThatAlreadyStarted(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Build already started", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	stageID := uuid.New()
	stage := models.FactoryLineStage{ID: stageID, Key: "custom-" + stageID.String(), Name: "Build", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, canvas.SetColumnKey(db, stage.Key))
	var dispatch *models.FactoryWorkOrderLineDispatch
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, _, dispatchErr = line.Dispatch(tx, order)
		return dispatchErr
	}))
	var started *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var startErr error
		started, startErr = dispatch.StartStep(tx, order, 0)
		return startErr
	}))
	require.NotNil(t, started.Run)
	buildRun, err := models.FindUnscopedCanvasRun(db, started.Run.ID)
	require.NoError(t, err)
	require.Equal(t, canvas.ID, buildRun.WorkflowID)
	require.NotEqual(t, models.CanvasRunStateFinished, buildRun.State)
	var before []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&before).Error)
	require.NotEmpty(t, before)

	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	writerRun := uuid.New()
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	effects := preview.SideEffects
	effects.CancelsRunIDs = append(effects.CancelsRunIDs, writerRun.String())
	card := taskChatCard{
		State: models.TaskChatActionQueued, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(), RunID: writerRun.String(),
		ActingUserID: r.User.String(), SideEffects: effects,
		Fingerprint: models.TaskChatSideEffectFingerprint(models.TaskChatSideEffects{}),
	}
	card.Fingerprint = models.TaskChatSideEffectFingerprint(effectsWithoutWriter(effects, writerRun.String()))
	encoded, err := json.Marshal(card)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "Queued", Data: datatypes.JSON(encoded), AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	active, err := order.TaskChatAutomationActive(db, canvas.ID)
	require.NoError(t, err)
	require.True(t, active, "the build step must already be active")

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, writerRun))

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	require.Len(t, executions, len(before))
	var stored models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).First(&stored).Error)
	var updated taskChatCard
	require.NoError(t, json.Unmarshal(stored.Data, &updated))
	assert.Equal(t, models.TaskChatActionQueued, updated.State)
	ids := []string{started.Run.ID.String()}
	for _, execution := range before {
		if execution.RunID != nil {
			ids = append(ids, execution.RunID.String())
		}
	}
	assert.Contains(t, ids, updated.RunID)
}

func TestFailedQueuedWriterRequestCanBeReused(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Writer did not start", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err = factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	origin := uuid.New()
	_, created, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "r1", PayloadHash: models.TaskChatRunRequestHash(canvas.ID.String(), "Keep the writer", "", models.TaskChatActionIntentExplicit),
		AutomationID: canvas.ID.String(), CanvasID: &canvas.ID, Instructions: "Keep the writer",
		OriginMessageID: &origin, ActingUserID: &r.User, Status: models.TaskChatActionQueued,
	})
	require.NoError(t, err)
	require.True(t, created)
	writerRun := uuid.New()
	card := taskChatCard{
		State: models.TaskChatActionQueued, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(), RunID: writerRun.String(),
		ActingUserID: r.User.String(), RequestID: "r1", Instructions: "Keep the writer",
		Intent: models.TaskChatActionIntentExplicit, OriginMessageID: origin.String(),
	}
	encoded, err := json.Marshal(card)
	require.NoError(t, err)
	message, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageAction, Text: "Queued", Data: datatypes.JSON(encoded), AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	require.NoError(t, linkTaskChatActionMessage(db, chat, "r1", message.ID))

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{}, db, writerRun))
	var request models.TaskChatRunRequest
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	assert.Equal(t, models.TaskChatActionFailed, request.Status)

	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, factory, order, RunnerTaskChatStart{
		Automation: canvas.ID.String(), Instructions: "Start after the failure", RequestID: "r1",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("request_id = ?", "r1").First(&request).Error)
	assert.Equal(t, "Start after the failure", request.Instructions)
	require.NotNil(t, request.RunID)
}

func TestResumeQueuedTaskChatCardRefusesAClosedTask(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Closed task", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, db.Model(order).Update("state", models.FactoryWorkOrderStateClosed).Error)
	writerRun := uuid.New()
	queueTaskChatCard(t, db, order, r.User, writerRun)

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, writerRun))
	var notices []models.TaskChatMessage
	require.NoError(t, db.Where("kind = ?", models.TaskChatMessageNotice).Find(&notices).Error)
	require.NotEmpty(t, notices)
	assert.Equal(t, "The queued action did not start.", notices[0].Text)
	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, writerRun))
	require.NoError(t, db.Where("kind = ?", models.TaskChatMessageNotice).Find(&notices).Error)
	assert.Len(t, notices, 1)
	var stored models.TaskChatMessage
	require.NoError(t, db.Where("kind = ?", models.TaskChatMessageAction).First(&stored).Error)
	assert.Contains(t, string(stored.Data), `"state": "failed"`)

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	assert.Empty(t, executions)
}

func TestResumeQueuedTaskChatCardRefusesWithoutPermission(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "No permission", "", &r.User, nil, nil)
	require.NoError(t, err)
	writerRun := uuid.New()
	queueTaskChatCard(t, db, order, r.User, writerRun)

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{}, db, writerRun))
	var notices []models.TaskChatMessage
	require.NoError(t, db.Where("kind = ?", models.TaskChatMessageNotice).Find(&notices).Error)
	require.NotEmpty(t, notices)
	assert.Equal(t, "The queued action did not start.", notices[0].Text)

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	assert.Empty(t, executions)
}

func TestResumeQueuedTaskChatCardRefusesWithoutAPlan(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "No plan", "", &r.User, nil, nil)
	require.NoError(t, err)
	writerRun := uuid.New()
	queueTaskChatCard(t, db, order, r.User, writerRun)

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{AuthService: r.AuthService}, db, writerRun))
	var notices []models.TaskChatMessage
	require.NoError(t, db.Where("kind = ?", models.TaskChatMessageNotice).Find(&notices).Error)
	require.NotEmpty(t, notices)
	assert.Equal(t, "The queued action did not start.", notices[0].Text)

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	assert.Empty(t, executions)
}

func TestFactoryErrorToStatusMapsTaskChatAndLockErrors(t *testing.T) {
	err := factoryErrorToStatus(models.ErrTaskChatChoiceRequired, "internal")
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	err = factoryErrorToStatus(models.ErrTaskChatActionExpired, "internal")
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	err = factoryErrorToStatus(&pgconn.PgError{Code: "40P01", Message: "deadlock detected"}, "internal")
	assert.Equal(t, codes.Aborted, grpcerrors.Code(err))
	_, message, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, "The task is busy. Try again.", message)
}

func TestAssistantDidNotStartAsksForOneOwner(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	order, err := reloaded.CreateWorkOrder(db, "No owner", "", &r.User, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, "The assistant did not start. Assign one owner to this task.", assistantDidNotStartReason(db, reloaded, order))
}

func TestResumeEffectsMatchIgnoresTheWriterAndReproposesAnotherRun(t *testing.T) {
	writer := uuid.New().String()
	other := uuid.New().String()
	stored := models.TaskChatSideEffects{CancelsRunIDs: []string{writer}, FromStage: "build", FromStageName: "Build"}
	card := taskChatCard{Fingerprint: models.TaskChatSideEffectFingerprint(effectsWithoutWriter(stored, writer)), SideEffects: stored}
	assert.True(t, resumeEffectsMatch(card, models.TaskChatSideEffects{CancelsRunIDs: []string{writer}, FromStage: "review"}, writer))
	assert.False(t, resumeEffectsMatch(card, models.TaskChatSideEffects{CancelsRunIDs: []string{writer, other}}, writer))
	card.Fingerprint = ""
	assert.False(t, resumeEffectsMatch(card, stored, writer))
}

func queueTaskChatCard(t *testing.T, db *gorm.DB, order *models.FactoryWorkOrder, user, writerRun uuid.UUID) {
	t.Helper()
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	card := taskChatCard{
		State:        models.TaskChatActionQueued,
		Type:         models.TaskChatActionStartAutomation,
		Automation:   uuid.New().String(),
		ActingUserID: user.String(),
		RunID:        writerRun.String(),
	}
	encoded, err := json.Marshal(card)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind:         models.TaskChatMessageAction,
		Text:         "Queued",
		Data:         datatypes.JSON(encoded),
		AuthorUserID: &user,
		Delivered:    true,
	})
	require.NoError(t, err)
}
