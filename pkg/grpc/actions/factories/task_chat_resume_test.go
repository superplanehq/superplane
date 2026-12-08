package factories

import (
	"encoding/json"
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

func TestResumeQueuedTaskChatCardStartsTheAutomation(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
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
	assert.Contains(t, notices[0].Text, "actions are disabled")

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
	assert.Contains(t, notices[0].Text, "You cannot do that on this task.")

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
	assert.Contains(t, notices[0].Text, "Subscribe to a plan")

	var executions []models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).Find(&executions).Error)
	assert.Empty(t, executions)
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
