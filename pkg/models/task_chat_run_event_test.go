package models_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCaptureFactoryEventContextRecordsTheStartedRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Planning run", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "on-task", Name: "On task", Type: models.NodeTypeTrigger,
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	require.NoError(t, canvas.SetColumnKey(db, "implement"))
	root := support.EmitCanvasEventForNode(t, canvas.ID, "on-task", "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, root)
	require.NoError(t, err)

	err = run.CaptureFactoryEventContext(db, models.NewJSONValue(map[string]any{
		"type": "manual.run",
		"data": map[string]any{"workOrder": map[string]any{"id": order.ID.String()}},
	}))
	require.NoError(t, err)
	require.NoError(t, run.CaptureFactoryEventContext(db, models.NewJSONValue(map[string]any{
		"type": "manual.run",
		"data": map[string]any{"workOrder": map[string]any{"id": order.ID.String()}},
	})))

	var messages []models.TaskChatMessage
	require.NoError(t, db.Where("author_run_id = ? AND kind = ?", run.ID, models.TaskChatMessageRunEvent).Find(&messages).Error)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0].Text, "started")
	assert.Contains(t, string(messages[0].Data), run.WorkflowID.String())
	assert.Contains(t, string(messages[0].Data), "is in progress")
}

func TestLinkRunRecordsTheStartedChatEvent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Pull request run", "", &r.User, nil, nil)
	require.NoError(t, err)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/9"})
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "merge", Name: "Merge", Type: models.NodeTypeTrigger,
	}}, nil)
	root := support.EmitCanvasEventForNode(t, canvas.ID, "merge", "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, root)
	require.NoError(t, err)

	require.NoError(t, pullRequest.LinkRun(db, run.ID, "Update the pull request"))
	require.NoError(t, pullRequest.LinkRun(db, run.ID, "Update the pull request"))

	var messages []models.TaskChatMessage
	require.NoError(t, db.Where("author_run_id = ? AND kind = ?", run.ID, models.TaskChatMessageRunEvent).Find(&messages).Error)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0].Text, "started")
}
