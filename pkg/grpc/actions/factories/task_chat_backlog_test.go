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
	factorycomp "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestPlanningOnADraftLeavesStartFree(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order, line, planning := planningChatLine(t, r)

	body, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "start-planning",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	assert.Equal(t, "accepted", body["status"])
	_, err = order.FindActiveLineDispatch(db)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	_, started, err := DispatchWorkOrderOnLine(db, factory, order.ID, line, &r.User, 0, false, "", "")
	require.NoError(t, err)
	require.NotNil(t, started)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, started.State)
}

func TestPlanningCancelsAnOpenTraversal(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order, line, planning := planningChatLine(t, r)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := line.Dispatch(tx, order)
		return err
	}))

	body, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "plan-again",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	assert.Equal(t, "accepted", body["status"])

	stored, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, stored.State)
	dispatch, err := stored.LatestLineDispatch(db)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, dispatch.State)
	assert.Equal(t, models.CanvasRunResultCancelled, dispatch.Result)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
}

func TestSecondPlanningStartAsksBeforeItPlacesAnotherRun(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	_, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "plan-1",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)

	body, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan again", RequestID: "plan-2",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	assert.Equal(t, "proposed", body["status"])
	assert.Contains(t, body["choices"], "stop_and_start")
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
}

func TestConfirmSeesAWriterThatStartedAfterTheCard(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Writer arrives late")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(),
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/77"})
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: writer.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionProposed, stored.State)
	assert.Equal(t, []string{"queue", "stop_and_start", "cancel"}, stored.Choices)
	var executions int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("work_order_id = ?", order.ID).Count(&executions).Error)
	assert.Zero(t, executions)
}

func TestStopKeepsTheFirstHeldAnswer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Stop during the survey")
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{
		{Prompt: "First?", Options: []models.TaskChatQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Prompt: "Second?", Options: []models.TaskChatQuestionOption{{Label: "C"}}},
	})
	require.NoError(t, err)
	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "A",
	})
	require.NoError(t, err)
	_, err = StopTaskChatAssistant(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.StopTaskChatAssistantRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)

	var answer models.TaskChatMessage
	require.NoError(t, db.Where("source_message_id = ? AND kind = ?", message.ID, models.TaskChatMessageAnswer).First(&answer).Error)
	assert.False(t, answer.Delivered)
	assert.Contains(t, string(answer.Data), `"hold"`)
}

func TestClosingTheTaskDeliversTheHeldAnswer(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "Close the survey")
	message, err := AskTaskChatUser(db, order, uuid.New(), "Assistant", []models.TaskChatQuestionInput{
		{Prompt: "First?", Options: []models.TaskChatQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Prompt: "Second?", Options: []models.TaskChatQuestionOption{{Label: "C"}}},
	})
	require.NoError(t, err)
	_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Option: "A",
	})
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateOpen, Actor: &r.User,
	})
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultCompleted, Actor: &r.User,
	})
	require.NoError(t, err)

	var answer models.TaskChatMessage
	require.NoError(t, db.Where("source_message_id = ? AND kind = ?", message.ID, models.TaskChatMessageAnswer).First(&answer).Error)
	assert.True(t, answer.Delivered)
	require.NoError(t, RetryIdleTaskChatWakes(t.Context(), taskChatDeps(r), db))
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Nil(t, chat.CanvasRunID)
}

func TestNewTurnReusesARequestID(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	_, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "start-planning",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed,
	}).Error)

	_, _, err = StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Revise the plan", RequestID: "start-planning",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Count(&runs).Error)
	assert.Equal(t, int64(2), runs)
}

func planningChatLine(t *testing.T, r *support.ResourceRegistry) (*models.Factory, *models.FactoryWorkOrder, *models.FactoryLine, *models.Canvas) {
	t.Helper()
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("assistant", []byte(`{"confirm":"explicit_only"}`)).Error)
	factory, err = models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Plan in the chat", "", &r.User, nil, nil)
	require.NoError(t, err)
	implement, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	planning, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{
			NodeID: "on-task", Type: models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName}}),
		},
		{NodeID: "run", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}})},
	}, []models.Edge{{SourceID: "on-task", TargetID: "run", Channel: "default"}})
	require.NoError(t, db.Model(planning).Updates(map[string]any{
		"name": "Planning", "factory_id": factory.ID, "column_key": models.CanvasColumnKeyBacklog,
	}).Error)
	return factory, order, line, planning
}
