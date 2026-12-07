package factories

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestResumeQueuedTaskChatCardStartsTheAutomation(t *testing.T) {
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
	card := taskChatCard{
		State:        models.TaskChatActionQueued,
		Type:         models.TaskChatActionStartAutomation,
		Automation:   canvas.ID.String(),
		CanvasID:     canvas.ID.String(),
		RunID:        writerRun.String(),
		ActingUserID: r.User.String(),
		Fingerprint:  "queued",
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

	require.NoError(t, ResumeQueuedTaskChatCards(t.Context(), IntakeDependencies{}, db, writerRun))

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
