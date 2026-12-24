package factories

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/metadata"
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

func TestPlanningSessionChatRefusesMessages(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	session := openAnalysisSession(t, r, db)
	before, err := models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)

	_, err = SendPlanningSessionMessage(ctx, r.Organization.ID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "Use the current retry form.",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Task chat replaced planning sessions.")

	_, err = AnswerPlanningSessionSurvey(ctx, r.Organization.ID.String(), &pb.AnswerPlanningSessionSurveyRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
		Text:      "What is the priority? High",
	})
	require.Error(t, err)

	_, err = EndPlanningSession(ctx, r.Organization.ID.String(), &pb.EndPlanningSessionRequest{
		FactoryId: session.FactoryID.String(),
		SessionId: session.ID.String(),
	})
	require.Error(t, err)

	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, session.State, reloaded.State)
	after, err := models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	assert.Len(t, after, len(before))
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
