package factories

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/gorm"
)

const taskAssistantTemplateID = "task-assistant"

// OpenTaskAssistant creates an idle conversation. Reading a task never starts a runner.
func OpenTaskAssistant(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.OpenTaskAssistantRequest) (*pb.FindPlanningSessionByWorkOrderResponse, error) {
	orgID, factoryID, userID, err := planningSessionActor(ctx, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, err
	}
	taskID, err := uuid.Parse(req.GetWorkOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(models.ErrFactoryPlanningSessionInvalid, "invalid task id")
	}
	db := database.DB(ctx)
	workspace, err := models.FindFactory(db, orgID, factoryID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "could not open task assistant")
	}
	var session *models.FactoryPlanningSession
	err = db.Transaction(func(tx *gorm.DB) error {
		// Serialize shared canvas creation and first messages from multiple tabs.
		if err := workspace.LockForUpdate(tx); err != nil {
			return err
		}
		order, err := workspace.FindWorkOrder(tx, taskID)
		if err != nil {
			return err
		}
		if order.IsArchived() || order.State == models.FactoryWorkOrderStateClosed {
			return models.ErrFactoryPlanningSessionEnded
		}
		session, err = models.FindTaskAssistant(tx, orgID, factoryID, taskID)
		if err == nil {
			return nil
		}
		if !errors.Is(err, models.ErrFactoryPlanningSessionNotFound) {
			return err
		}
		canvasID, err := ensureTaskAssistantCanvas(ctx, deps, tx, workspace)
		if err != nil {
			return err
		}
		now := time.Now()
		session = &models.FactoryPlanningSession{
			ID: uuid.New(), OrganizationID: orgID, FactoryID: factoryID, CreatedByUserID: &userID,
			Kind: models.PlanningSessionKindTaskAssistant, State: models.PlanningSessionStateEnded,
			CanvasID: &canvasID, DraftWorkOrderID: &order.ID, DraftTitle: order.Title, DraftDescription: order.Description,
			HeartbeatAt: now, CreatedAt: now, UpdatedAt: now,
		}
		if order.Repository != nil {
			session.Repository = *order.Repository
		}
		return tx.Create(session).Error
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "could not open task assistant")
	}
	serialized, err := serializePlanningSession(db, workspace, session)
	if err != nil {
		return nil, factoryErrorToStatus(err, "could not load task assistant")
	}
	return &pb.FindPlanningSessionByWorkOrderResponse{Session: serialized}, nil
}

func ensureTaskAssistantCanvas(ctx context.Context, deps IntakeDependencies, tx *gorm.DB, workspace *models.Factory) (uuid.UUID, error) {
	existing, err := workspace.ListCanvases(tx)
	if err != nil {
		return uuid.Nil, err
	}
	for _, canvas := range existing {
		nodes, _, err := models.FindLiveCanvasSpecInTransaction(tx, canvas.ID)
		if err != nil {
			return uuid.Nil, err
		}
		if models.FactoryAppTemplateID(nodes) == taskAssistantTemplateID {
			return canvas.ID, nil
		}
	}
	agent := resolveIntakeAgent(tx, workspace)
	configuration := intakeRunnerConfiguration(agent, "")
	delete(configuration, "environmentFrom")
	delete(configuration, "environment")
	configuration[runner.SkipSetupCommandsField] = true
	configuration["steps"] = []any{map[string]any{"name": "Task assistant", "type": "prompt", "prompt": models.TaskAssistantInstructions + "\n\nCurrent task:\n{{ order() }}"}}
	doc := &yaml.Canvas{APIVersion: yaml.APIVersion, Kind: yaml.KindCanvas,
		Metadata: &yaml.CanvasMetadata{Name: "Task assistant", Description: "Discuss tasks throughout their lifecycle."},
		Spec: &yaml.CanvasSpec{
			Nodes: []yaml.Node{
				{ID: "start", Name: "On message", Type: yaml.NodeTypeTrigger, Component: "onRun", Configuration: map[string]any{}, Metadata: models.FactoryAppTemplateMetadata(taskAssistantTemplateID, 1)},
				{ID: "task-assistant", Name: "Task assistant", Type: yaml.NodeTypeAction, Component: agent.component(), Configuration: configuration, Concurrency: intakeConcurrency()},
			},
			Edges: []yaml.Edge{{SourceID: "start", TargetID: "task-assistant", Channel: "default"}},
		},
	}
	nodes, edges, err := doc.Parse(deps.Registry, workspace.OrganizationID.String())
	if err != nil {
		return uuid.Nil, err
	}
	name, err := models.AvailableCanvasName(tx, workspace.OrganizationID, &workspace.ID, doc.Metadata.Name)
	if err != nil {
		return uuid.Nil, err
	}
	created, err := canvases.CreateCanvasInTransaction(ctx, tx, deps.Registry, deps.Encryptor, deps.AuthService, deps.WebhookBaseURL, workspace.OrganizationID, name, doc.Metadata.Description, &workspace.ID, nodes, edges)
	if err != nil {
		return uuid.Nil, err
	}
	return uuid.Parse(created.Canvas.Metadata.Id)
}
