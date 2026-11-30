package factories

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

const factoryAutomationDefaultName = "Custom automation"

func CreateFactoryAutomation(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.CreateFactoryAutomationRequest,
) (*pb.CreateFactoryAutomationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to create automation.")
	}
	if req.GetTemplateId() == models.FactoryAppTemplateBacklogID || req.GetTemplateId() == "line-implementation" {
		factory, err := findFactory(database.DB(ctx), orgID, req.GetFactoryId())
		if err != nil {
			return nil, factoryErrorToStatus(err, "Failed to restore automation.")
		}
		return restoreFactoryAutomation(ctx, deps, factory, req)
	}
	var response *pb.CreateFactoryAutomationResponse
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockFactoryForManualConfiguration(tx, orgID, req.GetFactoryId()); err != nil {
			return err
		}
		var err error
		response, err = createFactoryAutomation(ctx, deps, organizationID, tx, req)
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to create automation.")
	}
	return response, nil
}

func createFactoryAutomation(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	db *gorm.DB,
	req *pb.CreateFactoryAutomationRequest,
) (*pb.CreateFactoryAutomationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory automation")
	}

	organization, err := models.FindOrganizationByIDInTransaction(db, orgID.String())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory automation")
	}
	templateID := strings.TrimSpace(req.GetTemplateId())
	if templateID != "" && templateID != scheduledIntakeTemplateID && templateID != models.FactoryAppTemplateBacklogID && templateID != "line-implementation" {
		return nil, factoryErrorToStatus(invalidArgument("unknown factory automation template"), "failed to create factory automation")
	}
	if templateID == scheduledIntakeTemplateID {
		if err := requireScheduledIntake(organization); err != nil {
			return nil, err
		}
	}

	columnKey := strings.TrimSpace(req.GetColumnKey())
	if templateID == scheduledIntakeTemplateID {
		columnKey = models.CanvasColumnKeyBacklog
	}
	if columnKey == models.CanvasColumnKeyBacklog && templateID != scheduledIntakeTemplateID {
		return nil, factoryErrorToStatus(invalidArgument("Use the scheduled intake template for Backlog automations."), "failed to create factory automation")
	}
	if columnKey != "" && !models.ValidCanvasColumnKey(columnKey) {
		return nil, factoryErrorToStatus(invalidArgument("column key is invalid"), "failed to create factory automation")
	}
	customStageColumn := strings.HasPrefix(columnKey, "custom-")
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory automation")
	}
	factoryID := factory.ID
	if customStageColumn {
		lines, listErr := factory.ListLines(db)
		if listErr != nil {
			return nil, factoryErrorToStatus(listErr, "failed to create factory automation")
		}
		found := false
		for _, line := range lines {
			for _, stage := range line.StagesValue() {
				if stage.Key == columnKey && stage.Kind == models.FactoryLineStagePhase {
					found = true
					break
				}
			}
		}
		if !found {
			return nil, factoryErrorToStatus(invalidArgument("column key is invalid"), "failed to create factory automation")
		}
	}

	name := strings.TrimSpace(req.GetName())
	if name == "" {
		name = factoryAutomationDefaultName
		if templateID == scheduledIntakeTemplateID {
			name = "Scheduled intake"
		}
	}
	name, err = models.AvailableCanvasName(db, orgID, &factoryID, name)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory automation")
	}

	var nodes []models.Node
	var edges []models.Edge
	description := ""
	if customStageColumn {
		nodes = []models.Node{{
			ID:            "on-run",
			Name:          "On Run",
			Type:          models.NodeTypeTrigger,
			Ref:           models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}},
			Configuration: map[string]any{},
			Metadata:      map[string]any{},
			Position:      models.Position{X: 0, Y: 0},
		}}
	}
	if templateID == scheduledIntakeTemplateID {
		doc, buildErr := scheduledIntakeCanvas(db, factory, name, req.GetInstallParams())
		if buildErr != nil {
			return nil, factoryErrorToStatus(buildErr, "failed to configure scheduled intake")
		}
		nodes, edges, err = doc.ParseInTransaction(deps.Registry, orgID.String(), db)
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to build scheduled intake")
		}
		description = doc.Metadata.Description
	}
	response, err := canvases.CreateCanvasInTransaction(
		ctx,
		db,
		deps.Registry,
		deps.Encryptor,
		deps.AuthService,
		deps.WebhookBaseURL,
		orgID,
		name,
		description,
		&factoryID,
		nodes,
		edges,
	)
	if err != nil {
		return nil, err
	}

	canvasID, err := uuid.Parse(response.GetCanvas().GetMetadata().GetId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory automation")
	}

	canvas, err := models.FindCanvasInTransaction(db, orgID, canvasID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory automation")
	}
	if columnKey != "" {
		if err := canvas.SetColumnKey(db, columnKey); err != nil {
			discardIntakeCanvas(db, orgID, canvasID)
			return nil, factoryErrorToStatus(err, "failed to create factory automation")
		}
	}

	return &pb.CreateFactoryAutomationResponse{
		Automation: serializeFactoryAutomation(*canvas),
	}, nil
}
