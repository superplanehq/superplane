package factories

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	testconsumer "github.com/superplanehq/superplane/test/consumer"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__FindPlanningSessionByWorkOrder__ReturnsAnalysisSession(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryPlanningSession{
		ID:               uuid.New(),
		OrganizationID:   r.Organization.ID,
		FactoryID:        factoryModel.ID,
		CreatedByUserID:  &r.User,
		Repository:       "acme/payments",
		Kind:             models.PlanningSessionKindTaskCreation,
		State:            models.PlanningSessionStateRunning,
		DraftWorkOrderID: &order.ID,
		HeartbeatAt:      now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error)

	_, err = FindPlanningSessionByWorkOrder(ctx, r.Organization.ID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId:   factoryModel.ID.String(),
		WorkOrderId: order.ID.String(),
	})
	require.Error(t, err)

	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "backlog", "start")
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	found, err := FindPlanningSessionByWorkOrder(ctx, r.Organization.ID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId:   factoryModel.ID.String(),
		WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NotNil(t, found.Session)
	assert.Equal(t, session.ID.String(), found.Session.Id)
	assert.Equal(t, order.ID.String(), found.Session.Draft.WorkOrderId)
	assert.Empty(t, found.Session.ExecutionId)

	event := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, intakeAnalysisNodeID, event.ID, event.ID)
	require.NoError(t, db.Model(execution).Update("run_id", run.ID).Error)

	found, err = FindPlanningSessionByWorkOrder(ctx, r.Organization.ID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId:   factoryModel.ID.String(),
		WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NotNil(t, found.Session)
	assert.Equal(t, execution.ID.String(), found.Session.ExecutionId)

	refinementExecution := support.CreateCanvasNodeExecution(t, canvas.ID, backlogRefinementNodeID, event.ID, event.ID)
	require.NoError(t, db.Model(refinementExecution).Update("run_id", run.ID).Error)

	found, err = FindPlanningSessionByWorkOrder(ctx, r.Organization.ID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId:   factoryModel.ID.String(),
		WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	require.NotNil(t, found.Session)
	assert.Equal(t, refinementExecution.ID.String(), found.Session.ExecutionId)
}

func TestWorkOrderConversationSurvivesPlanning(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Retry refunds", "", &r.User, nil, nil)
	require.NoError(t, err)
	orgID, factoryID := r.Organization.ID.String(), workspace.ID.String()
	request := &pb.GetWorkOrderConversationRequest{FactoryId: factoryID, OrderId: workspace.WorkOrderKey(order.Number), IncludeHistory: true}
	view, err := GetWorkOrderConversation(ctx, orgID, request)
	require.NoError(t, err)
	assert.Empty(t, view.GetPlanningSessionId())
	assert.Empty(t, view.GetHistory())
	assert.Nil(t, view.GetSurvey())
	_, err = GetWorkOrderConversation(ctx, orgID, &pb.GetWorkOrderConversationRequest{FactoryId: factoryID, OrderId: uuid.NewString()})
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))

	canvas := createOnWorkOrderCanvas(t, r, workspace.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := workspace.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository: "acme/payments", CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.RecordAgentMessage(db, "Choose a retry strategy."))
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{
		Questions: []models.PlanningSessionSurveyQuestion{{Prompt: "Which strategy?", Options: []string{"Current", "New"}}},
	}))
	view, err = GetWorkOrderConversation(ctx, orgID, request)
	require.NoError(t, err)
	surveyID := view.GetSurvey().GetId()
	require.NotEmpty(t, surveyID)
	assert.Equal(t, []string{"Current", "New"}, view.GetSurvey().GetQuestions()[0].GetOptions())

	_, err = AnswerPlanningSessionSurvey(ctx, orgID, &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: factoryID, SessionId: session.ID.String(), SurveyId: &surveyID, Text: "Which strategy? Current",
	})
	require.NoError(t, err)
	view, err = GetWorkOrderConversation(ctx, orgID, request)
	require.NoError(t, err)
	assert.Nil(t, view.GetSurvey())
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	comment, err := AddWorkOrderComment(ctx, orgID, &pb.AddWorkOrderCommentRequest{
		FactoryId: factoryID, OrderId: request.OrderId, Body: "Keep the current configuration.",
	})
	require.NoError(t, err)

	view, err = GetWorkOrderConversation(ctx, orgID, request)
	require.NoError(t, err)
	assert.Empty(t, view.GetPlanningSessionId())
	assert.Nil(t, view.GetSurvey())
	history := view.GetHistory()
	require.Len(t, history, 4)
	assert.Equal(t, "Choose a retry strategy.", history[0].GetText())
	assert.Equal(t, surveyID, history[1].GetSurvey().GetId())
	assert.Equal(t, "Which strategy? Current", history[2].GetText())
	assert.Equal(t, surveyID, history[2].GetInReplyToMessageId())
	assert.Equal(t, comment.GetComment().GetId(), history[3].GetId())
}

func Test__EndPlanningSession__OverridesPendingCompletionWithCancellation(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := run.RequestCompletion(tx, &r.User)
		return err
	}))

	response, err := EndPlanningSession(ctx, r.Organization.ID.String(), &pb.EndPlanningSessionRequest{
		FactoryId: factoryModel.ID.String(),
		SessionId: session.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, response.Session.State)

	updatedRun, err := models.FindCanvasRunInTransaction(db, canvas.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateCancelling, updatedRun.State)
	assert.Empty(t, updatedRun.Result)
}

func Test__SendPlanningSessionMessage__RestartsEndedAnalysis(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nStop double charges.\n", func(body string) string { return body }))
	require.NoError(t, session.SendUserMessage(db, "Use the current retry form.", uuid.Nil))
	require.NoError(t, session.BeginWait(db))
	_, err = session.ConsumeWait(db)
	require.NoError(t, err)
	require.NoError(t, session.RecordAgentMessage(db, "I updated the plan with the current form."))
	require.NoError(t, session.End(db))

	amqpURL, err := config.RabbitMQURL()
	require.NoError(t, err)
	consumer := testconsumer.NewForExchange(amqpURL, messages.EventsExchange, messages.EventCreatedRoutingKey)
	consumer.Start()
	defer consumer.Stop()

	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(),
		SessionId: session.ID.String(),
		Text:      "Keep the existing retry helper.",
	})
	require.NoError(t, err)
	assert.True(t, consumer.HasReceivedMessage(), "the restarted analysis must notify the event router")
	require.NotNil(t, sent.Session)
	assert.Equal(t, models.PlanningSessionStateRunning, sent.Session.State)
	require.Len(t, sent.Session.Messages, 3)
	assert.Equal(t, "Use the current retry form.", sent.Session.Messages[0].Text)
	assert.Equal(t, models.PlanningSessionMessageRoleUser, sent.Session.Messages[0].Role)
	assert.Equal(t, "I updated the plan with the current form.", sent.Session.Messages[1].Text)
	assert.Equal(t, models.PlanningSessionMessageRoleAgent, sent.Session.Messages[1].Role)
	assert.Equal(t, "Keep the existing retry helper.", sent.Session.Messages[2].Text)
	assert.Equal(t, models.PlanningSessionMessageRoleUser, sent.Session.Messages[2].Role)

	events, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, events[0].RunID.String(), sent.Session.CanvasRunId)
	payload, ok := events[0].Data.Data().(map[string]any)
	require.True(t, ok)
	assert.Equal(t, factory.OnWorkOrderPayloadType, payload["type"])
	queued, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(), SessionId: session.ID.String(), Text: "Also add a regression test.",
	})
	require.NoError(t, err)
	after, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)
	assert.Len(t, after, len(events), "a queued restart must not schedule another run")
	restarted, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		CanvasID: canvas.ID, CanvasRunID: events[0].RunID, WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, restarted.RecordAgentMessage(db, "I kept the retry helper."))
	view, err := DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, sent.MessageId, view.Session.Messages[len(view.Session.Messages)-1].GetInReplyToMessageId())
	require.NoError(t, restarted.BeginWait(db))
	turn, err := restarted.ConsumeWait(db)
	require.NoError(t, err)
	require.NotNil(t, turn.MessageID)
	assert.Equal(t, queued.MessageId, turn.MessageID.String())
}

func Test__SendPlanningSessionMessage__RestartsCancelledAnalysisRun(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.BeginWait(db))
	reserved, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(), SessionId: session.ID.String(), Text: "Keep the refund flow.",
	})
	require.NoError(t, err)
	queued, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(), SessionId: session.ID.String(), Text: "Keep the current retry form.",
	})
	require.NoError(t, err)
	require.NoError(t, finishCanvasRun(db, run, models.CanvasRunResultCancelled))
	require.Equal(t, models.PlanningSessionStateRunning, session.State)

	before, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)

	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(),
		SessionId: session.ID.String(),
		Text:      "Keep the existing retry helper.",
	})
	require.NoError(t, err)
	require.NotNil(t, sent.Session)
	assert.Equal(t, models.PlanningSessionStateRunning, sent.Session.State)
	require.GreaterOrEqual(t, len(sent.Session.Messages), 1)
	assert.Equal(t, "Keep the existing retry helper.", sent.Session.Messages[len(sent.Session.Messages)-1].Text)

	after, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)
	require.Greater(t, len(after), len(before))
	assert.Equal(t, after[0].RunID.String(), sent.Session.CanvasRunId)
	payload, ok := after[0].Data.Data().(map[string]any)
	require.True(t, ok)
	assert.Equal(t, factory.OnWorkOrderPayloadType, payload["type"])
	restarted, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		CanvasID: canvas.ID, CanvasRunID: after[0].RunID, WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	continuation, err := models.AnalysisContinuationText(db, restarted)
	require.NoError(t, err)
	assert.Contains(t, continuation, "Keep the refund flow.")
	assert.NotContains(t, continuation, "Keep the current retry form.")
	assert.NotContains(t, continuation, "Keep the existing retry helper.")

	// Send another message while the rewind is cancelling, before its runner starts.
	rewind, err := models.FindCanvasRunInTransaction(db, canvas.ID, after[0].RunID)
	require.NoError(t, err)
	require.NoError(t, rewind.MarkAsCancelling(db, &r.User))
	replacement, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(), SessionId: session.ID.String(), Text: "Keep the current retry limit.",
	})
	require.NoError(t, err)
	require.NotEqual(t, sent.Session.CanvasRunId, replacement.Session.CanvasRunId)
	restarted, err = factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		CanvasID: canvas.ID, CanvasRunID: uuid.MustParse(replacement.Session.CanvasRunId), WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, restarted.RecordAgentMessage(db, "I kept the refund flow."))
	view, err := DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: factoryModel.ID.String(), SessionId: session.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, reserved.MessageId, view.Session.Messages[len(view.Session.Messages)-1].GetInReplyToMessageId())
	for _, messageID := range []string{queued.MessageId, sent.MessageId, replacement.MessageId} {
		require.NoError(t, restarted.BeginWait(db))
		turn, err := restarted.ConsumeWait(db)
		require.NoError(t, err)
		require.NotNil(t, turn.MessageID)
		assert.Equal(t, messageID, turn.MessageID.String())
	}
}

func Test__SendPlanningSessionMessage__KeepsLiveAnalysisOnTheCurrentRun(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	before, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)

	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(),
		SessionId: session.ID.String(),
		Text:      "Keep the existing retry helper.",
	})
	require.NoError(t, err)
	require.NotNil(t, sent.Session)
	assert.Equal(t, run.ID.String(), sent.Session.CanvasRunId)

	after, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after))
}

func Test__SendPlanningSessionMessage__DeliversMessageDuringIdleWaitOnTheCurrentRun(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	require.NoError(t, session.BeginWait(db))
	before, err := models.ListCanvasEvents(db, *session.CanvasID, "start", 10, nil)
	require.NoError(t, err)

	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "Keep the existing retry helper.",
	})
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateRunning, sent.Session.State)
	assert.Equal(t, session.CanvasRunID.String(), sent.Session.CanvasRunId)
	assert.Equal(t, models.PlanningWaitResolved, sent.Session.WaitState)
	queued, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "Also add a regression test.",
	})
	require.NoError(t, err)
	_, err = session.ConsumeWait(db)
	require.NoError(t, err)
	continuation, err := models.AnalysisContinuationText(db, session)
	require.NoError(t, err)
	assert.NotContains(t, continuation, "Also add a regression test.")
	require.NoError(t, session.RecordAgentMessage(db, "I kept the retry helper."))
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{
		Questions: []models.PlanningSessionSurveyQuestion{{Prompt: "Which form?", Options: []string{"Current", "New"}}},
	}))
	request := &pb.DescribePlanningSessionRequest{FactoryId: session.FactoryID.String(), SessionId: session.ID.String()}
	view, err := DescribePlanningSession(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.Len(t, view.Session.Messages, 3)
	assert.Equal(t, queued.MessageId, view.Session.Messages[1].Id)
	assert.Equal(t, sent.MessageId, view.Session.Messages[2].GetInReplyToMessageId())
	assert.Equal(t, sent.MessageId, view.Session.GetSurvey().GetInReplyToMessageId())
	oldSurveyID := view.Session.GetSurvey().GetId()
	require.NoError(t, session.BeginWait(db))
	_, err = session.ConsumeWait(db)
	require.NoError(t, err)
	require.NoError(t, session.RecordAgentMessage(db, "I added the test."))
	view, err = DescribePlanningSession(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.Len(t, view.Session.Messages, 4)
	assert.Equal(t, queued.MessageId, view.Session.Messages[3].GetInReplyToMessageId())
	assert.Nil(t, view.Session.Survey)
	_, err = AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "Current", SurveyId: &oldSurveyID,
	})
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)

	after, err := models.ListCanvasEvents(db, *session.CanvasID, "start", 10, nil)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after))
}

func Test__SendPlanningSessionMessage__StartsNewRunAfterIdleWaitEndsTheTurn(t *testing.T) {
	t.Run("runner setup fails", func(t *testing.T) {
		assertAnalysisRewindAdvancesPastUnansweredTurn(t, models.RunnerTaskStateFailed, models.CanvasNodeExecutionResultFailed, models.CanvasRunResultFailed)
	})
	t.Run("follow-up fails but the runner exits successfully", func(t *testing.T) {
		assertAnalysisRewindAdvancesPastUnansweredTurn(t, models.RunnerTaskStateSucceeded, models.CanvasNodeExecutionResultPassed, models.CanvasRunResultPassed)
	})
}

func assertAnalysisRewindAdvancesPastUnansweredTurn(t *testing.T, taskState, executionResult, runResult string) {
	t.Helper()
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	require.NoError(t, session.RecordAgentMessage(db, "Which retry form should the task use?"))
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{
		Questions: []models.PlanningSessionSurveyQuestion{{Prompt: "Which form?", Options: []string{"Current", "New"}}},
	}))
	require.NoError(t, session.BeginWait(db))

	// The follow-up loop exits after the idle wait, so the runner task and
	// the canvas run pass. The run finalizer then closes the session.
	run, err := models.FindCanvasRunInTransaction(db, *session.CanvasID, *session.CanvasRunID)
	require.NoError(t, err)
	require.NoError(t, finishCanvasRun(db, run, models.CanvasRunResultPassed))
	require.NoError(t, models.EndPlanningSessionForFinishedRun(db, run.ID, models.CanvasRunResultPassed))
	ended, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningSessionStateEnded, ended.State)
	view, err := DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(),
	})
	require.NoError(t, err)
	require.NotNil(t, view.Session.Survey, "an ended runner does not close the draft survey")
	before, err := models.ListCanvasEvents(db, *session.CanvasID, "start", 10, nil)
	require.NoError(t, err)

	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "Use the current form.",
	})
	require.NoError(t, err)
	assert.Equal(t, session.ID.String(), sent.Session.Id)
	assert.Equal(t, models.PlanningSessionStateRunning, sent.Session.State)
	assert.Empty(t, sent.Session.WaitState)
	assert.Nil(t, sent.Session.Survey)
	require.Len(t, sent.Session.Messages, 2)
	assert.Equal(t, "Use the current form.", sent.Session.Messages[1].Text)

	after, err := models.ListCanvasEvents(db, *session.CanvasID, "start", 10, nil)
	require.NoError(t, err)
	require.Len(t, after, len(before)+1)
	assert.Equal(t, after[0].RunID.String(), sent.Session.CanvasRunId)

	// The runner stops without a reply to the user message.
	restart, err := models.FindCanvasRunInTransaction(db, *session.CanvasID, after[0].RunID)
	require.NoError(t, err)
	execution := support.CreateCanvasNodeExecution(t, *session.CanvasID, backlogRefinementNodeID, after[0].ID, after[0].ID)
	require.NoError(t, db.Model(execution).Updates(map[string]any{
		"run_id": restart.ID, "state": models.CanvasNodeExecutionStateFinished, "result": executionResult,
	}).Error)
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("planning")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendIntegrated,
		State: taskState, QueuedAt: now, StartedAt: &now, FinishedAt: &now,
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, *session.CanvasID, execution.NodeID, execution.ID, "task_id", task.ID.String()))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := finishCanvasRun(tx, restart, runResult); err != nil {
			return err
		}
		return models.EndPlanningSessionForFinishedRun(tx, restart.ID, runResult)
	}))
	retried, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "Try again with the corrected model.",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, retried.Session.CanvasRunId)
	assert.NotEqual(t, restart.ID.String(), retried.Session.CanvasRunId)
	events, err := models.ListCanvasEvents(db, *session.CanvasID, "start", 10, nil)
	require.NoError(t, err)
	require.Len(t, events, len(after)+1)
	assert.Equal(t, events[0].RunID.String(), retried.Session.CanvasRunId)

	resumed, err := models.FindPlanningSessionByRun(db, events[0].RunID)
	require.NoError(t, err)
	continuation, err := models.AnalysisContinuationText(db, resumed)
	require.NoError(t, err)
	assert.Contains(t, continuation, "Use the current form.")
	assert.Contains(t, continuation, "Try again with the corrected model.")
	require.NoError(t, resumed.RecordAgentMessage(db, "I used the current form."))
	view, err = DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, retried.MessageId, view.Session.Messages[len(view.Session.Messages)-1].GetInReplyToMessageId())
	// A turn with a recorded reply must not go back into the queue.
	resumedRun, err := models.FindCanvasRunInTransaction(db, *session.CanvasID, events[0].RunID)
	require.NoError(t, err)
	require.NoError(t, finishCanvasRun(db, resumedRun, models.CanvasRunResultPassed))
	require.NoError(t, models.EndPlanningSessionForFinishedRun(db, resumedRun.ID, models.CanvasRunResultPassed))
	checked, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "Check the result.",
	})
	require.NoError(t, err)
	next, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.NotNil(t, next.TurnMessageID)
	assert.Equal(t, checked.MessageId, next.TurnMessageID.String())
}

func TestPlanningSessionReportsPlanPublicationForThePublishingTurn(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	session := openAnalysisSession(t, r, db)
	request := &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "Write and publish the plan.",
	}
	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.NoError(t, session.BeginWait(db))
	_, err = session.ConsumeWait(db)
	require.NoError(t, err)
	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\nStop double charges.", func(body string) string { return body }))
	require.NoError(t, session.End(db))

	view, err := DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: request.FactoryId, SessionId: request.SessionId,
	})
	require.NoError(t, err)
	require.Len(t, view.Session.Messages, 2)
	publication := view.Session.Messages[1]
	assert.Equal(t, models.PlanningSessionMessageRolePlan, publication.GetRole())
	assert.Equal(t, sent.MessageId, publication.GetInReplyToMessageId())
}

func Test__SendPlanningSessionMessage__DoesNotRestartAfterTaskStarts(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.RecordAgentMessage(db, "Which retry form should the task use?"))
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{
		Questions: []models.PlanningSessionSurveyQuestion{{Prompt: "Which form?", Options: []string{"Current", "New"}}},
	}))
	surveyID := session.SurveyID.String()
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	view, err := FindPlanningSessionByWorkOrder(ctx, r.Organization.ID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId: session.FactoryID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	assert.Nil(t, view.Session.Survey)
	require.Len(t, view.Session.Messages, 1)

	_, err = SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryModel.ID.String(),
		SessionId: session.ID.String(),
		Text:      "Add refund retries",
	})
	require.Error(t, err)

	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, reloaded.State)

	_, err = order.Close(db, models.FactoryWorkOrderResultCompleted, &r.User)
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateDraft})
	require.NoError(t, err)
	view, err = FindPlanningSessionByWorkOrder(ctx, r.Organization.ID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId: session.FactoryID.String(), WorkOrderId: order.ID.String(),
	})
	require.NoError(t, err)
	assert.Nil(t, view.Session.GetSurvey())
	_, err = AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "Current", SurveyId: &surveyID,
	})
	require.ErrorContains(t, err, "survey is no longer open")
}

func Test__SendPlanningSessionMessage__StoresSenderUserID(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)

	sent, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "Use the current retry form.",
	})
	require.NoError(t, err)
	require.Len(t, sent.Session.Messages, 1)
	assert.Equal(t, r.User.String(), sent.Session.Messages[0].UserId)

	described, err := DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, described.Session.Messages, 1)
	assert.Equal(t, r.User.String(), described.Session.Messages[0].UserId)
}

func Test__DescribePlanningSession__SupportSessionDoesNotHeartbeat(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	staleHeartbeat := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, db.Model(session).Update("heartbeat_at", staleHeartbeat).Error)
	request := &pb.DescribePlanningSessionRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
	}

	supportCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(
		"x-user-id", r.User.String(),
		authentication.SupportSessionMetadataKey, "true",
	))
	_, err := DescribePlanningSession(supportCtx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.True(t, reloaded.HeartbeatAt.Equal(staleHeartbeat))

	userCtx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	_, err = DescribePlanningSession(userCtx, r.Organization.ID.String(), request)
	require.NoError(t, err)
	reloaded, err = models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.True(t, reloaded.HeartbeatAt.After(staleHeartbeat))
}

func Test__AnswerPlanningSessionSurvey__StoresSenderUserID(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)

	answered, err := AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "What is the priority? High",
	})
	require.NoError(t, err)
	require.Len(t, answered.Session.Messages, 1)
	assert.Equal(t, r.User.String(), answered.Session.Messages[0].UserId)
}

func Test__AnswerPlanningSessionSurvey__RejectsReplacedSurvey(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	survey := models.PlanningSessionSurvey{Questions: []models.PlanningSessionSurveyQuestion{{
		Prompt: "What is the priority?", Options: []string{"High", "Low"},
	}}}
	require.NoError(t, session.ProposeSurvey(db, survey))
	oldID := session.SurveyID.String()
	require.NoError(t, session.ProposeSurvey(db, survey))
	currentID := session.SurveyID.String()
	req := &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(),
		Text: "What is the priority? High", SurveyId: &oldID,
	}
	mux := runtime.NewServeMux()
	require.NoError(t, pb.RegisterFactoriesHandlerServer(ctx, mux, planningSurveyGateway{organizationID: r.Organization.ID.String(), userID: r.User.String()}))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+req.FactoryId+"/planning-sessions/"+req.SessionId+"/survey-answer",
		strings.NewReader(`{"text":"What is the priority? High","surveyId":"`+oldID+`"}`)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	rejected := httptest.NewRecorder()
	mux.ServeHTTP(rejected, request)
	require.Equal(t, http.StatusBadRequest, rejected.Code, rejected.Body.String())
	assert.Contains(t, rejected.Body.String(), "survey is no longer open")
	current, err := DescribePlanningSession(ctx, r.Organization.ID.String(), &pb.DescribePlanningSessionRequest{
		FactoryId: req.FactoryId, SessionId: req.SessionId,
	})
	require.NoError(t, err)
	assert.Equal(t, currentID, current.Session.GetSurvey().GetId())
	assert.Empty(t, current.Session.GetMessages())
	req.SurveyId = &currentID
	answered, err := AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), req)
	require.NoError(t, err)
	assert.Nil(t, answered.Session.GetSurvey())
	require.Len(t, answered.Session.GetMessages(), 1)
	_, err = AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), req)
	require.ErrorContains(t, err, "survey is no longer open")
}

func TestAnswerPlanningSessionSurveyKeepsSurveyWhenRestartCreatesNoRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	workspace, err := models.FindFactory(db, session.OrganizationID, session.FactoryID)
	require.NoError(t, err)
	subscription := true
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{Questions: []models.PlanningSessionSurveyQuestion{{
		Prompt: "What is the priority?", Options: []string{"High", "Low"},
	}}}))
	run, err := models.FindCanvasRunInTransaction(db, *session.CanvasID, *session.CanvasRunID)
	require.NoError(t, err)
	require.NoError(t, finishCanvasRun(db, run, models.CanvasRunResultPassed))
	require.NoError(t, models.EndPlanningSessionForFinishedRun(db, run.ID, models.CanvasRunResultPassed))
	surveyID := session.SurveyID.String()
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	orgID := r.Organization.ID.String()
	request := &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(), SessionId: session.ID.String(), Text: "High", SurveyId: &surveyID,
	}
	_, err = AnswerPlanningSessionSurvey(ctx, orgID, request)
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok, "expected a failed precondition, got %v", err)
	assert.Equal(t, codes.FailedPrecondition, code)
	view, err := DescribePlanningSession(ctx, orgID, &pb.DescribePlanningSessionRequest{
		FactoryId: request.FactoryId, SessionId: request.SessionId,
	})
	require.NoError(t, err)
	assert.Equal(t, surveyID, view.Session.GetSurvey().GetId())
	assert.Equal(t, session.CanvasRunID.String(), view.Session.CanvasRunId)
	assert.Equal(t, models.PlanningSessionStateEnded, view.Session.State)
	assert.Empty(t, view.Session.Messages)

	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("owner-bundle"),
	}).Error)
	require.NoError(t, planningSessionDraft(t, db, session).ReplaceAssignees(db, []uuid.UUID{r.User}))
	answered, err := AnswerPlanningSessionSurvey(ctx, orgID, request)
	require.NoError(t, err)
	assert.NotEqual(t, session.CanvasRunID.String(), answered.Session.CanvasRunId)
	assert.Nil(t, answered.Session.GetSurvey())
	require.Len(t, answered.Session.GetMessages(), 1)
	assert.Equal(t, request.Text, answered.Session.Messages[0].Text)
}

type planningSurveyGateway struct {
	pb.UnimplementedFactoriesServer
	organizationID string
	userID         string
}

func (g planningSurveyGateway) AnswerPlanningSessionSurvey(ctx context.Context, req *pb.AnswerPlanningSessionSurveyRequest) (*pb.AnswerPlanningSessionSurveyResponse, error) {
	response, err := AnswerPlanningSessionSurvey(authentication.SetUserIdInMetadata(ctx, g.userID), g.organizationID, req)
	if code, message, ok := grpcerrors.HandlerStatus(err); ok {
		return nil, status.Error(code, message)
	}
	return response, err
}

func TestPlanningDraftCanPublishAPlanAndStartWithCatalogModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	orgID, factoryID, orderID := r.Organization.ID.String(), session.FactoryID.String(), session.DraftWorkOrderID.String()
	artifactRequest := &pb.ListWorkOrderArtifactsRequest{FactoryId: factoryID, OrderId: orderID}
	artifacts, err := ListWorkOrderArtifacts(ctx, orgID, artifactRequest, true)
	require.NoError(t, err)
	require.Empty(t, artifacts.Artifacts)

	sent, err := SendPlanningSessionMessage(ctx, orgID, &pb.SendPlanningSessionMessageRequest{
		FactoryId: factoryID, SessionId: session.ID.String(), Text: "Write and publish the plan.",
	})
	require.NoError(t, err)
	require.Len(t, sent.Session.GetMessages(), 1)
	assert.Equal(t, sent.Session.Messages[0].Id, sent.MessageId)
	assert.NotEmpty(t, sent.MessageId)
	require.NoError(t, session.RecordAgentMessage(db, "What is the priority?"))
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{Questions: []models.PlanningSessionSurveyQuestion{{
		Prompt: "What is the priority?", Options: []string{"High", "Low"}, RecommendedOption: "High",
	}}}))
	read, err := FindPlanningSessionByWorkOrder(ctx, orgID, &pb.FindPlanningSessionByWorkOrderRequest{FactoryId: factoryID, WorkOrderId: orderID})
	require.NoError(t, err)
	require.Len(t, read.Session.GetMessages(), 2)
	assert.Equal(t, "agent", read.Session.Messages[1].Role)
	surveyID := read.Session.GetSurvey().GetId()
	require.NotEmpty(t, surveyID)
	answered, err := AnswerPlanningSessionSurvey(ctx, orgID, &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: factoryID, SessionId: session.ID.String(), Text: "What is the priority? High", SurveyId: &surveyID,
	})
	require.NoError(t, err)
	require.Nil(t, answered.Session.GetSurvey())
	const plan = "# Retry refunds\n\nPrevent duplicate charges."
	require.NoError(t, session.PublishSpec(db, plan, func(text string) string { return text }))
	artifacts, err = ListWorkOrderArtifacts(ctx, orgID, artifactRequest, true)
	require.NoError(t, err)
	require.Len(t, artifacts.Artifacts, 1)
	assert.Equal(t, plan, artifacts.Artifacts[0].Data.AsMap()["body"])

	const chosenModel = "claude-opus-4-6"
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "claude-sonnet-4-6", chosenModel)
	workspace, err := models.FindFactory(db, r.Organization.ID, session.FactoryID)
	require.NoError(t, err)
	app := createLineAppWithRunner(t, r, workspace.ID, runnerOpenRouter, "hosted", "claude-sonnet-4-6")
	line, err := workspace.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	_, err = workspace.CreateLine(db, "other", line.Steps)
	require.NoError(t, err)
	lineID := line.ID.String()
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{ProvisionedLineID: &lineID}))
	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factoryID, OrderId: orderID,
	})
	require.NoError(t, err)
	var modelID string
	for _, model := range catalog.Models {
		if model.Id == chosenModel {
			modelID = model.Id
		}
	}
	require.NotEmpty(t, modelID)
	started, err := DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: orderID, Model: modelID,
	})
	require.NoError(t, err)
	assert.Equal(t, pb.WorkOrder_STATE_OPEN, started.Order.State)
	require.Len(t, started.Order.LineDispatches, 1)
	assert.Equal(t, line.Name, started.Order.LineDispatches[0].GetLine().GetName())
	assert.Equal(t, modelID, started.Order.LineDispatches[0].Model)
}

func Test__SendPlanningSessionMessage__AssignsSenderAndKeepsOtherOwners(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	other := support.CreateUser(t, r, r.Organization.ID)
	order := planningSessionDraft(t, db, session)
	require.NoError(t, order.UpdateAssignees(db, []uuid.UUID{other.ID}, r.User))

	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	_, err := SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "Use the current retry form.",
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{other.ID, r.User}, draftAssigneeIDs(t, db, session))

	// A second message from the same person does not duplicate the row.
	_, err = SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "Keep the dark theme.",
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{other.ID, r.User}, draftAssigneeIDs(t, db, session))
}

func Test__AnswerPlanningSessionSurvey__AssignsSender(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	require.Empty(t, draftAssigneeIDs(t, db, session))

	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	_, err := AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "What is the priority? High",
	})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{r.User}, draftAssigneeIDs(t, db, session))
}

func planningSessionDraft(t *testing.T, db *gorm.DB, session *models.FactoryPlanningSession) *models.FactoryWorkOrder {
	t.Helper()
	require.NotNil(t, session.DraftWorkOrderID)
	var order models.FactoryWorkOrder
	require.NoError(t, db.Where("id = ?", *session.DraftWorkOrderID).First(&order).Error)
	return &order
}

func draftAssigneeIDs(t *testing.T, db *gorm.DB, session *models.FactoryPlanningSession) []uuid.UUID {
	t.Helper()
	assignees, err := planningSessionDraft(t, db, session).ListAssignees(db)
	require.NoError(t, err)
	ids := make([]uuid.UUID, 0, len(assignees))
	for _, assignee := range assignees {
		ids = append(ids, assignee.UserID)
	}
	return ids
}

func openAnalysisSession(t *testing.T, r *support.ResourceRegistry, db *gorm.DB) *models.FactoryPlanningSession {
	t.Helper()
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	return session
}

func createOnWorkOrderCanvas(t *testing.T, r *support.ResourceRegistry, factoryID uuid.UUID) *models.Canvas {
	t.Helper()
	now := time.Now()
	liveVersionID := uuid.New()
	canvas := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		LiveVersionID:  &liveVersionID,
		FactoryID:      &factoryID,
		Name:           "Backlog",
		CreatedBy:      &r.User,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}
	require.NoError(t, database.DB(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(canvas).Error; err != nil {
			return err
		}
		node := models.CanvasNode{
			WorkflowID: canvas.ID,
			NodeID:     "start",
			Name:       "On Task",
			Type:       models.NodeTypeTrigger,
			State:      models.CanvasNodeStateReady,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: factory.OnWorkOrderTriggerName},
			}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}
		if err := tx.Create(&node).Error; err != nil {
			return err
		}
		version := models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: canvas.ID,
			OwnerID:    &r.User,
			Nodes: datatypes.NewJSONSlice([]models.Node{{
				ID:   "start",
				Name: "On Task",
				Type: models.NodeTypeTrigger,
				Ref:  models.NodeRef{Trigger: &models.TriggerRef{Name: factory.OnWorkOrderTriggerName}},
			}}),
			Edges:     datatypes.NewJSONSlice([]models.Edge{}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}
		return tx.Create(&version).Error
	}))
	return canvas
}

func finishCanvasRun(db *gorm.DB, run *models.CanvasRun, result string) error {
	now := time.Now()
	run.State = models.CanvasRunStateFinished
	run.Result = result
	run.FinishedAt = &now
	run.UpdatedAt = &now
	return db.Model(run).Updates(map[string]any{
		"state":       run.State,
		"result":      run.Result,
		"finished_at": run.FinishedAt,
		"updated_at":  run.UpdatedAt,
	}).Error
}
