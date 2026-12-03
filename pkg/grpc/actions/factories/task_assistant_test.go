package factories

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
)

func TestTaskAssistantResumesAfterTaskStarts(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("assistant"), "", "")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Launch a feature", "Prepare marketing materials.", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "assistant", "start")
	now := time.Now()
	session := &models.FactoryPlanningSession{
		ID: uuid.New(), OrganizationID: workspace.OrganizationID, FactoryID: workspace.ID,
		Kind: "task_assistant", State: models.PlanningSessionStateRunning,
		CanvasID: &canvas.ID, DraftWorkOrderID: &order.ID,
		HeartbeatAt: now, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, db.Create(session).Error)
	require.NoError(t, session.SendUserMessage(db, "Focus on small teams.", r.User))
	require.NoError(t, session.RecordAgentMessage(db, "I will keep small teams as the audience."))
	firstRun, err := models.StartTaskAssistantRun(db, session)
	require.NoError(t, err)
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	active, err := models.FindTaskAssistant(db, workspace.OrganizationID, workspace.ID, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateRunning, active.State)
	require.NoError(t, session.End(db))

	sent, err := SendPlanningSessionMessage(ctx, workspace.OrganizationID.String(), &pb.SendPlanningSessionMessageRequest{
		FactoryId: workspace.ID.String(), SessionId: session.ID.String(), Text: "What audience did we choose?",
	})
	require.NoError(t, err)
	assert.Equal(t, session.ID.String(), sent.Session.Id)
	require.Len(t, sent.Session.Messages, 3)
	assert.Equal(t, "Focus on small teams.", sent.Session.Messages[0].Text)
	assert.NotEmpty(t, sent.Session.CanvasRunId)
	stored, err := workspace.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, stored.State)
	events, err := models.ListCanvasEvents(db, canvas.ID, "start", 10, nil)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	context, err := workersctx.NewNodeConfigurationBuilder(db, canvas.ID).WithRootEvent(&events[0].ID).ResolveExpression("order().description")
	require.NoError(t, err)
	assert.Equal(t, order.Description, context)
	reloaded, err := models.FindTaskAssistant(db, workspace.OrganizationID, workspace.ID, order.ID)
	require.NoError(t, err)
	rewind, err := models.TaskAssistantContinuationText(db, reloaded)
	require.NoError(t, err)
	assert.Contains(t, rewind, "Focus on small teams.")
	assert.Contains(t, rewind, "What audience did we choose?")
	runs, err := stored.ListRuns(db)
	require.NoError(t, err)
	assert.Contains(t, runsToIDs(runs), firstRun.RunID)
}

func runsToIDs(runs []models.CanvasRun) []uuid.UUID {
	ids := make([]uuid.UUID, len(runs))
	for i, run := range runs {
		ids[i] = run.ID
	}
	return ids
}

func TestTaskAssistantOpensOnceWithoutStartingWork(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("assistant"), "", "")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Launch", "Describe the feature.", &r.User, nil, nil)
	require.NoError(t, err)
	deps := IntakeDependencies{Registry: r.Registry, Encryptor: r.Encryptor, AuthService: r.AuthService, WebhookBaseURL: "http://localhost:8000"}
	req := &pb.OpenTaskAssistantRequest{FactoryId: workspace.ID.String(), WorkOrderId: order.ID.String()}
	first, err := OpenTaskAssistant(ctx, deps, workspace.OrganizationID.String(), req)
	require.NoError(t, err)
	second, err := OpenTaskAssistant(ctx, deps, workspace.OrganizationID.String(), req)
	require.NoError(t, err)
	assert.Equal(t, first.Session.Id, second.Session.Id)
	assert.Empty(t, first.Session.CanvasRunId)
	assert.Empty(t, first.Session.Messages)
	found, err := FindPlanningSessionByWorkOrder(ctx, workspace.OrganizationID.String(), &pb.FindPlanningSessionByWorkOrderRequest{
		FactoryId: workspace.ID.String(), WorkOrderId: order.ID.String(), Kind: pb.PlanningSessionKind_PLANNING_SESSION_KIND_TASK_ASSISTANT,
	})
	require.NoError(t, err)
	assert.Equal(t, first.Session.Id, found.Session.Id)
	assert.Equal(t, pb.PlanningSessionKind_PLANNING_SESSION_KIND_TASK_ASSISTANT, found.Session.Kind)
}
