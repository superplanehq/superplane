package factories

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func MaterializeFactoryAppTemplate(
	ctx context.Context,
	organizationID string,
	req *pb.MaterializeFactoryAppTemplateRequest,
) (*pb.MaterializeFactoryAppTemplateResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
	}
	appID, err := parseFactoryAutomationID(req.GetAppId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
	}
	factoryID := factory.ID
	canvas, version, err := findFactoryAppForDefaults(db, orgID, factoryID, appID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
	}

	if req.GetTemplateId() == scheduledIntakeTemplateID {
		org, err := models.FindOrganizationByIDInTransaction(db, orgID.String())
		if err != nil {
			return nil, err
		}
		if err := requireScheduledIntake(org); err != nil {
			return nil, err
		}
	}
	input := factoryTemplateInputFromRequest(req)
	if req.GetTemplateId() == reviewRequestTemplateID {
		org, findErr := models.FindOrganizationByIDInTransaction(db, orgID.String())
		if findErr != nil {
			return nil, findErr
		}
		if models.FactoryAppTemplateID(version.Nodes) != reviewRequestTemplateID {
			if err := requireReviewRequest(org); err != nil {
				return nil, err
			}
		}
		source, sourceErr := resolveReviewRequestSource(db, factory, canvas, version, input.installParams["mergeConfidenceAppId"])
		if sourceErr != nil {
			return nil, factoryErrorToStatus(sourceErr, "failed to configure Review request")
		}
		if input.installParams == nil {
			input.installParams = map[string]string{}
		}
		input.installParams["mergeConfidenceAppId"] = source
	}
	input.appID = canvas.ID.String()
	input.appName = canvas.Name
	// The template names the agent integration "claude". That is a type
	// placeholder, not an installation. An install that omits the agent uses
	// the workspace agent, the same one the other line apps already run.
	if input.agent == nil {
		input.agent = factoryTemplateAgentFromIntake(resolveIntakeAgent(db, factory))
	}
	if input.agent != nil && input.agent.cursorVariant != "" && (input.agent.component != models.CursorRunnerComponent || input.agent.model == "") {
		return nil, factoryErrorToStatus(models.ErrCursorVariantUnavailable, "invalid Grok Build variant")
	}
	if input.agent != nil && input.agent.component == models.CursorRunnerComponent {
		if factory.SubscriptionProvider() != models.SubscriptionProviderCursor || input.agent.credentialSource != runner.CredentialsSourceSubscription {
			return nil, factoryErrorToStatus(invalidArgument("Select Grok Build in workspace settings first."), "failed to materialize factory app template")
		}
		if err := models.RequireCursorAdmission(db, orgID); err != nil {
			return nil, factoryErrorToStatus(err, "failed to check Grok Build access")
		}
		if err := validateCursorTemplateAgent(db, factory, input.agent); err != nil {
			return nil, factoryErrorToStatus(err, "failed to validate Grok Build model")
		}
	}
	if input.agent != nil && input.agent.credentialSource == runner.CredentialsSourceSubscription && models.SubscriptionProviderForRunner(input.agent.component) == models.SubscriptionProviderClaude {
		if err := models.CheckClaudeSubscriptionAccess(db, orgID); err != nil {
			return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
		}
	}
	provider := factory.OnboardingConfigValue().EffectiveVCSProvider()
	result, err := materializeFactoryTemplate(req.GetTemplateId(), provider, input)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
	}
	if err := attachFactoryTemplateColumn(db, canvas, req.GetTemplateId(), provider); err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory app template")
	}

	return &pb.MaterializeFactoryAppTemplateResponse{
		TemplateId:  result.templateID,
		CanvasYaml:  result.canvasYAML,
		ConsoleYaml: result.consoleYAML,
	}, nil
}

func validateCursorTemplateAgent(tx *gorm.DB, factory *models.Factory, agent *factoryTemplateAgent) error {
	if agent.credentialIntegrationName != "" {
		return models.ErrCursorRunIneligible
	}
	if agent.model == "" && agent.planningModel == "" {
		return nil
	}
	owner, err := uuid.Parse(factory.OnboardingConfigValue().CodexDefaultOwnerID)
	if err != nil {
		return models.ErrCursorSubscriptionOwner
	}
	selection, err := models.SelectableCursorModels(tx, factory.OrganizationID, factory, owner, "")
	if err != nil {
		return err
	}
	for _, id := range []string{agent.model, agent.planningModel} {
		if id == "" {
			continue
		}
		if _, err := selection.Choice(id, agent.cursorVariant); err != nil {
			return err
		}
	}
	return nil
}

func MaterializeFactoryAutomationDefaults(
	ctx context.Context,
	organizationID string,
	req *pb.MaterializeFactoryAutomationDefaultsRequest,
) (*pb.MaterializeFactoryAutomationDefaultsResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory automation defaults")
	}
	automationID, err := parseFactoryAutomationID(req.GetAutomationId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory automation defaults")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory automation defaults")
	}
	factoryID := factory.ID
	canvas, version, err := findFactoryAppForDefaults(db, orgID, factoryID, automationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory automation defaults")
	}

	result, err := materializeLiveAutomationDefaults(db, factory, canvas, version, nil)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to materialize factory automation defaults")
	}

	return &pb.MaterializeFactoryAutomationDefaultsResponse{
		TemplateId:  result.templateID,
		CanvasYaml:  result.canvasYAML,
		ConsoleYaml: result.consoleYAML,
	}, nil
}

func materializeLiveAutomationDefaults(
	tx *gorm.DB,
	factory *models.Factory,
	canvas *models.Canvas,
	version *models.CanvasVersion,
	settings *factoryAutomationSettings,
) (*materializedFactoryTemplate, error) {
	intake, intakeErr := models.FindFactoryIntakeByCanvasID(tx, canvas.ID)
	switch {
	case intakeErr == nil && intake.FactoryID == factory.ID:
		return materializeIntakeDefaults(tx, canvas, version, intake, settings)
	case intakeErr != nil && !errors.Is(intakeErr, models.ErrFactoryIntakeNotFound):
		return nil, intakeErr
	default:
		return materializeNonIntakeFactoryAppDefaults(tx, factory, canvas, version, settings)
	}
}
