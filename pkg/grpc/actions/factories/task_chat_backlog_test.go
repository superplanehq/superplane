package factories

import (
	"testing"
	"time"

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
	support.EnableTaskChat(t, r)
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

	// The built-in Planning run is linked before the runner starts.
	backlog, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: models.FactoryAppBacklogTriggerID, Type: models.NodeTypeTrigger,
		Ref:      datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: factorycomp.OnWorkOrderTriggerName}}),
		Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 4)),
	}, {NodeID: "refine-task", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, backlog.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, factory.AttachPlanningRun(db, models.AttachAnalysisSessionParams{CanvasID: backlog.ID, CanvasRunID: run.ID, WorkOrderID: order.ID}))
	event := support.EmitCanvasEventForNode(t, backlog.ID, "refine-task", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, backlog.ID, "refine-task", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Updates(map[string]any{"run_id": run.ID, "state": models.CanvasNodeExecutionStateStarted}).Error)
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("planning")
	require.NoError(t, fleet.Create(db))
	task := &models.RunnerTask{ID: uuid.New(), OrganizationID: r.Organization.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateRunning,
		QueuedAt: time.Now(), PayloadCiphertext: []byte("encrypted")}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, backlog.ID, "refine-task", execution.ID, "task_id", task.ID.String()))

	_, started, err := DispatchWorkOrderOnLine(db, factory, order.ID, line, &r.User, 0, false, models.FactoryLineStartOptions{})
	require.NoError(t, err)
	require.NotNil(t, started)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, started.State)
	run, err = models.FindUnscopedCanvasRun(db, run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateCancelling, run.State)
	task, err = models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.NotNil(t, task.CancelRequestedAt)
}

func TestChatStartsTheSelectedImplementColumnAutomation(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, _, _ := planningChatLine(t, r)
	repo, branch := "acme/app", "main"
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repo, DefaultBranch: &branch, VCSIntegrationID: &integrationID}))
	ctx := taskChatUserContext(t, r)
	deps := taskChatDeps(r)
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyImplement, Name: "Inspect task",
		Settings: &pb.FactoryCustomAutomation_Settings{
			StartMode: pb.FactoryCustomAutomation_START_MODE_AUTOMATIC,
			Agent:     &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
			Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_PROMPT, Prompt: "Read the task"}},
		},
	})
	require.NoError(t, err)
	canvasID := created.GetCustomAutomation().GetAutomation().GetId()
	views, err := ListTaskChatAutomations(db, factory, order)
	require.NoError(t, err)
	canRun := false
	for _, view := range views {
		canRun = canRun || (view.CanvasID == canvasID && view.CanRun)
	}
	require.True(t, canRun)
	var result map[string]any
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		result, _, err = StartTaskChatAutomationFromRunner(ctx, deps, tx, factory, order, RunnerTaskChatStart{
			CanvasID: uuid.MustParse(canvasID), RequestID: "inspect", OriginID: uuid.New(), Actor: r.User, Intent: models.TaskChatActionIntentExplicit,
		})
		return err
	}))
	require.Equal(t, "accepted", result["status"])
	run, err := models.FindUnscopedCanvasRun(db, uuid.MustParse(result["run_id"].(string)))
	require.NoError(t, err)
	assert.Equal(t, canvasID, run.WorkflowID.String())
}

func TestPlanningCancelsAnOpenTraversal(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, line, planning := planningChatLine(t, r)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := line.Dispatch(tx, order)
		return err
	}))
	_, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateOpen, Actor: &r.User,
	})
	require.NoError(t, err)
	var step models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", order.ID).First(&step).Error)
	require.NotNil(t, step.RunID)

	body, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "plan-again",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	require.Equal(t, "proposed", body["status"], "the start cancels the open step")
	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: body["card_id"].(string),
	})
	require.NoError(t, err)

	stored, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, stored.State)
	dispatch, err := stored.LatestLineDispatch(db)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, dispatch.State)
	assert.Equal(t, models.CanvasRunResultCancelled, dispatch.Result)
	assert.Equal(t, models.CanvasColumnKeyBacklog, dispatch.CurrentStageKey)
	var stepRun models.CanvasRun
	require.NoError(t, db.First(&stepRun, "id = ?", *step.RunID).Error)
	assert.Equal(t, models.CanvasRunStateCancelling, stepRun.State)
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Count(&runs).Error)
	assert.Equal(t, int64(1), runs)
}

func TestStopAndStartCancelsTheFirstPlanningRun(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	_, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "plan-1",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	var first models.CanvasRun
	require.NoError(t, db.Where("workflow_id = ?", planning.ID).First(&first).Error)
	body, _, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan again", RequestID: "plan-2",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	assert.Equal(t, "proposed", body["status"])

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: body["card_id"].(string), Choice: "stop_and_start",
	})
	require.NoError(t, err)
	require.NoError(t, db.First(&first, "id = ?", first.ID).Error)
	assert.Equal(t, models.CanvasRunStateCancelling, first.State)
	var open int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ? AND state NOT IN ?", planning.ID, []string{models.CanvasRunStateFinished, models.CanvasRunStateCancelling}).Count(&open).Error)
	assert.Equal(t, int64(1), open)
}

func TestSecondPlanningStartAsksBeforeItPlacesAnotherRun(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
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

func TestConfirmPlanningLeavesTheWriterRunning(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	implement, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Writer", "start")
	preview, err := order.PreviewTaskChatStart(db, planning.ID)
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: planning.ID.String(), CanvasID: planning.ID.String(),
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/80"})
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, implement.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: writer.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(),
	})
	require.NoError(t, err)
	require.NoError(t, db.First(&writer, "id = ?", writer.ID).Error)
	assert.Equal(t, models.CanvasRunStateStarted, writer.State)
	var planningRuns int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Count(&planningRuns).Error)
	assert.Equal(t, int64(1), planningRuns)
}

func TestSameAutomationCardDoesNotPlaceASecondWriter(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := taskChatFactoryOrder(t, r, "One writer")
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	_, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: entry,
	}})
	require.NoError(t, err)
	preview, err := order.PreviewTaskChatStart(db, canvas.ID)
	require.NoError(t, err)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/81"})
	require.NoError(t, err)
	writer, err := models.CreateCanvasRunInTransaction(db, canvas.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: writer.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)
	message := storeProposedCard(t, db, order, r.User, taskChatCard{
		State: models.TaskChatActionProposed, Type: models.TaskChatActionStartAutomation,
		Automation: canvas.ID.String(), CanvasID: canvas.ID.String(),
		Choices:     []string{"stop_and_start", "cancel"},
		Fingerprint: models.TaskChatSideEffectFingerprint(preview.SideEffects),
	})

	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Choice: "stop_and_start",
	})
	require.NoError(t, err)
	stored := reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionProposed, stored.State)
	assert.Contains(t, stored.Choices, "queue")
	require.NoError(t, db.First(&writer, "id = ?", writer.ID).Error)
	assert.Equal(t, models.CanvasRunStateStarted, writer.State)
	var executions int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("work_order_id = ?", order.ID).Count(&executions).Error)
	assert.Zero(t, executions)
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
	assert.Equal(t, writer.ID.String(), stored.RunID)
	require.NoError(t, db.Model(writer).Update("state", models.CanvasRunStateFinished).Error)
	activity, err := models.FindPullRequestActivityByRunID(db, writer.ID)
	require.NoError(t, err)
	require.NoError(t, activity.Finalize(db, writer))
	replacement, err := models.CreateCanvasRunInTransaction(db, canvas.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID: replacement.ID, Access: models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)
	_, err = ConfirmTaskChatAction(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.ConfirmTaskChatActionRequest{
		FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: message.ID.String(), Choice: "stop_and_start",
	})
	require.NoError(t, err)
	stored = reloadCard(t, db, message.ID)
	assert.Equal(t, models.TaskChatActionProposed, stored.State)
	assert.Equal(t, replacement.ID.String(), stored.RunID)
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
	support.EnableTaskChat(t, r)
	db := database.DB(t.Context())
	factory, order, _, planning := planningChatLine(t, r)
	pull, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/9"})
	require.NoError(t, err)
	firstBody, firstEffects, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Write the plan", RequestID: "start-planning",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
		Revision: datatypes.JSON([]byte(`{"pull_request":"` + pull.URL + `"}`)),
	})
	require.NoError(t, err)
	require.NotNil(t, firstEffects)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", planning.ID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed,
	}).Error)

	body, effects, err := StartTaskChatAutomationFromRunner(t.Context(), taskChatDeps(r), db, factory, order, RunnerTaskChatStart{
		Automation: planning.ID.String(), Instructions: "Revise the plan", RequestID: "start-planning",
		Intent: models.TaskChatActionIntentExplicit, OriginID: uuid.New(), Actor: r.User,
	})
	require.NoError(t, err)
	require.NotNil(t, effects)
	assert.NotEqual(t, firstBody["card_id"], body["card_id"])
	var runs []models.CanvasRun
	require.NoError(t, db.Where("workflow_id = ?", planning.ID).Order("created_at ASC").Find(&runs).Error)
	require.Len(t, runs, 2)
	text, err := models.TaskChatDispatchInstructions(db, runs[1].ID)
	require.NoError(t, err)
	assert.NotContains(t, text, pull.URL)
	assert.Contains(t, text, "Revise the plan")
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	var cards []models.TaskChatMessage
	require.NoError(t, db.Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageAction).Order("sequence ASC").Find(&cards).Error)
	require.Len(t, cards, 2)
	assert.Contains(t, string(cards[1].Data), runs[1].ID.String())
}

func TestArchivedTaskDoesNotWakeTheAssistant(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	_, order := taskChatFactoryOrder(t, r, "Archived discussion")
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	_, err = chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Still here", AuthorUserID: &r.User, Delivered: false,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(order).Updates(map[string]any{
		"state": models.FactoryWorkOrderStateClosed, "result": models.FactoryWorkOrderResultArchived,
	}).Error)

	ids, err := models.IdleTaskChatsWithPendingMessages(db, 50)
	require.NoError(t, err)
	assert.NotContains(t, ids, chat.ID)
	require.NoError(t, RetryIdleTaskChatWakes(t.Context(), taskChatDeps(r), db))
	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Nil(t, chat.CanvasRunID)
	var notices int64
	require.NoError(t, db.Model(&models.TaskChatMessage{}).Where("chat_id = ? AND kind = ?", chat.ID, models.TaskChatMessageNotice).Count(&notices).Error)
	assert.Zero(t, notices)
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

func TestPlanningAnswerStartsPlanningWithoutTheChatFeature(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	for _, finished := range []bool{true, false} {
		r := support.Setup(t)
		db := database.DB(t.Context())
		factory, order := taskChatFactoryOrder(t, r, "Clarify the plan")
		require.NoError(t, factory.UpdatePlanning(db, models.FactoryPlanning{Enabled: true, Confidence: true}))
		backlog, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: models.FactoryAppBacklogTriggerID, Type: models.NodeTypeTrigger,
			Ref:      datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName}}),
			Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 4)),
		}, {NodeID: "refine-task", Type: models.NodeTypeComponent}}, nil)
		require.NoError(t, db.Model(backlog).Update("factory_id", factory.ID).Error)
		asked, err := models.CreateCanvasRunInTransaction(db, backlog.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		require.NoError(t, order.RecordRefinementRun(db, asked.ID))
		question, err := AskTaskChatUser(db, order, asked.ID, "Planning", []models.TaskChatQuestionInput{{
			Prompt: "Which service?", Options: []models.TaskChatQuestionOption{{Label: "Payments"}, {Label: "Refunds"}},
		}})
		require.NoError(t, err)
		finish := func() {
			require.NoError(t, db.Model(asked).Updates(map[string]any{
				"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed,
			}).Error)
		}
		if finished {
			finish()
		}

		_, err = AnswerTaskChatQuestion(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.AnswerTaskChatQuestionRequest{
			FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), MessageId: question.ID.String(), Option: "Payments",
		})
		require.NoError(t, err)
		planningRuns := func() []models.CanvasRun {
			var runs []models.CanvasRun
			require.NoError(t, db.Where("workflow_id = ? AND id <> ?", backlog.ID, asked.ID).Find(&runs).Error)
			return runs
		}
		if !finished {
			require.Empty(t, planningRuns(), "the run that asked is still open")
			require.NoError(t, ResumePlanningForHeldInput(db, asked.ID))
			require.Empty(t, planningRuns())
			finish()
			require.NoError(t, ResumePlanningForHeldInput(db, asked.ID))
		}
		runs := planningRuns()
		require.Len(t, runs, 1)
		text, err := models.TaskChatDispatchInstructions(db, runs[0].ID)
		require.NoError(t, err)
		assert.Contains(t, text, "Which service?")
		assert.Contains(t, text, "Answer: Payments")
		chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
		require.NoError(t, err)
		assert.Equal(t, models.TaskChatStateIdle, chat.State, "the assistant does not start")
		var answer models.TaskChatMessage
		require.NoError(t, db.Where("source_message_id = ? AND kind = ?", question.ID, models.TaskChatMessageAnswer).First(&answer).Error)
		assert.True(t, answer.Delivered)
		require.NoError(t, ResumePlanningForHeldInput(db, asked.ID))
		assert.Len(t, planningRuns(), 1)
	}
}

func TestUserMessageStartsPlanningWithoutTheChatFeature(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	for _, finished := range []bool{true, false} {
		r := support.Setup(t)
		db := database.DB(t.Context())
		factory, order := taskChatFactoryOrder(t, r, "Change the plan")
		require.NoError(t, factory.UpdatePlanning(db, models.FactoryPlanning{Enabled: true, Confidence: true}))
		backlog, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: models.FactoryAppBacklogTriggerID, Type: models.NodeTypeTrigger,
			Ref:      datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName}}),
			Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 4)),
		}, {NodeID: "refine-task", Type: models.NodeTypeComponent}}, nil)
		require.NoError(t, db.Model(backlog).Update("factory_id", factory.ID).Error)
		first, err := models.CreateCanvasRunInTransaction(db, backlog.ID, models.FactoryAppBacklogTriggerID, models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		require.NoError(t, order.RecordRefinementRun(db, first.ID))
		finish := func() {
			require.NoError(t, db.Model(first).Updates(map[string]any{
				"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed,
			}).Error)
		}
		if finished {
			finish()
		}
		send := func(text string) {
			_, err := SendTaskChatMessage(taskChatUserContext(t, r), taskChatDeps(r), r.Organization.ID.String(), &pb.SendTaskChatMessageRequest{
				FactoryId: factory.ID.String(), WorkOrderId: order.ID.String(), Text: text,
			})
			require.NoError(t, err)
		}
		planningRuns := func() []models.CanvasRun {
			var runs []models.CanvasRun
			require.NoError(t, db.Where("workflow_id = ? AND id <> ?", backlog.ID, first.ID).Find(&runs).Error)
			return runs
		}
		send("Add retries.")
		if !finished {
			send("Keep the timeout.")
			require.Empty(t, planningRuns(), "the first Planning run is still open")
			require.NoError(t, ResumePlanningForHeldInput(db, first.ID))
			require.Empty(t, planningRuns())
			finish()
			require.NoError(t, ResumePlanningForHeldInput(db, first.ID))
		}
		runs := planningRuns()
		require.Len(t, runs, 1)
		text, err := models.TaskChatDispatchInstructions(db, runs[0].ID)
		require.NoError(t, err)
		assert.Contains(t, text, "Add retries.")
		if !finished {
			assert.Contains(t, text, "Keep the timeout.")
		}
		chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
		require.NoError(t, err)
		assert.Equal(t, models.TaskChatStateIdle, chat.State, "the assistant does not start")
		unread, err := chat.ListUnreadUserMessages(db)
		require.NoError(t, err)
		assert.Empty(t, unread)
		require.NoError(t, ResumePlanningForHeldInput(db, first.ID))
		assert.Len(t, planningRuns(), 1)
	}
}
