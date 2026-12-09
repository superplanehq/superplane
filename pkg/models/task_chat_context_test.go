package models_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestBuildTaskChatTurnContextNamesTheCurrentMessage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Explain the failure", "The build failed.", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	older, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Earlier note", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	current, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Look at the latest run", AuthorUserID: &r.User, Delivered: true,
	})
	require.NoError(t, err)
	chat.WaitState = models.TaskChatWaitResolved
	chat.WaitMessageID = &current.ID

	text, err := models.BuildTaskChatTurnContext(db, order, chat)
	require.NoError(t, err)
	assert.Contains(t, text, "User "+older.ID.String()+": Earlier note")
	assert.NotContains(t, text, "User "+older.ID.String()+" current")
	assert.Contains(t, text, "User "+current.ID.String()+" current: Look at the latest run")
	assert.Contains(t, text, "Use origin_message_id "+current.ID.String())
	assert.Contains(t, text, "Attachments:")
	assert.Contains(t, text, "Artifacts:")
	assert.Contains(t, text, "Checks:")
	assert.Contains(t, text, "Pull requests:")
	assert.Contains(t, text, "Runs:")
	assert.Contains(t, text, "The build failed.")
}

func TestBuildTaskChatTurnContextWarnsWhenTheOriginIsANotice(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Notice turn", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	notice, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageNotice, Text: "Planning finished.", Delivered: true,
	})
	require.NoError(t, err)
	chat.WaitState = models.TaskChatWaitResolved
	chat.WaitMessageID = &notice.ID

	text, err := models.BuildTaskChatTurnContext(db, order, chat)
	require.NoError(t, err)
	assert.Contains(t, text, "This turn was caused by a notice. Do not start, stop, or move.")
}

func TestBuildTaskChatTurnContextIncludesTheTaskSnapshot(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Refund retries", "", &r.User, nil, nil)
	require.NoError(t, err)
	branch := "fix-refunds"
	require.NoError(t, db.Model(order).Update("default_branch", branch).Error)
	order.DefaultBranch = &branch
	body := "Plan start " + strings.Repeat("a", models.TaskChatArtifactBodyLimit)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown,
		Key:  "spec:refunds",
		Data: map[string]any{"body": body},
	})
	require.NoError(t, err)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: "https://github.com/acme/app/pull/9",
	})
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageQuestion, Text: "Which owner?",
		Data: datatypes.JSON([]byte(`{"state":"open"}`)), Delivered: true,
	})
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageDecision, Text: "Keep the helper.",
		Data: datatypes.JSON([]byte(`{"state":"pinned"}`)), Delivered: true,
	})
	require.NoError(t, err)

	text, err := models.BuildTaskChatTurnContext(db, order, chat)
	require.NoError(t, err)
	assert.Contains(t, text, "spec:refunds version 1")
	assert.Contains(t, text, "Plan start")
	assert.Contains(t, text, "truncated")
	assert.NotContains(t, text, body)
	assert.Contains(t, text, pullRequest.URL)
	assert.Contains(t, text, "branch fix-refunds")
	assert.Contains(t, text, "Open runs: none")
	assert.Contains(t, text, "Open questions:\n- Which owner?")
	assert.Contains(t, text, "Pinned decisions:\n- Keep the helper.")
}

func TestTaskChatDispatchInstructionsLeaveTheAutomationUnchanged(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Do not edit the automation", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "agent", Name: "Agent", Type: models.NodeTypeComponent,
		Configuration: datatypes.NewJSONType(map[string]any{"prompt": "Saved prompt"}),
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-same", PayloadHash: "hash", Status: "accepted", Instructions: "Use the refund copy.",
	})
	require.NoError(t, err)
	runID := uuid.New()
	require.NoError(t, request.BindRun(db, runID, "accepted", nil))
	again, created, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-same", PayloadHash: "hash", Status: "accepted", Instructions: "Use the refund copy.",
	})
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, request.ID, again.ID)

	text, err := models.TaskChatDispatchInstructions(db, runID)
	require.NoError(t, err)
	assert.Contains(t, text, "Use the refund copy.")

	var node models.CanvasNode
	require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvas.ID, "agent").First(&node).Error)
	assert.Equal(t, "Saved prompt", node.Configuration.Data()["prompt"])
}

func TestTaskChatDispatchInstructionsIncludeARevisionWithoutInstructions(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Update the branch", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "req-revision", PayloadHash: "hash", Status: "accepted",
		Revision: datatypes.JSON([]byte(`{"branch":"fix-refunds"}`)),
	})
	require.NoError(t, err)
	runID := uuid.New()
	require.NoError(t, request.BindRun(db, runID, "accepted", nil))

	text, err := models.TaskChatDispatchInstructions(db, runID)
	require.NoError(t, err)
	assert.Contains(t, text, "Branch: fix-refunds")
	assert.NotContains(t, text, "{")

	_, _, err = models.NormalizeTaskChatRevision(db, order, datatypes.JSON([]byte(`{"pull_request":"https://github.com/acme/app/pull/4"}`)))
	assert.ErrorIs(t, err, models.ErrTaskChatRevision)
	_, _, err = models.NormalizeTaskChatRevision(db, order, datatypes.JSON([]byte(`{"note":"paste"}`)))
	assert.ErrorIs(t, err, models.ErrTaskChatRevision)
}

func TestSavedPlanningPromptGetsFiniteInstructionsAtDispatch(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "refine", Name: "Refine Task", Type: models.NodeTypeComponent,
		Configuration: datatypes.NewJSONType(map[string]any{
			"steps": []any{map[string]any{"name": "Refine Task", "prompt": "Review and score this task\n\n{{ root().data.workOrder }}"}},
		}),
	}}, nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{
		"name": "Planning", "factory_id": factory.ID, "column_key": models.CanvasColumnKeyBacklog,
	}).Error)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	nodes := version.Nodes
	require.NotEmpty(t, nodes)
	nodes[0].Configuration = map[string]any{
		"steps": []any{map[string]any{"name": "Refine Task", "prompt": "Review and score this task\n\n{{ root().data.workOrder }}"}},
	}
	require.NoError(t, db.Model(version).Update("nodes", datatypes.NewJSONSlice(nodes)).Error)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "refine", models.CanvasRunStateStarted, "")
	require.NoError(t, err)

	text, err := models.TaskChatDispatchInstructions(db, run.ID)
	require.NoError(t, err)
	assert.Contains(t, text, "Call get_task")
	assert.Contains(t, text, "ask_user")
	assert.NotContains(t, text, "{{ root().data.workOrder }}")

	nodes[0].Configuration = map[string]any{"prompt": "Use my own planning prompt."}
	require.NoError(t, db.Model(version).Update("nodes", datatypes.NewJSONSlice(nodes)).Error)
	edited, err := models.TaskChatDispatchInstructions(db, run.ID)
	require.NoError(t, err)
	assert.NotContains(t, edited, "Call get_task")
}
